package barauth

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/venue"
)

func TestNormalizeLabel(t *testing.T) {
	cases := []struct {
		name, raw, want string
		wantErr         bool
	}{
		{"empty_means_no_label", "", "", false},
		{"blank_means_no_label", "  ​ ", "", false},
		{"collapsed_and_stripped", "  Main​   Bar ", "Main Bar", false},
		{"emoji_joiner_kept", "👩‍🍳 Bar", "👩‍🍳 Bar", false},
		{"forty_runes", strings.Repeat("ż", 40), strings.Repeat("ż", 40), false},
		{"forty_one_runes", strings.Repeat("ż", 41), "", true},
		{"control_character", "Main\nBar", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeLabel(tc.raw)
			if got != tc.want || errors.Is(err, ErrInvalidLabel) != tc.wantErr {
				t.Errorf("NormalizeLabel(%q) = (%q, %v), want (%q, error %v)", tc.raw, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestMalformedCredentialsRejectedWithoutDatabase(t *testing.T) {
	svc := NewService(nil) // a database call would panic
	for _, token := range []string{"", "not base64!", base64.RawURLEncoding.EncodeToString(make([]byte, 31)), strings.Repeat("A", 4096)} {
		if _, err := svc.Authenticate(context.Background(), token); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("Authenticate(%d bytes) error = %v, want ErrUnauthenticated", len(token), err)
		}
	}
	for _, code := range []string{"", "ABC", "UUUU-UUUU", "0000-00000"} {
		if _, err := svc.ExchangePairingCode(context.Background(), code); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("ExchangePairingCode(%q) error = %v, want ErrInvalidCode", code, err)
		}
	}
}

func TestService_Integration(t *testing.T) {
	env := dbtest.New(t, dbtest.WithMaxConns(8))
	ctx := context.Background()
	venueA := createVenue(ctx, t, env, "bar-a@faro.test", "Venue A")
	venueB := createVenue(ctx, t, env, "bar-b@faro.test", "Venue B")
	svc := NewService(env.App)

	pair := func(t *testing.T, v db.VenueID, label string) RawSession {
		t.Helper()
		code, err := svc.CreatePairingCode(ctx, v, label)
		if err != nil {
			t.Fatalf("CreatePairingCode: %v", err)
		}
		sess, err := svc.ExchangePairingCode(ctx, code.Code)
		if err != nil {
			t.Fatalf("ExchangePairingCode: %v", err)
		}
		return sess
	}

	t.Run("pair_and_authenticate", func(t *testing.T) {
		code, err := svc.CreatePairingCode(ctx, venueA, "  Main   Bar ")
		if err != nil {
			t.Fatalf("CreatePairingCode: %v", err)
		}
		if left := time.Until(code.ExpiresAt); code.Label != "Main Bar" || left < 9*time.Minute || left > PairingCodeTTL {
			t.Errorf("code label = %q, valid for %s", code.Label, left)
		}
		// Typed by hand: lower case, with a hyphen.
		raw, err := svc.ExchangePairingCode(ctx, strings.ToLower(code.Code[:4]+"-"+code.Code[4:]))
		if err != nil {
			t.Fatalf("ExchangePairingCode: %v", err)
		}
		got, err := svc.Authenticate(ctx, raw.Token)
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if got.ID != raw.Session.ID || got.VenueID != venueA || got.VenueName != "Venue A" || got.Label != "Main Bar" || got.Refreshed {
			t.Errorf("session = %+v", got)
		}
		if _, err := svc.ExchangePairingCode(ctx, code.Code); !errors.Is(err, ErrCodeNotFoundOrExpired) {
			t.Errorf("second exchange error = %v, want ErrCodeNotFoundOrExpired", err)
		}
	})

	t.Run("concurrent_exchange_has_one_winner", func(t *testing.T) {
		code, err := svc.CreatePairingCode(ctx, venueA, "")
		if err != nil {
			t.Fatalf("CreatePairingCode: %v", err)
		}
		errs := make(chan error, 8)
		for range cap(errs) {
			go func() {
				_, err := svc.ExchangePairingCode(ctx, code.Code)
				errs <- err
			}()
		}
		wins := 0
		for range cap(errs) {
			if err := <-errs; err == nil {
				wins++
			} else if !errors.Is(err, ErrCodeNotFoundOrExpired) {
				t.Errorf("exchange error = %v", err)
			}
		}
		if wins != 1 {
			t.Errorf("successful exchanges = %d, want 1", wins)
		}
	})

	t.Run("expired_code_and_session_rejected", func(t *testing.T) {
		past := NewService(env.App, WithClock(func() time.Time { return time.Now().Add(-PairingCodeTTL - time.Minute) }))
		code, err := past.CreatePairingCode(ctx, venueA, "")
		if err != nil {
			t.Fatalf("CreatePairingCode: %v", err)
		}
		if _, err := svc.ExchangePairingCode(ctx, code.Code); !errors.Is(err, ErrCodeNotFoundOrExpired) {
			t.Errorf("expired code error = %v, want ErrCodeNotFoundOrExpired", err)
		}

		sess := pair(t, venueA, "")
		setSession(ctx, t, env, sess.Session.ID, "expires_at = now() - interval '1 second'")
		if _, err := svc.Authenticate(ctx, sess.Token); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("expired session error = %v, want ErrUnauthenticated", err)
		}
		list, err := svc.ListSessions(ctx, venueA)
		if err != nil {
			t.Fatalf("ListSessions: %v", err)
		}
		if slices.ContainsFunc(list, func(s SessionInfo) bool { return s.ID == sess.Session.ID }) {
			t.Error("expired session is listed")
		}
	})

	t.Run("sliding_refresh", func(t *testing.T) {
		sess := pair(t, venueA, "")
		setSession(ctx, t, env, sess.Session.ID, "last_seen_at = now() - interval '2 hours', expires_at = now() + interval '1 day'")
		got, err := svc.Authenticate(ctx, sess.Token)
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if !got.Refreshed || time.Until(got.ExpiresAt) < SessionSlidingTTL-time.Hour {
			t.Errorf("refreshed = %v, expires at %s; want about %s ahead", got.Refreshed, got.ExpiresAt, SessionSlidingTTL)
		}
	})

	t.Run("list_and_revoke_are_venue_scoped", func(t *testing.T) {
		if _, err := svc.RevokeAllSessions(ctx, venueA); err != nil {
			t.Fatalf("reset venue A: %v", err)
		}
		a1, a2, a3 := pair(t, venueA, "one"), pair(t, venueA, ""), pair(t, venueA, "three")
		b := pair(t, venueB, "other venue")

		list, err := svc.ListSessions(ctx, venueA)
		if err != nil {
			t.Fatalf("ListSessions: %v", err)
		}
		var ids []uuid.UUID
		for _, s := range list {
			ids = append(ids, s.ID)
		}
		if want := []uuid.UUID{a3.Session.ID, a2.Session.ID, a1.Session.ID}; !slices.Equal(ids, want) {
			t.Fatalf("venue A sessions = %v, want newest first %v", ids, want)
		}
		if list[0].Label != "three" || list[1].Label != "" {
			t.Errorf("labels = %q, %q", list[0].Label, list[1].Label)
		}

		if err := svc.RevokeSession(ctx, venueA, b.Session.ID); !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("revoking another venue's session: error = %v, want ErrSessionNotFound", err)
		}
		if err := svc.RevokeSession(ctx, venueA, a1.Session.ID); err != nil {
			t.Fatalf("RevokeSession: %v", err)
		}
		if _, err := svc.Authenticate(ctx, a1.Token); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("revoked session error = %v, want ErrUnauthenticated", err)
		}

		revoked, err := svc.RevokeAllSessions(ctx, venueA)
		if err != nil {
			t.Fatalf("RevokeAllSessions: %v", err)
		}
		if len(revoked) != 2 || !slices.Contains(revoked, a2.Session.ID) || !slices.Contains(revoked, a3.Session.ID) {
			t.Errorf("revoked = %v, want the two remaining venue A sessions", revoked)
		}
		if _, err := svc.Authenticate(ctx, b.Token); err != nil {
			t.Errorf("venue B session after venue A revoke-all: %v", err)
		}
	})
}

func createVenue(ctx context.Context, t *testing.T, env *dbtest.Env, email, name string) db.VenueID {
	t.Helper()
	conn, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer conn.Close(context.Background())
	owner, err := auth.CreateOwner(ctx, conn, email, "strong-password-123")
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	v, err := venue.NewService(env.App).Create(ctx, owner, name)
	if err != nil {
		t.Fatalf("create venue: %v", err)
	}
	return v.ID
}

func setSession(ctx context.Context, t *testing.T, env *dbtest.Env, id uuid.UUID, assignments string) {
	t.Helper()
	if _, err := env.Admin.Exec(ctx, "UPDATE public.bar_sessions SET "+assignments+" WHERE id = $1", id); err != nil {
		t.Fatalf("update session: %v", err)
	}
}
