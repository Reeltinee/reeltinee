// Package id makes the random identifiers Reeltinee uses for users, sources,
// sessions and everything else the API names.
package id

import (
	"crypto/rand"
	"encoding/base32"
	"strings"
)

var encoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// New returns a random 26-character ID (128 bits), lowercase letters and digits.
func New() string {
	return Token(16)
}

// Token returns n random bytes as lowercase base32, for secrets such as
// refresh tokens (use n >= 32 for those).
func Token(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails; see crypto/rand.Read
	return encoding.EncodeToString(b)
}

// Valid reports whether s looks like an ID from New.
func Valid(s string) bool {
	return len(s) == 26 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz234567") == ""
}
