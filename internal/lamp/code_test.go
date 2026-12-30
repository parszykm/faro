package lamp

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestGenerateAndFormatPairingCode(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for range 64 {
		code, err := GeneratePairingCode()
		if err != nil {
			t.Fatalf("GeneratePairingCode: %v", err)
		}
		if len(code) != PairingCodeLength {
			t.Fatalf("len(%q) = %d, want %d", code, len(code), PairingCodeLength)
		}
		if strings.ContainsAny(code, "ILOU") {
			t.Fatalf("code %q contains excluded Crockford character", code)
		}
		norm, err := NormalizePairingCode(code)
		if err != nil || norm != code {
			t.Fatalf("NormalizePairingCode(%q) = (%q, %v), want (%q, nil)", code, norm, err, code)
		}
		formatted := FormatPairingCode(code)
		if len(formatted) != 9 || formatted[4] != '-' {
			t.Fatalf("FormatPairingCode(%q) = %q, want XXXX-XXXX", code, formatted)
		}
		normFormatted, err := NormalizePairingCode(formatted)
		if err != nil || normFormatted != code {
			t.Fatalf("NormalizePairingCode(%q) = (%q, %v), want (%q, nil)", formatted, normFormatted, err, code)
		}
		seen[code] = struct{}{}
	}
	if len(seen) < 60 {
		t.Errorf("expected distinct random codes, got only %d unique out of 64", len(seen))
	}
}

func TestNormalizePairingCode(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"7K3MQ9TX", "7K3MQ9TX"},
		{"7k3m-q9tx", "7K3MQ9TX"},
		{"  7k3m  q9tx  ", "7K3MQ9TX"},
		{"7k-3m-q9-tx", "7K3MQ9TX"},
		{"oOiIlL01", "00111101"},
		{"\t7K3M\nQ9TX\r", "7K3MQ9TX"},
	}
	for _, tc := range valid {
		got, err := NormalizePairingCode(tc.in)
		if err != nil {
			t.Errorf("NormalizePairingCode(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizePairingCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"7K3MQ9T",      // too short (7)
		"7K3MQ9TXA",    // too long (9)
		"7K3UQ9TX",     // forbidden letter U
		"7k3uq9tx",     // forbidden lowercase u
		"7K3M_Q9X",     // underscore
		"7K3M/Q9X",     // slash
		"7K3MÓQ9X",     // non-ASCII
		"7K3MQ9T\x00X", // NUL
	}
	for _, in := range invalid {
		if got, err := NormalizePairingCode(in); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("NormalizePairingCode(%q) = (%q, %v), want ErrInvalidCode", in, got, err)
		}
	}
}

func TestDeviceSecretGenerationAndHashing(t *testing.T) {
	raw1, hash1, err := GenerateDeviceSecret()
	if err != nil {
		t.Fatalf("GenerateDeviceSecret 1: %v", err)
	}
	raw2, hash2, err := GenerateDeviceSecret()
	if err != nil {
		t.Fatalf("GenerateDeviceSecret 2: %v", err)
	}
	if raw1 == raw2 || bytes.Equal(hash1, hash2) {
		t.Fatal("two generated secrets collided")
	}
	if len(hash1) != sha256.Size {
		t.Fatalf("hash length = %d, want %d", len(hash1), sha256.Size)
	}

	// Hash must be SHA-256 of the decoded raw bytes, not the base64 text.
	decoded, err := base64.RawURLEncoding.DecodeString(raw1)
	if err != nil || len(decoded) != DeviceSecretBytes {
		t.Fatalf("decoded secret len=%d err=%v, want %d nil", len(decoded), err, DeviceSecretBytes)
	}
	wantSum := sha256.Sum256(decoded)
	if !bytes.Equal(hash1, wantSum[:]) {
		t.Fatal("generated hash does not match SHA-256 of raw bytes")
	}
	textSum := sha256.Sum256([]byte(raw1))
	if bytes.Equal(hash1, textSum[:]) {
		t.Fatal("hash matched encoded text instead of raw decoded bytes")
	}

	gotHash, ok := HashDeviceSecret(raw1)
	if !ok || !bytes.Equal(gotHash, hash1) {
		t.Fatalf("HashDeviceSecret valid = (%x, %v), want (%x, true)", gotHash, ok, hash1)
	}

	for _, bad := range []string{
		"",
		"not-base64!!!",
		base64.RawURLEncoding.EncodeToString(make([]byte, DeviceSecretBytes-1)),
		base64.RawURLEncoding.EncodeToString(make([]byte, DeviceSecretBytes+1)),
		raw1 + "=", // padded base64url rejected
	} {
		if h, ok := HashDeviceSecret(bad); ok || h != nil {
			t.Errorf("HashDeviceSecret(%q) = (%x, %v), want (nil, false)", bad, h, ok)
		}
	}
}

