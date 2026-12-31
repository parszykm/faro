package queue

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/venue"
)

type fixture struct {
	env      *dbtest.Env
	migrator *pgx.Conn
	svc      *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	env := dbtest.New(t, dbtest.WithMaxConns(8))
	conn, err := pgx.Connect(context.Background(), env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &fixture{env: env, migrator: conn, svc: NewService(env.App)}
}

func (f *fixture) venue(t *testing.T, email string) db.VenueID {
	t.Helper()
	ctx := context.Background()
	owner, err := auth.CreateOwner(ctx, f.migrator, email, "strong-password-123")
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	v, err := venue.NewService(f.env.App).Create(ctx, owner, "Venue "+email)
	if err != nil {
		t.Fatalf("create venue: %v", err)
	}
	return v.ID
}

// lamps registers and pairs one lamp per name, and returns their identities as
// resolved from their real secrets.
func (f *fixture) lamps(t *testing.T, v db.VenueID, names ...string) []DeviceIdentity {
	t.Helper()
	ctx := context.Background()
	registered, err := lamp.Register(ctx, f.migrator, len(names))
	if err != nil {
		t.Fatalf("register lamps: %v", err)
	}
	out := make([]DeviceIdentity, len(names))
	for i, name := range names {
		if _, err := lamp.NewService(f.env.App).Pair(ctx, v, registered[i].PairingCode, name, "about "+name); err != nil {
			t.Fatalf("pair lamp: %v", err)
		}
		hash, _ := lamp.HashDeviceSecret(registered[i].DeviceSecret)
		if out[i], err = f.svc.AuthenticateDevice(ctx, hash); err != nil {
			t.Fatalf("AuthenticateDevice: %v", err)
		}
	}
	return out
}

func (f *fixture) register(t *testing.T, dev DeviceIdentity, pressedAgo time.Duration) bool {
	t.Helper()
	created, err := f.svc.RegisterCall(context.Background(), dev, pressedAgo)
	if err != nil {
		t.Fatalf("RegisterCall: %v", err)
	}
	return created
}

func (f *fixture) list(t *testing.T, v db.VenueID) Snapshot {
	t.Helper()
	snap, err := f.svc.ListActive(context.Background(), v)
	if err != nil {
		t.Fatalf("ListActive: %v", err)
	}
	return snap
}

func tables(s Snapshot) []string {
	out := []string{}
	for _, c := range s.Calls {
		out = append(out, c.TableName)
	}
	return out
}

func TestAuthenticateDevice(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v := f.venue(t, "device@faro.test")
	if dev := f.lamps(t, v, "T1")[0]; dev.VenueID != v {
		t.Errorf("venue = %s, want %s", dev.VenueID, v)
	}

	unpaired, err := lamp.Register(ctx, f.migrator, 1)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	hash, _ := lamp.HashDeviceSecret(unpaired[0].DeviceSecret)
	if _, err := f.svc.AuthenticateDevice(ctx, hash); !errors.Is(err, ErrUnpairedLamp) {
		t.Errorf("unpaired lamp error = %v, want ErrUnpairedLamp", err)
	}
	if _, err := f.svc.AuthenticateDevice(ctx, make([]byte, 32)); !errors.Is(err, ErrUnknownDevice) {
		t.Errorf("unknown secret error = %v, want ErrUnknownDevice", err)
	}
}

func TestQueue_FIFOAndIsolation(t *testing.T) {
	f := newFixture(t)
	venueA, venueB := f.venue(t, "a@faro.test"), f.venue(t, "b@faro.test")
	a := f.lamps(t, venueA, "T1", "T2", "T3")
	b := f.lamps(t, venueB, "Other")

	empty := f.list(t, venueA)
	if empty.Calls == nil || len(empty.Calls) != 0 || empty.EscalationThresholdSeconds != 300 || time.Since(empty.ServerTime).Abs() > time.Minute {
		t.Errorf("empty snapshot = %+v", empty)
	}

	f.register(t, a[0], 0)
	f.register(t, a[1], 0)
	f.register(t, b[0], 0)
	// Pressed first, delivered last.
	f.register(t, a[2], 10*time.Second)

	snap := f.list(t, venueA)
	if got, want := tables(snap), []string{"T3", "T1", "T2"}; !slices.Equal(got, want) {
		t.Errorf("venue A queue = %v, want %v", got, want)
	}
	if c := snap.Calls[0]; c.LampID != a[2].LampID || c.Description != "about T3" {
		t.Errorf("first call = %+v", c)
	}
	if got := tables(f.list(t, venueB)); !slices.Equal(got, []string{"Other"}) {
		t.Errorf("venue B queue = %v, want [Other]", got)
	}

	// A lamp cannot enter another venue's queue.
	mixed := DeviceIdentity{LampID: f.lamps(t, venueB, "Idle")[0].LampID, VenueID: venueA}
	if _, err := f.svc.RegisterCall(context.Background(), mixed, 0); !errors.Is(err, ErrUnpairedLamp) {
		t.Errorf("foreign lamp error = %v, want ErrUnpairedLamp", err)
	}
	if _, err := f.svc.RegisterCall(context.Background(), DeviceIdentity{LampID: a[0].LampID}, 0); !errors.Is(err, db.ErrNoVenue) {
		t.Errorf("zero venue error = %v, want db.ErrNoVenue", err)
	}
}

func TestRegisterCall_PressedAgoClamped(t *testing.T) {
	f := newFixture(t)
	v := f.venue(t, "clamp@faro.test")
	cases := []struct {
		name       string
		pressedAgo time.Duration
		want       time.Duration
	}{
		{"negative", -time.Hour, 0},
		{"zero", 0, 0},
		{"inside", 15 * time.Second, 15 * time.Second},
		{"too_old", time.Hour, MaxPressedAgo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := f.lamps(t, v, tc.name)[0]
			f.register(t, dev, tc.pressedAgo)
			var backdated float64
			// created_at is the same transaction's now().
			if err := f.env.Admin.QueryRow(context.Background(),
				"SELECT extract(epoch FROM created_at - called_at)::float8 FROM public.active_calls WHERE lamp_id = $1", dev.LampID,
			).Scan(&backdated); err != nil {
				t.Fatalf("read call: %v", err)
			}
			if backdated != tc.want.Seconds() {
				t.Errorf("backdated by %vs, want %vs", backdated, tc.want.Seconds())
			}
		})
	}
}

