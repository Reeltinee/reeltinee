package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// KeySize is the length of the server key.
const KeySize = 32

// LoadOrCreateKey reads the server key from path, creating it (mode 0600)
// with fresh random bytes if it doesn't exist. The key derives refresh-token
// successors, keys pairing-code hashes and seals the provider's refresh
// tokens; it lives in a file beside the database, not in it, so a copy of
// the database alone opens nothing.
func LoadOrCreateKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key := make([]byte, KeySize)
		rand.Read(key)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			return LoadOrCreateKey(path) // another process made it first
		}
		if err != nil {
			return nil, err
		}
		_, werr := f.WriteString(hex.EncodeToString(key) + "\n")
		if err := errors.Join(werr, f.Close()); err != nil {
			os.Remove(path)
			return nil, err
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	return parseKey(path, b)
}

// LoadKey reads the server key from path, which must exist: a key every
// server sharing a database is given (REELTINEE_SECRET_KEY_FILE, a mounted
// Secret), in the format LoadOrCreateKey writes. A data volume's
// secret.key can be copied into the Secret as it is.
func LoadKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseKey(path, b)
}

func parseKey(path string, b []byte) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != KeySize {
		return nil, fmt.Errorf("%s: want %d hex-encoded bytes (64 hex digits)", path, KeySize)
	}
	return key, nil
}

// keys are the purpose-specific keys derived from the server key, so no two
// uses share one.
type keys struct {
	refresh  []byte // refresh-token successors
	code     []byte // pairing-code hashes
	switches []byte // the first refresh token of a profile switch
	aead     cipher.AEAD
}

func deriveKeys(master []byte) (keys, error) {
	if len(master) != KeySize {
		return keys{}, fmt.Errorf("auth: server key is %d bytes, want %d", len(master), KeySize)
	}
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, master)
		// "klieg": the name before the rename. Changing it would sign everyone out.
		m.Write([]byte("klieg auth v1 " + label))
		return m.Sum(nil)
	}
	block, err := aes.NewCipher(derive("seal"))
	if err != nil {
		return keys{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return keys{}, err
	}
	return keys{refresh: derive("refresh"), code: derive("pairing code"), switches: derive("profile switch"), aead: aead}, nil
}

// seal encrypts plaintext, bound to context (e.g. a session ID) so a sealed
// value can't be moved to another row.
func (k keys) seal(plaintext, context string) string {
	nonce := make([]byte, k.aead.NonceSize())
	rand.Read(nonce)
	out := k.aead.Seal(nonce, nonce, []byte(plaintext), []byte(context))
	return "v1." + base64.RawStdEncoding.EncodeToString(out)
}

func (k keys) open(sealed, context string) (string, error) {
	b64, ok := strings.CutPrefix(sealed, "v1.")
	if !ok {
		return "", errors.New("auth: unknown sealed format")
	}
	b, err := base64.RawStdEncoding.DecodeString(b64)
	if err != nil || len(b) < k.aead.NonceSize() {
		return "", errors.New("auth: malformed sealed value")
	}
	n := k.aead.NonceSize()
	pt, err := k.aead.Open(nil, b[:n], b[n:], []byte(context))
	if err != nil {
		return "", errors.New("auth: sealed value does not open")
	}
	return string(pt), nil
}
