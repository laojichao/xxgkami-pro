package util

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// HashPassword returns a BCrypt hash.
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	return string(b), err
}

// VerifyPassword accepts BCrypt hashes, and — for backward compatibility with
// the PHP version — plaintext passwords stored in legacy databases.
func VerifyPassword(plain, stored string) bool {
	if stored == "" {
		return false
	}
	if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2y$") || strings.HasPrefix(stored, "$2b$") {
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(plain)) == nil
	}
	// Legacy hashes from the PHP/Java systems must be verified as hashes, not
	// accepted verbatim (otherwise the hash itself becomes a password).
	if isHexHash(stored, 32) {
		return subtle.ConstantTimeCompare([]byte(MD5Hex(plain)), []byte(strings.ToLower(stored))) == 1
	}
	if isHexHash(stored, 40) {
		return subtle.ConstantTimeCompare([]byte(SHA1Hex(plain)), []byte(strings.ToLower(stored))) == 1
	}
	if isHexHash(stored, 64) {
		return subtle.ConstantTimeCompare([]byte(SHA256Hex(plain)), []byte(strings.ToLower(stored))) == 1
	}
	// Legacy plaintext comparison in constant time. This path exists only for
	// data migrated from the PHP system; new passwords are always bcrypt.
	return subtle.ConstantTimeCompare([]byte(stored), []byte(plain)) == 1
}

func isHexHash(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func SHA1Hex(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func SHA256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func MD5Hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", randInt())
	}
	return hex.EncodeToString(b)
}

func RandomAlnum(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, n)
	for i := range out {
		idx, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		out[i] = alphabet[idx.Int64()]
	}
	return string(out)
}

// RandomDigits returns n cryptographically random decimal digits. It is used
// for one-time codes such as e-mail verification codes.
func RandomDigits(n int) (string, error) {
	if n <= 0 {
		return "", fmt.Errorf("RandomDigits: n must be positive")
	}
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", fmt.Errorf("RandomDigits: %w", err)
		}
		out[i] = byte('0' + v.Int64())
	}
	return string(out), nil
}

func NewUUID() string { return uuid.NewString() }

func NewUUIDCompact() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }

func randInt() int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(1<<31))
	if err != nil {
		return 0
	}
	return n.Int64()
}

func Base64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func Base64Decode(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }
