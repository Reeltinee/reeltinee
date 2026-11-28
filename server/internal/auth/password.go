package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/argon2"
)

// argonParams are Argon2id's cost settings.
type argonParams struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
}

// passwordParams are what new hashes use: RFC 9106's second recommended
// setting (64 MiB, 3 passes, 4 lanes). Tests lower them.
var passwordParams = argonParams{memory: 64 * 1024, time: 3, threads: 4}

const (
	saltLen = 16
	keyLen  = 32
	// maxPasswordLen bounds the work an attacker can ask for.
	maxPasswordLen = 1024
)

// MinPasswordLen and MaxPasswordLen bound a password Reeltinee sets (the first
// admin's, or one an admin sets), in bytes.
const (
	MinPasswordLen = 8
	MaxPasswordLen = maxPasswordLen
)

// ValidPassword reports whether pw may be set as a password: MinPasswordLen
// to MaxPasswordLen bytes.
func ValidPassword(pw string) bool {
	return len(pw) >= MinPasswordLen && len(pw) <= MaxPasswordLen
}

// hashSlots bounds concurrent Argon2id runs, each of which takes
// passwordParams.memory, so a burst of sign-ins can't exhaust memory. At
// most maxHashWaiters wait for a slot, each for at most hashWait; past
// either, hashing fails with ErrBusy rather than piling up.
var (
	hashSlots      = make(chan struct{}, 4)
	hashWaiters    atomic.Int32
	maxHashWaiters int32 = 64
	hashWait             = 5 * time.Second
)

// ErrBusy means too many passwords are being checked at once; try later.
var ErrBusy = errors.New("auth: too many password checks at once")

// HashPassword returns an Argon2id hash in PHC string form, with its
// parameters and salt, for storing.
func HashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	p := passwordParams
	key, err := argonKey(ctx, password, salt, p, keyLen)
	if err != nil {
		return "", err
	}
	return encodeArgon(p, salt, key), nil
}

func encodeArgon(p argonParams, salt, key []byte) string {
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, enc.EncodeToString(salt), enc.EncodeToString(key))
}

func argonKey(ctx context.Context, password string, salt []byte, p argonParams, n uint32) ([]byte, error) {
	if hashWaiters.Add(1) > maxHashWaiters {
		hashWaiters.Add(-1)
		return nil, ErrBusy
	}
	t := time.NewTimer(hashWait)
	defer t.Stop()
	select {
	case hashSlots <- struct{}{}:
		hashWaiters.Add(-1)
	case <-ctx.Done():
		hashWaiters.Add(-1)
		return nil, ctx.Err()
	case <-t.C:
		hashWaiters.Add(-1)
		return nil, ErrBusy
	}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, n), nil
}

var errBadHash = errors.New("auth: unrecognized password hash")

// VerifyPassword reports whether password matches encoded, in constant time,
// and whether encoded should be replaced by a fresh HashPassword (it uses
// older parameters, or is a PBKDF2 hash imported from the Python server).
// It fails with ErrBusy (or ctx's error) if no hashing slot comes free.
func VerifyPassword(ctx context.Context, password, encoded string) (ok, rehash bool, err error) {
	if len(password) > maxPasswordLen {
		return false, false, nil
	}
	if strings.HasPrefix(encoded, "$argon2id$") {
		p, salt, want, err := parseArgon(encoded)
		if err != nil {
			return false, false, err
		}
		got, err := argonKey(ctx, password, salt, p, uint32(len(want)))
		if err != nil {
			return false, false, err
		}
		ok := subtle.ConstantTimeCompare(got, want) == 1
		return ok, ok && p != passwordParams, nil
	}
	// The Python server's format: hex salt, a colon, then hex
	// PBKDF2-HMAC-SHA256 of the password with that salt as text, 100,000 rounds.
	if salt, digest, found := strings.Cut(encoded, ":"); found && salt != "" {
		want, err := hex.DecodeString(digest)
		if err != nil || len(want) != sha256.Size {
			return false, false, errBadHash
		}
		got, err := pbkdf2.Key(sha256.New, password, []byte(salt), 100_000, sha256.Size)
		if err != nil {
			return false, false, err
		}
		ok := subtle.ConstantTimeCompare(got, want) == 1
		return ok, ok, nil
	}
	return false, false, errBadHash
}

func parseArgon(encoded string) (p argonParams, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 {
		return p, nil, nil, errBadHash
	}
	var v int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return p, nil, nil, errBadHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil ||
		p.memory == 0 || p.memory > 1<<21 || p.time == 0 || p.time > 64 || p.threads == 0 {
		return p, nil, nil, errBadHash
	}
	enc := base64.RawStdEncoding
	if salt, err = enc.DecodeString(parts[4]); err != nil || len(salt) < 8 {
		return p, nil, nil, errBadHash
	}
	if key, err = enc.DecodeString(parts[5]); err != nil || len(key) < 16 || len(key) > 64 {
		return p, nil, nil, errBadHash
	}
	return p, salt, key, nil
}

// dummyHash is verified against when a username doesn't exist, so a failed
// sign-in takes as long whether or not the account is real. Made once,
// outside the slots, so it never fails.
var dummyHash = sync.OnceValue(func() string {
	p := passwordParams
	salt := make([]byte, saltLen)
	rand.Read(salt)
	return encodeArgon(p, salt, argon2.IDKey([]byte("reeltinee-no-such-user"), salt, p.time, p.memory, p.threads, keyLen))
})
