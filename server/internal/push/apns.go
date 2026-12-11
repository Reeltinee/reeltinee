// Package push sends notifications to iPhones and iPads through Apple's
// Push Notification service (APNs), with token-based authentication: a
// signing key (.p8) from the Apple Developer account, its key ID and the
// team ID. Nothing here stores device tokens; the caller does.
package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// ProductionURL and SandboxURL are APNs' endpoints. A token from an
	// App Store or TestFlight build is production's; one from a
	// development build only the sandbox accepts.
	ProductionURL = "https://api.push.apple.com"
	SandboxURL    = "https://api.sandbox.push.apple.com"

	// tokenAge is how long a provider token is reused. APNs refuses one
	// older than an hour and asks that it not be renewed more often than
	// every 20 minutes.
	tokenAge = 40 * time.Minute
	// sendTimeout bounds one send.
	sendTimeout = 15 * time.Second
)

var (
	// ErrGone: APNs says the device token is no longer valid for this app
	// (the app was removed, notifications were turned off, or the token
	// belongs to the other environment); the caller should forget it.
	ErrGone = errors.New("push: the device token is no longer valid")
	// deviceToken is what an APNs device token looks like: hex.
	deviceToken = regexp.MustCompile(`^[0-9a-fA-F]{32,200}$`)
)

// ValidToken reports whether token looks like an APNs device token.
func ValidToken(token string) bool { return deviceToken.MatchString(token) }

// Options configure a Client.
type Options struct {
	// KeyFile holds the .p8 signing key; KeyID is its ID and TeamID the
	// Apple Developer team's.
	KeyFile, KeyID, TeamID string
	// Topic is the app's bundle ID.
	Topic string
	// HTTP is the client to send with; one speaking HTTP/2 with
	// sendTimeout if nil.
	HTTP *http.Client
	// Now is the clock; time.Now if nil.
	Now func() time.Time
	// ProductionURL and SandboxURL replace APNs' endpoints (tests).
	ProductionURL, SandboxURL string
}

// Client sends notifications. It is safe for concurrent use.
type Client struct {
	key                 *ecdsa.PrivateKey
	keyID, team         string
	topic               string
	http                *http.Client
	now                 func() time.Time
	production, sandbox string

	mu      sync.Mutex
	token   string
	tokenAt time.Time
}

// New reads the signing key and makes a Client.
func New(o Options) (*Client, error) {
	if o.KeyFile == "" || o.KeyID == "" || o.TeamID == "" || o.Topic == "" {
		return nil, errors.New("push: the key file, key ID, team ID and topic are all required")
	}
	raw, err := os.ReadFile(o.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("push: reading the key: %w", err)
	}
	key, err := parseKey(raw)
	if err != nil {
		return nil, err
	}
	c := &Client{key: key, keyID: o.KeyID, team: o.TeamID, topic: o.Topic, http: o.HTTP, now: o.Now,
		production: o.ProductionURL, sandbox: o.SandboxURL}
	if c.http == nil {
		c.http = &http.Client{Timeout: sendTimeout, Transport: &http.Transport{ForceAttemptHTTP2: true, Proxy: http.ProxyFromEnvironment}}
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.production == "" {
		c.production = ProductionURL
	}
	if c.sandbox == "" {
		c.sandbox = SandboxURL
	}
	return c, nil
}

// parseKey reads a .p8 file: a PEM PKCS #8 P-256 key.
func parseKey(raw []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("push: the key file isn't PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("push: the key: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve.Params().BitSize != 256 {
		return nil, errors.New("push: the key isn't a P-256 key")
	}
	return ec, nil
}

// Message is one notification.
type Message struct {
	Title, Body string
	// Badge is the number on the app's icon; nil leaves it as it is.
	Badge *int
	// Thread groups notifications in Notification Center.
	Thread string
	// CollapseID replaces an earlier notification with the same ID.
	CollapseID string
	// Data is passed to the app with the notification.
	Data map[string]string
}

// payload is APNs' JSON body.
func (m Message) payload() ([]byte, error) {
	aps := map[string]any{
		"alert": map[string]string{"title": m.Title, "body": m.Body},
		"sound": "default",
	}
	if m.Badge != nil {
		aps["badge"] = *m.Badge
	}
	if m.Thread != "" {
		aps["thread-id"] = m.Thread
	}
	out := map[string]any{"aps": aps}
	for k, v := range m.Data {
		if k != "aps" {
			out[k] = v
		}
	}
	return json.Marshal(out)
}

// Send sends m to the device with token; sandbox picks APNs' sandbox. It
// returns ErrGone when the token should be forgotten.
func (c *Client) Send(ctx context.Context, token string, sandbox bool, m Message) error {
	if !ValidToken(token) {
		return ErrGone
	}
	body, err := m.payload()
	if err != nil {
		return err
	}
	base := c.production
	if sandbox {
		base = c.sandbox
	}
	for attempt := 0; ; attempt++ {
		jwt, err := c.providerToken(attempt > 0)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/3/device/"+strings.ToLower(token), bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("authorization", "bearer "+jwt)
		req.Header.Set("apns-topic", c.topic)
		req.Header.Set("apns-push-type", "alert")
		req.Header.Set("apns-priority", "10")
		req.Header.Set("content-type", "application/json")
		if m.CollapseID != "" {
			req.Header.Set("apns-collapse-id", m.CollapseID)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("push: %w", err)
		}
		reason := readReason(resp)
		switch {
		case resp.StatusCode == http.StatusOK:
			return nil
		case resp.StatusCode == http.StatusGone,
			resp.StatusCode == http.StatusBadRequest && (reason == "BadDeviceToken" || reason == "DeviceTokenNotForTopic"):
			return ErrGone
		case resp.StatusCode == http.StatusForbidden && reason == "ExpiredProviderToken" && attempt == 0:
			continue
		default:
			return fmt.Errorf("push: APNs answered %d %s", resp.StatusCode, reason)
		}
	}
}

// readReason reads APNs' error reason and closes the body.
func readReason(resp *http.Response) string {
	defer resp.Body.Close()
	var b struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&b)
	return b.Reason
}

// providerToken is the signed JWT APNs authenticates with, made again when
// older than tokenAge or when renew is set.
func (c *Client) providerToken(renew bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if !renew && c.token != "" && now.Sub(c.tokenAt) < tokenAge {
		return c.token, nil
	}
	enc := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": c.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": c.team, "iat": now.Unix()})
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, sum[:])
	if err != nil {
		return "", fmt.Errorf("push: signing: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	c.token, c.tokenAt = signing+"."+enc.EncodeToString(sig), now
	return c.token, nil
}

// verify checks a provider token's signature with the key's public half
// (tests).
func verify(pub *ecdsa.PublicKey, jwt string) bool {
	i := strings.LastIndexByte(jwt, '.')
	if i < 0 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(jwt[i+1:])
	if err != nil || len(sig) != 64 {
		return false
	}
	sum := sha256.Sum256([]byte(jwt[:i]))
	return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}