func TestNormalizeName(t *testing.T) {
	// Decomposed "o" + combining acute accent must NFC-normalize to single "ó".
	decomposed := "Ogro\u0301dek   1"
	got, err := NormalizeName(decomposed)
	if err != nil {
		t.Fatalf("NormalizeName(decomposed): %v", err)
	}
	if got != "Ogródek 1" {
		t.Errorf("NormalizeName(decomposed) = %q, want %q", got, "Ogródek 1")
	}

	// Exact 40 code points (Polish characters) accepted; 41 rejected.
	forty := strings.Repeat("ą", 40)
	if got, err := NormalizeName("  " + forty + "  "); err != nil || got != forty {
		t.Errorf("40 Polish runes: got (%q, %v), want (%q, nil)", got, err, forty)
	}
	fortyOne := strings.Repeat("ą", 41)
	if _, err := NormalizeName(fortyOne); !errors.Is(err, ErrInvalidName) {
		t.Errorf("41 Polish runes: err = %v, want ErrInvalidName", err)
	}

	// Decomposed string of 40 visual Polish letters (80 raw runes) normalizes to 40 and passes.
	decomposedForty := strings.Repeat("o\u0301", 40)
	if got, err := NormalizeName(decomposedForty); err != nil || got != strings.Repeat("ó", 40) {
		t.Errorf("40 decomposed ó: got (%q, %v), want 40 composed ó", got, err)
	}

	// Repeated spaces collapse.
	if got, err := NormalizeName("  Stolik   5  "); err != nil || got != "Stolik 5" {
		t.Errorf("repeated spaces: got (%q, %v), want (Stolik 5, nil)", got, err)
	}

	// Empty, whitespace-only, and control characters (including \t, \n, \r, \x00) rejected.
	for _, bad := range []string{
		"",
		"     ",
		"Stolik\t5",
		"Stolik\n5",
		"Stolik\r5",
		"Stolik 5\n",
		"Stolik\x005",
		"Stolik\x1b5",
	} {
		if got, err := NormalizeName(bad); !errors.Is(err, ErrInvalidName) {
			t.Errorf("NormalizeName(%q) = (%q, %v), want ErrInvalidName", bad, got, err)
		}
	}
}

func TestNormalizeDescription(t *testing.T) {
	if got, err := NormalizeDescription(""); err != nil || got != "" {
		t.Errorf("empty: got (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := NormalizeDescription("    "); err != nil || got != "" {
		t.Errorf("spaces only: got (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := NormalizeDescription("  Przy   oknie  o\u0301  "); err != nil || got != "Przy oknie ó" {
		t.Errorf("collapse + NFC: got (%q, %v), want (Przy oknie ó, nil)", got, err)
	}

	twoHundred := strings.Repeat("ł", 200)
	if got, err := NormalizeDescription(twoHundred); err != nil || got != twoHundred {
		t.Errorf("200 runes: got err=%v, want nil", err)
	}
	if _, err := NormalizeDescription(strings.Repeat("ł", 201)); !errors.Is(err, ErrInvalidDescription) {
		t.Errorf("201 runes: err = %v, want ErrInvalidDescription", err)
	}

	for _, bad := range []string{"line1\nline2", "col1\tcol2", "bad\rdesc", "nul\x00byte"} {
		if got, err := NormalizeDescription(bad); !errors.Is(err, ErrInvalidDescription) {
			t.Errorf("NormalizeDescription(%q) = (%q, %v), want ErrInvalidDescription", bad, got, err)
		}
	}
}

func TestNormalize_InvisibleCharacters(t *testing.T) {
	const family = "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"trailing_zero_width_space", "Stolik 5\u200b", "Stolik 5"},
		{"bidi_override", "\u202eStolik 5", "Stolik 5"},
		{"byte_order_mark", "\ufeffStolik 5", "Stolik 5"},
		{"soft_hyphen", "Sto\u00adlik 5", "Stolik 5"},
		{"trailing_joiner", "Stolik 5\u200d", "Stolik 5"},
		{"joiner_between_letters", "Sto\u200dlik 5", "Stolik 5"},
		{"hidden_between_base_and_accent", "Ogro\u200b\u0301dek", "Ogr\u00f3dek"},
		{"hidden_between_spaces", "Stolik \u200b 5", "Stolik 5"},
		{"emoji_joiner_kept", family, family},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeName(tc.raw)
			if err != nil || got != tc.want {
				t.Errorf("NormalizeName(%+q) = (%+q, %v), want %+q", tc.raw, got, err, tc.want)
			}
			got, err = NormalizeDescription(tc.raw)
			if err != nil || got != tc.want {
				t.Errorf("NormalizeDescription(%+q) = (%+q, %v), want %+q", tc.raw, got, err, tc.want)
			}
		})
	}

	for _, raw := range []string{"\u200b", " \u200b\u200d ", "\u2060"} {
		if _, err := NormalizeName(raw); !errors.Is(err, ErrInvalidName) {
			t.Errorf("NormalizeName(%+q) error = %v, want ErrInvalidName", raw, err)
		}
		if got, err := NormalizeDescription(raw); err != nil || got != "" {
			t.Errorf("NormalizeDescription(%+q) = (%+q, %v), want empty", raw, got, err)
		}
	}
}
