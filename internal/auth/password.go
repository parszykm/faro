// Package auth implements owner password hashing, email normalization,
// bounded-LRU login rate limiting, revocable sliding-TTL sessions, and
// operator account provisioning over the app_sys SECURITY DEFINER surface.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// OWASP-compliant Argon2id parameters tuned for a 256 MB Fly.io Machine:
// 19 MiB per hash, capped at 3 concurrent hashes (~57 MiB peak).
const (
	argon2Memory        uint32 = 19 * 1024 // 19456 KiB (19 MiB)
	argon2Time          uint32 = 2
	argon2Threads       uint8  = 1
	argon2SaltLen              = 16
	argon2KeyLen        uint32 = 32
	defaultMaxHashConns        = 3

	// MinPasswordRunes and MaxPasswordBytes bound owner passwords to prevent
	// trivial credentials and Argon2id input abuse.
	MinPasswordRunes = 12
	MaxPasswordBytes = 128

	generatedPasswordBytes = 18 // 24 base64url chars (~144 bits of entropy)
)

// ErrWeakPassword is returned when a password violates length bounds.
var ErrWeakPassword = errors.New("auth: password must be at least 12 characters and at most 128 bytes")

// Hasher performs Argon2id hashing and verification under a bounded
// concurrency semaphore so concurrent login bursts cannot exhaust memory.
type Hasher struct {
	sem chan struct{}
}

// NewHasher creates a Hasher allowing at most maxConcurrent simultaneous
// Argon2id computations. Values <= 0 use defaultMaxHashConns (3).
func NewHasher(maxConcurrent int) *Hasher {
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxHashConns
	}
	return &Hasher{sem: make(chan struct{}, maxConcurrent)}
}

var defaultHasher = NewHasher(defaultMaxHashConns)

// dummyEncodedHash is a valid PHC Argon2id hash with the production cost
// parameters, used to equalize timing when a login targets an unknown email.
var dummyEncodedHash = formatPHC(
	argon2Memory,
	argon2Time,
	argon2Threads,
	make([]byte, argon2SaltLen),
	make([]byte, argon2KeyLen),
)

// ValidatePassword checks that plain meets the owner password length policy.
func ValidatePassword(plain string) error {
	if len(plain) > MaxPasswordBytes {
		return ErrWeakPassword
	}
	if utf8.RuneCountInString(plain) < MinPasswordRunes {
		return ErrWeakPassword
	}
	return nil
}

// GeneratePassword returns a cryptographically random 24-character URL-safe
// password (~144 bits of entropy).
func GeneratePassword() (string, error) {
	b := make([]byte, generatedPasswordBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: generate password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashPassword hashes plain with Argon2id using the package default Hasher.
func HashPassword(ctx context.Context, plain string) (string, error) {
	return defaultHasher.Hash(ctx, plain)
}

// VerifyPassword checks plain against a PHC-encoded Argon2id hash using the
// package default Hasher.
func VerifyPassword(ctx context.Context, plain, encoded string) (bool, error) {
	return defaultHasher.Verify(ctx, plain, encoded)
}

// VerifyDummy runs a full Argon2id verification against a fixed dummy hash so
// unknown-email logins spend comparable CPU time to known-email logins.
func VerifyDummy(ctx context.Context, plain string) error {
	return defaultHasher.VerifyDummy(ctx, plain)
}

// Hash encodes plain as a PHC Argon2id string.
func (h *Hasher) Hash(ctx context.Context, plain string) (string, error) {
	if err := ValidatePassword(plain); err != nil {
		return "", err
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generate salt: %w", err)
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()

	key := argon2.IDKey([]byte(plain), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	return formatPHC(argon2Memory, argon2Time, argon2Threads, salt, key), nil
}

// Verify checks plain against a PHC-encoded Argon2id hash.
func (h *Hasher) Verify(ctx context.Context, plain, encoded string) (bool, error) {
	if len(plain) > MaxPasswordBytes {
		return false, nil
	}
	memory, iterations, threads, salt, want, err := parsePHC(encoded)
	if err != nil {
		return false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	defer h.release()

	got := argon2.IDKey([]byte(plain), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// VerifyDummy runs a full Argon2id pass against dummyEncodedHash.
func (h *Hasher) VerifyDummy(ctx context.Context, plain string) error {
	if len(plain) > MaxPasswordBytes {
		plain = plain[:MaxPasswordBytes]
	}
	_, err := h.Verify(ctx, plain, dummyEncodedHash)
	return err
}

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() {
	<-h.sem
}

func formatPHC(memory, iterations uint32, threads uint8, salt, key []byte) string {
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		memory,
		iterations,
		threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

func parsePHC(encoded string) (memory, iterations uint32, threads uint8, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id hash format")
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return 0, 0, 0, nil, nil, errors.New("auth: unsupported argon2id version")
	}

	var mSet, tSet, pSet bool
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id params")
		}
		n, parseErr := strconv.ParseUint(v, 10, 32)
		if parseErr != nil || n == 0 {
			return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id param value")
		}
		switch k {
		case "m":
			memory = uint32(n)
			mSet = true
		case "t":
			iterations = uint32(n)
			tSet = true
		case "p":
			if n > 255 {
				return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id parallelism")
			}
			threads = uint8(n)
			pSet = true
		default:
			return 0, 0, 0, nil, nil, errors.New("auth: unknown argon2id param")
		}
	}
	if !mSet || !tSet || !pSet {
		return 0, 0, 0, nil, nil, errors.New("auth: incomplete argon2id params")
	}

	salt, err = base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id salt")
	}
	key, err = base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return 0, 0, 0, nil, nil, errors.New("auth: invalid argon2id digest")
	}
	return memory, iterations, threads, salt, key, nil
}
