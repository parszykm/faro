package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/dbtest"
)

func connectMigrator(ctx context.Context, t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect as app_migrator: %v", err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func TestService_OwnerLifecycleAndSessions(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	mig := connectMigrator(ctx, t, env.MigratorDSN)
	svc := auth.NewService(env.App)

	const (
		rawEmail = "  Owner@Bistro.PL "
		email    = "owner@bistro.pl"
		pw1      = "initial-strong-password-123"
		pw2      = "rotated-strong-password-456"
	)

	ownerID, err := auth.CreateOwner(ctx, mig, rawEmail, pw1)
	if err != nil {
		t.Fatalf("CreateOwner: %v", err)
	}

	// Case-insensitive duplicate email is rejected.
	if _, err := auth.CreateOwner(ctx, mig, "OWNER@bistro.pl", pw1); !errors.Is(err, auth.ErrOwnerExists) {
		t.Fatalf("duplicate CreateOwner error = %v, want ErrOwnerExists", err)
	}

	// Wrong password and unknown email both return ErrInvalidCredentials.
	if _, _, err := svc.Login(ctx, email, "wrong-password-123456"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("Login(wrong password) error = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := svc.Login(ctx, "nobody@bistro.pl", pw1); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("Login(unknown email) error = %v, want ErrInvalidCredentials", err)
	}

	// Multi-device login (case-insensitive email).
	tok1, sess1, err := svc.Login(ctx, "OWNER@BISTRO.PL", pw1)
	if err != nil {
		t.Fatalf("Login device 1: %v", err)
	}
	if sess1.OwnerID != ownerID || sess1.Email != email || sess1.VenueID != nil {
		t.Fatalf("unexpected sess1: %+v", sess1)
	}

	tok2, sess2, err := svc.Login(ctx, email, pw1)
	if err != nil {
		t.Fatalf("Login device 2: %v", err)
	}
	if tok1 == tok2 || sess1.ID == sess2.ID {
		t.Fatal("device 1 and device 2 received identical session tokens/IDs")
	}

	// Both devices authenticate.
	got1, err := svc.Authenticate(ctx, tok1)
	if err != nil || got1.ID != sess1.ID || got1.Refreshed {
		t.Fatalf("Authenticate(tok1) = (%+v, %v), want id=%s refreshed=false", got1, err, sess1.ID)
	}
	got2, err := svc.Authenticate(ctx, tok2)
	if err != nil || got2.ID != sess2.ID {
		t.Fatalf("Authenticate(tok2) = (%+v, %v), want id=%s", got2, err, sess2.ID)
	}

	// Logging out device 1 revokes only device 1; device 2 remains active.
	if err := svc.Logout(ctx, tok1); err != nil {
		t.Fatalf("Logout(tok1): %v", err)
	}
	if _, err := svc.Authenticate(ctx, tok1); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("Authenticate(logged out tok1) error = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Authenticate(ctx, tok2); err != nil {
		t.Fatalf("Authenticate(tok2 after tok1 logout): %v", err)
	}

	// Login device 3 so multiple sessions exist before password reset.
	tok3, _, err := svc.Login(ctx, email, pw1)
	if err != nil {
		t.Fatalf("Login device 3: %v", err)
	}

	// ResetOwnerPassword for unknown owner returns ErrOwnerNotFound.
	if err := auth.ResetOwnerPassword(ctx, mig, "ghost@bistro.pl", pw2); !errors.Is(err, auth.ErrOwnerNotFound) {
		t.Fatalf("ResetOwnerPassword(unknown) error = %v, want ErrOwnerNotFound", err)
	}

	// ResetOwnerPassword revokes ALL active sessions and invalidates old password.
	if err := auth.ResetOwnerPassword(ctx, mig, "Owner@Bistro.PL", pw2); err != nil {
		t.Fatalf("ResetOwnerPassword: %v", err)
	}
	for i, tok := range []string{tok2, tok3} {
		if _, err := svc.Authenticate(ctx, tok); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("session %d still valid after password reset: err = %v", i+2, err)
		}
	}
	if _, _, err := svc.Login(ctx, email, pw1); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("Login with old password after reset = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := svc.Login(ctx, email, pw2); err != nil {
		t.Fatalf("Login with new password after reset: %v", err)
	}
}

// A reset that lands between password verification and session creation must
// win: the login fails and leaves no session behind.
func TestService_PasswordResetDefeatsInFlightLogin(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	mig := connectMigrator(ctx, t, env.MigratorDSN)

	const (
		email = "race@bistro.pl"
		oldPW = "leaked-old-password-123"
		newPW = "fresh-new-password-456"
	)
	ownerID, err := auth.CreateOwner(ctx, mig, email, oldPW)
	if err != nil {
		t.Fatalf("CreateOwner: %v", err)
	}

	// Login reads the clock after verifying the password and before creating
	// the session, so the clock is a deterministic hook into that window.
	resets := 0
	svc := auth.NewService(env.App, auth.WithClock(func() time.Time {
		resets++
		if err := auth.ResetOwnerPassword(ctx, mig, email, newPW); err != nil {
			t.Errorf("ResetOwnerPassword: %v", err)
		}
		return time.Now()
	}))
	if _, _, err := svc.Login(ctx, email, oldPW); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("Login racing a reset = %v, want ErrInvalidCredentials", err)
	}
	if resets != 1 {
		t.Fatalf("resets = %d, want 1 (the hook did not run in the window)", resets)
	}
	var sessions int
	if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.owner_sessions WHERE owner_id = $1", ownerID).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 0 {
		t.Fatalf("sessions after reset = %d, want 0", sessions)
	}
}

