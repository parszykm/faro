// Package lamp implements pairing code and device secret handling, tenant-scoped
// lamp pairing and listing, and operator lamp registration (S-02).
package lamp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"unicode"
)

const (
	// PairingCodeLength is the canonical length of a Crockford base32 pairing
	// code without hyphens (40 bits of entropy).
	PairingCodeLength = 8

	// DeviceSecretBytes is the raw entropy length of a lamp device secret
	// before unpadded base64url encoding.
	DeviceSecretBytes = 32

	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// ErrInvalidCode indicates that a pairing code is malformed.
var ErrInvalidCode = errors.New("lamp: invalid pairing code")

// GeneratePairingCode generates an 8-character Crockford base32 pairing code
// from 5 random bytes (40 bits) with no modulo bias.
func GeneratePairingCode() (string, error) {
	var raw [5]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("lamp: generate pairing code: %w", err)
	}
	var n uint64
	for _, b := range raw {
		n = (n << 8) | uint64(b)
	}
	var out [PairingCodeLength]byte
	for i := PairingCodeLength - 1; i >= 0; i-- {
		out[i] = crockfordAlphabet[n&0x1f]
		n >>= 5
	}
	return string(out[:]), nil
}

// NormalizePairingCode normalizes user input into the canonical 8-character
// Crockford base32 pairing code stored in the database (uppercase, no hyphens).
// Hyphens and whitespace are stripped, O maps to 0, I and L map to 1, and any
// other character (including U) or wrong length returns ErrInvalidCode.
func NormalizePairingCode(raw string) (string, error) {
	var out [PairingCodeLength]byte
	n := 0
	for _, r := range raw {
		if r == '-' || unicode.IsSpace(r) {
			continue
		}
		if r > unicode.MaxASCII {
			return "", ErrInvalidCode
		}
		b := byte(r)
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		switch b {
		case 'O':
			b = '0'
		case 'I', 'L':
			b = '1'
		}
		if !isCanonicalCrockford(b) {
			return "", ErrInvalidCode
		}
		if n >= PairingCodeLength {
			return "", ErrInvalidCode
		}
		out[n] = b
		n++
	}
	if n != PairingCodeLength {
		return "", ErrInvalidCode
	}
	return string(out[:]), nil
}

func isCanonicalCrockford(b byte) bool {
	if b >= '0' && b <= '9' {
		return true
	}
	if b >= 'A' && b <= 'Z' {
		return b != 'I' && b != 'L' && b != 'O' && b != 'U'
	}
	return false
}

// FormatPairingCode formats a canonical 8-character pairing code as XXXX-XXXX
// for human display and pairing links.
func FormatPairingCode(code string) string {
	if len(code) != PairingCodeLength {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// GenerateDeviceSecret creates a fresh 32-byte random device secret encoded as
// unpadded base64url alongside its SHA-256 hash over the raw decoded bytes.
func GenerateDeviceSecret() (rawSecret string, secretHash []byte, err error) {
	raw := make([]byte, DeviceSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("lamp: generate device secret: %w", err)
	}
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(raw), sum[:], nil
}

// HashDeviceSecret decodes an unpadded base64url device secret and returns the
// SHA-256 hash of its raw 32 bytes. It returns (nil, false) for empty or
// malformed input.
func HashDeviceSecret(rawSecret string) ([]byte, bool) {
	if rawSecret == "" {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(rawSecret)
	if err != nil || len(raw) != DeviceSecretBytes {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}
