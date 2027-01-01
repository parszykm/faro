package realtime

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/parszykm/faro/internal/db"
)

func signalled(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func mustSubscribe(t *testing.T, h *Hub, v db.VenueID, session uuid.UUID) (updates, revoked <-chan struct{}, unsub func()) {
	t.Helper()
	updates, revoked, unsub, err := h.SubscribeSession(context.Background(), v, session)
	if err != nil {
		t.Fatalf("SubscribeSession: %v", err)
	}
	return updates, revoked, unsub
}

func TestHub_CoalescesAndIsolatesVenues(t *testing.T) {
	h := NewHub(HubConfig{})
	a, b := db.NewVenueID(), db.NewVenueID()
	updatesA1, _, _ := mustSubscribe(t, h, a, uuid.New())
	updatesB, _, _ := mustSubscribe(t, h, b, uuid.New())
	updatesA2, _, err := h.Subscribe(context.Background(), a)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	for range 100 { // never blocks, although nobody reads
		if err := h.Publish(context.Background(), a); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}
	for i, ch := range []<-chan struct{}{updatesA1, updatesA2} {
		if !signalled(ch) {
			t.Errorf("subscriber %d of venue A got no signal", i)
		}
		if signalled(ch) {
			t.Errorf("subscriber %d of venue A got more than one coalesced signal", i)
		}
	}
	if signalled(updatesB) {
		t.Error("venue B was signalled for a change in venue A")
	}
}

func TestHub_PublishIgnoresCancelledContext(t *testing.T) {
	h := NewHub(HubConfig{})
	v := db.NewVenueID()
	updates, _, _ := mustSubscribe(t, h, v, uuid.New())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.Publish(ctx, v); err != nil || !signalled(updates) {
		t.Errorf("Publish with a cancelled context: err = %v, want a delivered signal", err)
	}
}

func TestHub_Limits(t *testing.T) {
	h := NewHub(HubConfig{MaxPerVenue: 2, MaxGlobal: 3})
	a, b := db.NewVenueID(), db.NewVenueID()
	_, _, unsubA := mustSubscribe(t, h, a, uuid.New())
	mustSubscribe(t, h, a, uuid.New())
	refuse := func(v db.VenueID, what string) {
		t.Helper()
		if _, _, _, err := h.SubscribeSession(context.Background(), v, uuid.New()); !errors.Is(err, ErrStreamLimitReached) {
			t.Errorf("%s: err = %v, want ErrStreamLimitReached", what, err)
		}
	}
	refuse(a, "third stream of venue A")
	mustSubscribe(t, h, b, uuid.New())
	refuse(b, "fourth stream overall")

	unsubA()
	unsubA() // idempotent: must release exactly one slot
	mustSubscribe(t, h, a, uuid.New())
	refuse(b, "stream after one released slot was reused")
}

func TestHub_RejectsZeroVenueAndCancelledContext(t *testing.T) {
	h := NewHub(HubConfig{})
	if _, _, err := h.Subscribe(context.Background(), db.VenueID{}); !errors.Is(err, db.ErrNoVenue) {
		t.Errorf("zero venue: err = %v, want db.ErrNoVenue", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := h.Subscribe(ctx, db.NewVenueID()); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context: err = %v, want context.Canceled", err)
	}
}

func TestHub_Revocation(t *testing.T) {
	h := NewHub(HubConfig{})
	v := db.NewVenueID()
	s1, s2, s3 := uuid.New(), uuid.New(), uuid.New()
	_, s1a, unsub1a := mustSubscribe(t, h, v, s1)
	_, s1b, _ := mustSubscribe(t, h, v, s1)
	_, s2a, _ := mustSubscribe(t, h, v, s2)
	_, s3a, unsub3 := mustSubscribe(t, h, v, s3)

	h.RevokeSession(s1)
	h.RevokeSession(s1) // idempotent
	if !signalled(s1a) || !signalled(s1b) {
		t.Error("not every stream of the revoked session was closed")
	}
	if signalled(s2a) || signalled(s3a) {
		t.Error("another session's stream was closed")
	}
	unsub1a() // unsubscribing after revocation is safe

	h.RevokeSessions([]uuid.UUID{s1, s2, s3, uuid.New()})
	if !signalled(s2a) || !signalled(s3a) {
		t.Error("batch revocation missed a stream")
	}
	unsub3()
}

func TestHub_ReleasesAllState(t *testing.T) {
	h := NewHub(HubConfig{MaxPerVenue: 1000, MaxGlobal: 1000})
	venues := []db.VenueID{db.NewVenueID(), db.NewVenueID()}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, session := venues[i%2], uuid.New()
			_, _, unsub, err := h.SubscribeSession(context.Background(), v, session)
			if err != nil {
				t.Errorf("SubscribeSession: %v", err)
				return
			}
			_ = h.Publish(context.Background(), v)
			h.RevokeSession(session)
			unsub()
		}()
	}
	wg.Wait()
	if h.total != 0 || len(h.venues) != 0 || len(h.sessions) != 0 {
		t.Errorf("state left behind: total=%d venues=%d sessions=%d", h.total, len(h.venues), len(h.sessions))
	}
}