func TestService_SlidingTTLThrottlingCapAndCleanup(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	mig := connectMigrator(ctx, t, env.MigratorDSN)
	svc := auth.NewService(env.App)

	const (
		email = "sliding@bistro.pl"
		pw    = "sliding-session-password-123"
	)
	if _, err := auth.CreateOwner(ctx, mig, email, pw); err != nil {
		t.Fatalf("CreateOwner: %v", err)
	}

	tok, sess, err := svc.Login(ctx, email, pw)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	readTimes := func() (expires, lastSeen time.Time) {
		t.Helper()
		if err := env.Admin.QueryRow(ctx,
			"SELECT expires_at, last_seen_at FROM public.owner_sessions WHERE id = $1", sess.ID,
		).Scan(&expires, &lastSeen); err != nil {
			t.Fatalf("read session times: %v", err)
		}
		return expires, lastSeen
	}

	// 1. Fresh session (< 1h since last_seen_at): Authenticate writes nothing.
	expBefore, seenBefore := readTimes()
	got, err := svc.Authenticate(ctx, tok)
	if err != nil {
		t.Fatalf("Authenticate(fresh): %v", err)
	}
	if got.Refreshed {
		t.Error("fresh session reported Refreshed=true, want false")
	}
	if expAfter, seenAfter := readTimes(); !expAfter.Equal(expBefore) || !seenAfter.Equal(seenBefore) {
		t.Errorf("fresh Authenticate changed (expires_at, last_seen_at) from (%v, %v) to (%v, %v)",
			expBefore, seenBefore, expAfter, seenAfter)
	}

	// 2. Backdate last_seen_at > 1h and pull expires_at slightly earlier so we
	// can observe the sliding extension up to now() + 7 days.
	earlierExp := time.Now().UTC().Add(5 * 24 * time.Hour)
	if _, err := env.Admin.Exec(ctx, `
		UPDATE public.owner_sessions
		   SET last_seen_at = now() - interval '2 hours',
		       expires_at   = $1
		 WHERE id = $2`, earlierExp, sess.ID); err != nil {
		t.Fatalf("backdate session: %v", err)
	}

	got, err = svc.Authenticate(ctx, tok)
	if err != nil {
		t.Fatalf("Authenticate(stale): %v", err)
	}
	if !got.Refreshed {
		t.Error("stale session reported Refreshed=false, want true")
	}
	if !got.ExpiresAt.After(earlierExp.Add(24 * time.Hour)) {
		t.Errorf("extended ExpiresAt = %v, want > %v", got.ExpiresAt, earlierExp.Add(24*time.Hour))
	}

	// Immediate follow-up call is throttled again (Refreshed=false).
	got2, err := svc.Authenticate(ctx, tok)
	if err != nil {
		t.Fatalf("Authenticate(post-refresh): %v", err)
	}
	if got2.Refreshed {
		t.Error("immediate post-refresh session reported Refreshed=true, want false")
	}

	// 3. Hard 30-day cap: expires_at cannot extend past absolute_expires_at.
	nearCap := time.Now().UTC().Add(2 * 24 * time.Hour).Truncate(time.Microsecond)
	if _, err := env.Admin.Exec(ctx, `
		UPDATE public.owner_sessions
		   SET last_seen_at        = now() - interval '2 hours',
		       expires_at          = $1::timestamptz - interval '1 hour',
		       absolute_expires_at = $1::timestamptz
		 WHERE id = $2`, nearCap, sess.ID); err != nil {
		t.Fatalf("set near-cap session: %v", err)
	}

	gotCap, err := svc.Authenticate(ctx, tok)
	if err != nil {
		t.Fatalf("Authenticate(near-cap): %v", err)
	}
	if !gotCap.Refreshed {
		t.Error("near-cap session reported Refreshed=false, want true")
	}
	if !gotCap.ExpiresAt.Equal(nearCap) {
		t.Errorf("near-cap ExpiresAt = %v, want capped at %v", gotCap.ExpiresAt, nearCap)
	}

	// Past the hard cap the session is dead, however recently it was used.
	if _, err := env.Admin.Exec(ctx, `
		UPDATE public.owner_sessions
		   SET last_seen_at        = now(),
		       expires_at          = now() - interval '1 second',
		       absolute_expires_at = now() - interval '1 second'
		 WHERE id = $1`, sess.ID); err != nil {
		t.Fatalf("pass absolute expiry: %v", err)
	}
	if _, err := svc.Authenticate(ctx, tok); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("Authenticate(past absolute_expires_at) = %v, want ErrUnauthenticated", err)
	}

	// 4. Past expires_at -> ErrUnauthenticated, and next Login purges expired rows.
	if _, err := env.Admin.Exec(ctx, `
		UPDATE public.owner_sessions
		   SET expires_at          = now() - interval '1 minute',
		       absolute_expires_at = now() + interval '1 day'
		 WHERE id = $1`, sess.ID); err != nil {
		t.Fatalf("expire session: %v", err)
	}
	if _, err := svc.Authenticate(ctx, tok); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("Authenticate(expired) = %v, want ErrUnauthenticated", err)
	}

	if _, _, err := svc.Login(ctx, email, pw); err != nil {
		t.Fatalf("Login(trigger cleanup): %v", err)
	}
	var expiredRemaining int
	if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.owner_sessions WHERE id = $1", sess.ID).Scan(&expiredRemaining); err != nil {
		t.Fatalf("check opportunistic cleanup: %v", err)
	}
	if expiredRemaining != 0 {
		t.Errorf("expired session still present after next Login: count = %d, want 0", expiredRemaining)
	}
}