func TestRegisterCall_Deduplication(t *testing.T) {
	f := newFixture(t)
	v := f.venue(t, "dedup@faro.test")
	devs := f.lamps(t, v, "T1", "T2")

	const workers = 8
	created := make(chan bool, workers)
	errs := make(chan error, workers)
	for range workers {
		go func() {
			ok, err := f.svc.RegisterCall(context.Background(), devs[0], 0)
			created <- ok
			errs <- err
		}()
	}
	wins := 0
	for range workers {
		if err := <-errs; err != nil {
			t.Fatalf("RegisterCall: %v", err)
		}
		if <-created {
			wins++
		}
	}
	if wins != 1 {
		t.Errorf("concurrent clicks created %d calls, want 1", wins)
	}

	f.register(t, devs[1], 0)
	before := f.list(t, v)
	// A delayed earlier press must not move the call that is already waiting.
	if f.register(t, devs[1], MaxPressedAgo) {
		t.Error("repeated click reported a new call")
	}
	after := f.list(t, v)
	if !slices.Equal(before.Calls, after.Calls) {
		t.Errorf("queue changed after repeated click:\n before %+v\n after  %+v", before.Calls, after.Calls)
	}
}

func TestRegisterCall_LateRetryAfterDismissal(t *testing.T) {
	f := newFixture(t)
	v := f.venue(t, "retry@faro.test")
	dev := f.lamps(t, v, "T1")[0]
	f.register(t, dev, 0)
	if _, err := f.env.Admin.Exec(context.Background(),
		"UPDATE public.active_calls SET dismissed_at = now() - interval '5 seconds' WHERE lamp_id = $1", dev.LampID); err != nil {
		t.Fatalf("dismiss: %v", err)
	}

	if f.register(t, dev, 10*time.Second) {
		t.Error("retry of a press older than the dismissal created a call")
	}
	if n := len(f.list(t, v).Calls); n != 0 {
		t.Errorf("queue length after late retry = %d, want 0", n)
	}
	if !f.register(t, dev, 0) {
		t.Error("new press after the dismissal did not create a call")
	}
}

func TestListActive_EscalationThresholdOption(t *testing.T) {
	f := newFixture(t)
	v := f.venue(t, "threshold@faro.test")
	for _, tc := range []struct {
		option time.Duration
		want   int
	}{{10 * time.Second, 10}, {0, 300}} {
		t.Run(fmt.Sprint(tc.option), func(t *testing.T) {
			snap, err := NewService(f.env.App, WithEscalationThreshold(tc.option)).ListActive(context.Background(), v)
			if err != nil {
				t.Fatalf("ListActive: %v", err)
			}
			if snap.EscalationThresholdSeconds != tc.want {
				t.Errorf("threshold = %d, want %d", snap.EscalationThresholdSeconds, tc.want)
			}
		})
	}
}
