package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHashAndVerifyPassword(t *testing.T) {
	ctx := context.Background()
	const plain = "correct-horse-battery-staple"

	encoded, err := HashPassword(ctx, plain)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected PHC header: %q", encoded)
	}

	ok, err := VerifyPassword(ctx, plain, encoded)
	if err != nil {
		t.Fatalf("VerifyPassword(valid): %v", err)
	}
	if !ok {
		t.Fatal("VerifyPassword(valid) = false, want true")
	}

	ok, err = VerifyPassword(ctx, "wrong-horse-battery-staple", encoded)
	if err != nil {
		t.Fatalf("VerifyPassword(wrong): %v", err)
	}
	if ok {
		t.Fatal("VerifyPassword(wrong) = true, want false")
	}

	// Overlong password at login must fail cleanly without erroring or DoSing.
	ok, err = VerifyPassword(ctx, strings.Repeat("a", MaxPasswordBytes+1), encoded)
	if err != nil {
		t.Fatalf("VerifyPassword(overlong): %v", err)
	}
	if ok {
		t.Fatal("VerifyPassword(overlong) = true, want false")
	}
}

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		name    string
		plain   string
		wantErr bool
	}{
		{"empty", "", true},
		{"too_short_11", "12345678901", true},
		{"exact_min_12", "123456789012", false},
		{"unicode_12_runes", "żółćęśąźń123", false},
		{"exact_max_128_bytes", strings.Repeat("x", 128), false},
		{"over_max_129_bytes", strings.Repeat("x", 129), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePassword(tc.plain)
			if tc.wantErr && !errors.Is(err, ErrWeakPassword) {
				t.Fatalf("ValidatePassword(%q) = %v, want ErrWeakPassword", tc.plain, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidatePassword(%q) = %v, want nil", tc.plain, err)
			}
		})
	}
}

func TestParsePHC_RejectsMalformed(t *testing.T) {
	bad := []string{
		"",
		"$bcrypt$v=19$m=19456,t=2,p=1$AAAA$BBBB",
		"$argon2id$v=18$m=19456,t=2,p=1$AAAA$BBBB",
		"$argon2id$v=19$m=0,t=2,p=1$AAAA$BBBB",
		"$argon2id$v=19$m=19456,t=2$AAAA$BBBB",
		"$argon2id$v=19$m=19456,t=2,p=999$AAAA$BBBB",
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$BBBB",
		"$argon2id$v=19$m=19456,t=2,p=1$AAAA$!!!",
	}
	ctx := context.Background()
	for _, encoded := range bad {
		if _, err := VerifyPassword(ctx, "some-long-password", encoded); err == nil {
			t.Errorf("VerifyPassword accepted malformed hash %q", encoded)
		}
	}
}

func TestHasher_SemaphoreHonorsContextCancel(t *testing.T) {
	h := NewHasher(1)
	// Saturate the single semaphore slot.
	h.sem <- struct{}{}
	defer func() { <-h.sem }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := h.Hash(ctx, "valid-long-password"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Hash with saturated semaphore and canceled ctx = %v, want context.Canceled", err)
	}
	if err := h.VerifyDummy(ctx, "valid-long-password"); !errors.Is(err, context.Canceled) {
		t.Fatalf("VerifyDummy with saturated semaphore and canceled ctx = %v, want context.Canceled", err)
	}
}

func TestHasher_CapsConcurrentHashesAtThree(t *testing.T) {
	h := NewHasher(0) // production default
	for range 3 {
		if err := h.acquire(context.Background()); err != nil {
			t.Fatalf("acquire within cap: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := h.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("4th acquire = %v, want context.DeadlineExceeded", err)
	}
	h.release()
	if err := h.acquire(context.Background()); err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
}

func TestLogin_OverlongPasswordRejectedBeforeLookup(t *testing.T) {
	// The nil database proves that no lookup happens: known and unknown emails
	// take the same path, so timing cannot reveal which accounts exist.
	svc := NewService(nil)
	_, _, err := svc.Login(context.Background(), "owner@faro.test", strings.Repeat("a", MaxPasswordBytes+1))
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Login(overlong password) = %v, want ErrInvalidCredentials", err)
	}
}

func TestVerifyDummyAndGeneratePassword(t *testing.T) {
	if err := VerifyDummy(context.Background(), "anything"); err != nil {
		t.Fatalf("VerifyDummy: %v", err)
	}

	p1, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword: %v", err)
	}
	p2, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword second: %v", err)
	}
	if len(p1) != 24 {
		t.Fatalf("generated password length = %d, want 24", len(p1))
	}
	if p1 == p2 {
		t.Fatal("GeneratePassword returned identical values")
	}
	if err := ValidatePassword(p1); err != nil {
		t.Fatalf("generated password failed ValidatePassword: %v", err)
	}
}

func TestNormalizeEmail(t *testing.T) {
	good := []struct {
		raw  string
		want string
	}{
		{"Owner@Bistro.PL", "owner@bistro.pl"},
		{"  owner+bar@faro.local \t", "owner+bar@faro.local"},
		{"a@b", "a@b"},
	}
	for _, tc := range good {
		got, err := NormalizeEmail(tc.raw)
		if err != nil {
			t.Errorf("NormalizeEmail(%q) error = %v, want %q", tc.raw, err, tc.want)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	bad := []string{
		"",
		"   ",
		"no-at-sign",
		"@example.com",
		"owner@",
		"a@b@c.com",
		"own er@bistro.pl",
		"owner@bistro..pl",
		"owner@.bistro.pl",
		"owner@bistro.pl.",
		"owner\n@bistro.pl",
		strings.Repeat("a", 65) + "@example.com",
		"a@" + strings.Repeat("b", 253),
	}
	for _, raw := range bad {
		if got, err := NormalizeEmail(raw); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("NormalizeEmail(%q) = (%q, %v), want ErrInvalidEmail", raw, got, err)
		}
	}
}
