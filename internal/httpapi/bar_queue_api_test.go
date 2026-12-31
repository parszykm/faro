package httpapi_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/lamp"
)

type apiQueue struct {
	Venue struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"venue"`
	ServerTime time.Time `json:"server_time"`
	Threshold  int       `json:"escalation_threshold_seconds"`
	Calls      []struct {
		LampID      string    `json:"lamp_id"`
		TableName   string    `json:"table_name"`
		Description string    `json:"description"`
		CalledAt    time.Time `json:"called_at"`
	} `json:"calls"`
}

func (q apiQueue) tables() []string {
	out := []string{}
	for _, c := range q.Calls {
		out = append(out, c.TableName)
	}
	return out
}

// restaurant is a signed-in owner with a venue and paired lamps.
type restaurant struct {
	owner   *http.Client
	secrets map[string]string // table name -> device secret
}

func (h *apiTestHarness) expect(t *testing.T, want int, c *http.Client, method, path string, body any, headers map[string]string) *http.Response {
	t.Helper()
	resp := h.doJSON(t, c, method, path, body, headers)
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d, want %d", method, path, resp.StatusCode, want)
	}
	return resp
}

func (h *apiTestHarness) registerLamp(t *testing.T) lamp.RegisteredLamp {
	t.Helper()
	lamps, err := lamp.Register(context.Background(), h.mig, 1)
	if err != nil {
		t.Fatalf("register lamp: %v", err)
	}
	return lamps[0]
}

func (h *apiTestHarness) newRestaurant(t *testing.T, email, name string, tables ...string) *restaurant {
	t.Helper()
	const pw = "strong-queue-api-pass-123"
	h.seedOwner(t, email, pw)
	r := &restaurant{owner: h.newClient(t), secrets: map[string]string{}}
	h.expect(t, http.StatusOK, r.owner, "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": pw}, nil)
	h.expect(t, http.StatusCreated, r.owner, "POST", "/api/v1/venue", map[string]string{"name": name}, nil)
	for _, table := range tables {
		l := h.registerLamp(t)
		h.expect(t, http.StatusCreated, r.owner, "POST", "/api/v1/lamps/pair",
			map[string]string{"pairing_code": l.PairingCode, "name": table}, nil)
		r.secrets[table] = l.DeviceSecret
	}
	return r
}

// pairTablet returns a client holding a new bar session, and the session id.
func (h *apiTestHarness) pairTablet(t *testing.T, r *restaurant, label string) (*http.Client, string) {
	t.Helper()
	code := decodeBody[struct{ Code string }](t,
		h.expect(t, http.StatusCreated, r.owner, "POST", "/api/v1/bar-access/codes", map[string]string{"label": label}, nil))
	tablet := h.newClient(t)
	paired := decodeBody[struct{ Session struct{ ID string } }](t,
		h.expect(t, http.StatusOK, tablet, "POST", "/api/v1/bar/pair", map[string]string{"pairing_code": code.Code}, nil))
	return tablet, paired.Session.ID
}

func (h *apiTestHarness) press(t *testing.T, secret, body, ip string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+"/api/v1/device/call", strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Fly-Client-IP", ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST device call: %v", err)
	}
	resp.Body.Close()
	return resp
}

func (h *apiTestHarness) mustPress(t *testing.T, secret, body string) {
	t.Helper()
	if resp := h.press(t, secret, body, "192.0.2.1"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("device call = %d, want 202", resp.StatusCode)
	}
}

func (h *apiTestHarness) barQueue(t *testing.T, tablet *http.Client) apiQueue {
	t.Helper()
	return decodeBody[apiQueue](t, h.expect(t, http.StatusOK, tablet, "GET", "/api/v1/bar/queue", nil, nil))
}

// queueStream delivers the "queue" events of an open stream. The channel
// closes when the server ends the stream.
type queueStream struct {
	events <-chan apiQueue
	resp   *http.Response
}

func (h *apiTestHarness) openStream(t *testing.T, c *http.Client, path string) queueStream {
	t.Helper()
	resp := h.expect(t, http.StatusOK, c, "GET", path, nil, nil)
	events := make(chan apiQueue, 100)
	go func() {
		defer close(events)
		name := ""
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				name = v
			} else if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok && name == "queue" {
				var q apiQueue
				if err := json.Unmarshal([]byte(v), &q); err != nil {
					t.Errorf("queue event: %v", err)
				}
				events <- q
			}
		}
	}()
	return queueStream{events: events, resp: resp}
}

func (s queueStream) next(t *testing.T, want ...string) apiQueue {
	t.Helper()
	select {
	case q, ok := <-s.events:
		if !ok {
			t.Fatalf("stream ended, want a queue event with %v", want)
		}
		if got := q.tables(); !slices.Equal(got, append([]string{}, want...)) {
			t.Fatalf("queue event = %v, want %v", got, want)
		}
		return q
	case <-time.After(3 * time.Second):
		t.Fatalf("no queue event within 3 s, want %v", want)
	}
	return apiQueue{}
}

func (s queueStream) quiet(t *testing.T, why string) {
	t.Helper()
	select {
	case q, ok := <-s.events:
		t.Fatalf("%s: got event %v (open=%v), want none", why, q.tables(), ok)
	case <-time.After(200 * time.Millisecond):
	}
}

func (s queueStream) ends(t *testing.T, why string) {
	t.Helper()
	select {
	case q, ok := <-s.events:
		if ok {
			t.Fatalf("%s: got event %v, want the stream to end", why, q.tables())
		}
	case <-time.After(time.Second):
		t.Fatalf("%s: stream still open after 1 s", why)
	}
}

func newQueueHarness(t *testing.T) *apiTestHarness {
	return newAPITestHarness(t, auth.LoginLimiterConfig{IPBurst: 100, EmailBurst: 100})
}

func randomSecret() string {
	raw := slices.Concat(uuidBytes(), uuidBytes())
	return base64.RawURLEncoding.EncodeToString(raw)
}

func uuidBytes() []byte { u := uuid.New(); return u[:] }

func TestQueueAPI_LiveFIFOAndVenueIsolation(t *testing.T) {
	h := newQueueHarness(t)
	a := h.newRestaurant(t, "queue-a@faro.test", "Venue A", "T1", "T2", "T3")
	b := h.newRestaurant(t, "queue-b@faro.test", "Venue B", "Other")
	tabletA, _ := h.pairTablet(t, a, "Main Bar")
	tabletB, _ := h.pairTablet(t, b, "")

	barA := h.openStream(t, tabletA, "/api/v1/bar/stream")
	consoleA := h.openStream(t, a.owner, "/api/v1/venue/stream")
	barB := h.openStream(t, tabletB, "/api/v1/bar/stream")
	if q := barA.next(t); q.Threshold != 300 || q.Calls == nil || time.Since(q.ServerTime).Abs() > time.Minute {
		t.Errorf("first snapshot = %+v", q)
	}
	consoleA.next(t)
	barB.next(t)

	h.mustPress(t, a.secrets["T1"], "")
	first := barA.next(t, "T1")
	consoleA.next(t, "T1")

	// Unknown fields come from newer firmware.
	h.mustPress(t, a.secrets["T2"], `{"battery_mv":3700}`)
	barA.next(t, "T1", "T2")
	consoleA.next(t, "T1", "T2")

	// A repeated click changes nothing, even when it claims an earlier press.
	h.mustPress(t, a.secrets["T1"], `{"pressed_ms_ago":30000}`)
	barA.quiet(t, "repeated click")

	// Pressed before the others, delivered last. The value is clamped to 30 s.
	h.mustPress(t, a.secrets["T3"], `{"pressed_ms_ago":999999999}`)
	q := barA.next(t, "T3", "T1", "T2")
	if ago := first.Calls[0].CalledAt.Sub(q.Calls[0].CalledAt); ago > 30*time.Second {
		t.Errorf("T3 was backdated by at least %s, want at most 30 s", ago)
	}
	if !q.Calls[1].CalledAt.Equal(first.Calls[0].CalledAt) {
		t.Error("repeated click changed called_at")
	}

	barB.quiet(t, "calls of venue A")
	h.mustPress(t, b.secrets["Other"], `{"pressed_ms_ago":-5}`)
	barB.next(t, "Other")
	consoleA.next(t, "T3", "T1", "T2")
	consoleA.quiet(t, "call of venue B")

	snap := h.barQueue(t, tabletA)
	if snap.Venue.Name != "Venue A" || !slices.Equal(snap.tables(), []string{"T3", "T1", "T2"}) {
		t.Errorf("GET bar queue = %+v", snap)
	}

	// The lamp list reports the same calls.
	lamps := decodeBody[struct {
		Lamps []struct {
			Name         string     `json:"name"`
			ActiveCallAt *time.Time `json:"active_call_at"`
		} `json:"lamps"`
	}](t, h.expect(t, http.StatusOK, a.owner, "GET", "/api/v1/lamps", nil, nil))
	for _, l := range lamps.Lamps {
		if l.ActiveCallAt == nil {
			t.Errorf("lamp %s has no active_call_at while it is calling", l.Name)
		}
	}
}

func TestQueueAPI_DeviceRejectionsAndSharedIP(t *testing.T) {
	var logs syncBuffer
	h := newAPITestHarnessWith(t, auth.LoginLimiterConfig{}, auth.AttemptLimiterConfig{},
		slog.New(slog.NewJSONHandler(&logs, nil)))
	tables := []string{"T1", "T2", "T3", "T4", "T5"}
	r := h.newRestaurant(t, "nat@faro.test", "NAT", tables...)
	tablet, _ := h.pairTablet(t, r, "")
	const ip = "203.0.113.50"

	unpaired := h.registerLamp(t)
	for name, tc := range map[string]struct {
		secret, body string
		want         int
	}{
		"missing_header": {"", "", http.StatusUnauthorized},
		"malformed":      {"not-a-secret", "", http.StatusUnauthorized},
		"unknown":        {randomSecret(), "", http.StatusUnauthorized},
		"unpaired":       {unpaired.DeviceSecret, "", http.StatusForbidden},
		"bad_body":       {r.secrets["T1"], `{"pressed_ms_ago":"soon"}`, http.StatusBadRequest},
	} {
		if resp := h.press(t, tc.secret, tc.body, "192.0.2.99"); resp.StatusCode != tc.want {
			t.Errorf("%s = %d, want %d", name, resp.StatusCode, tc.want)
		}
	}
	if q := h.barQueue(t, tablet); len(q.Calls) != 0 {
		t.Errorf("rejected calls entered the queue: %v", q.tables())
	}

	// Each lamp calls once, then someone on the same network floods.
	for _, table := range tables {
		if resp := h.press(t, r.secrets[table], "", ip); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s = %d, want 202", table, resp.StatusCode)
		}
	}
	limited := 0
	for i := range 40 {
		secret := randomSecret()
		if i%2 == 0 {
			secret = "malformed"
		}
		resp := h.press(t, secret, "", ip)
		if resp.StatusCode == http.StatusTooManyRequests {
			limited++
			if resp.Header.Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
		}
	}
	if limited < 20 {
		t.Errorf("limited requests = %d of 40, want at least 20", limited)
	}
	for _, table := range tables {
		if resp := h.press(t, r.secrets[table], "", ip); resp.StatusCode != http.StatusAccepted {
			t.Errorf("%s during the flood = %d, want 202", table, resp.StatusCode)
		}
	}

	// One runaway lamp is limited on its own.
	var last *http.Response
	for range 15 {
		last = h.press(t, r.secrets["T1"], "", "198.51.100.8")
	}
	if last.StatusCode != http.StatusTooManyRequests || last.Header.Get("Retry-After") == "" {
		t.Errorf("runaway lamp = %d, want 429 with Retry-After", last.StatusCode)
	}

	out := logs.String()
	for what, secret := range map[string]string{
		"device secret": r.secrets["T1"], "unpaired secret": unpaired.DeviceSecret, "client IP": ip, "header": "Bearer",
	} {
		if strings.Contains(out, secret) {
			t.Errorf("logs contain the %s", what)
		}
	}
}

func TestQueueAPI_BarPairing(t *testing.T) {
	h := newQueueHarness(t)
	r := h.newRestaurant(t, "pairing@faro.test", "Pairing")
	tablet := h.newClient(t)

	h.expect(t, http.StatusUnauthorized, tablet, "GET", "/api/v1/bar/queue", nil, nil)
	h.expect(t, http.StatusUnauthorized, tablet, "GET", "/api/v1/bar/stream", nil, nil)
	h.expect(t, http.StatusUnauthorized, tablet, "POST", "/api/v1/bar-access/codes", map[string]string{}, nil)
	// An owner session is not a bar session.
	h.expect(t, http.StatusUnauthorized, r.owner, "GET", "/api/v1/bar/queue", nil, nil)

	bad := decodeBody[apiErrorBody](t, h.expect(t, http.StatusBadRequest, r.owner, "POST", "/api/v1/bar-access/codes",
		map[string]string{"label": strings.Repeat("x", 41)}, nil))
	if bad.Code != "invalid_label" {
		t.Errorf("error code = %q, want invalid_label", bad.Code)
	}

	created := decodeBody[struct {
		Code      string    `json:"code"`
		Label     string    `json:"label"`
		ExpiresAt time.Time `json:"expires_at"`
	}](t, h.expect(t, http.StatusCreated, r.owner, "POST", "/api/v1/bar-access/codes", map[string]string{"label": " Main  Bar "}, nil))
	if len(created.Code) != 9 || created.Code[4] != '-' || created.Label != "Main Bar" || time.Until(created.ExpiresAt) > 10*time.Minute {
		t.Errorf("created code = %+v", created)
	}
	body := map[string]string{"pairing_code": created.Code}

	h.expect(t, http.StatusForbidden, tablet, "POST", "/api/v1/bar/pair", body, map[string]string{"Origin": "https://evil.example"})
	h.expect(t, http.StatusBadRequest, tablet, "POST", "/api/v1/bar/pair", map[string]string{"pairing_code": "nope"}, nil)

	resp := h.expect(t, http.StatusOK, tablet, "POST", "/api/v1/bar/pair", body, nil)
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v, want one", cookies)
	}
	c := cookies[0]
	if c.Name != "faro_bar_session" || c.Path != "/api/v1/bar" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode ||
		time.Until(c.Expires) < 29*24*time.Hour {
		t.Errorf("cookie attributes = %+v", c)
	}
	if q := h.barQueue(t, tablet); q.Venue.Name != "Pairing" {
		t.Errorf("queue venue = %q", q.Venue.Name)
	}
	// Opening a stream renews the cookie.
	if s := h.openStream(t, tablet, "/api/v1/bar/stream"); len(s.resp.Cookies()) != 1 || s.resp.Cookies()[0].Value != c.Value {
		t.Errorf("stream cookies = %v, want the renewed bar cookie", s.resp.Cookies())
	}

	used := decodeBody[apiErrorBody](t, h.expect(t, http.StatusNotFound, h.newClient(t), "POST", "/api/v1/bar/pair", body, nil))
	if used.Code != "invalid_or_expired_code" {
		t.Errorf("error code = %q, want invalid_or_expired_code", used.Code)
	}

	// Guessing from one address is limited; another address is not affected.
	var last *http.Response
	for range 11 {
		last = h.doJSON(t, tablet, "POST", "/api/v1/bar/pair", body, map[string]string{"Fly-Client-IP": "203.0.113.77"})
		last.Body.Close()
	}
	if last.StatusCode != http.StatusTooManyRequests || last.Header.Get("Retry-After") == "" {
		t.Errorf("eleventh guess = %d, want 429 with Retry-After", last.StatusCode)
	}
	h.expect(t, http.StatusNotFound, tablet, "POST", "/api/v1/bar/pair", body, map[string]string{"Fly-Client-IP": "203.0.113.78"})
}

func TestQueueAPI_BarAccessNeedsVenue(t *testing.T) {
	h := newQueueHarness(t)
	const pw = "strong-queue-api-pass-123"
	h.seedOwner(t, "novenue@faro.test", pw)
	c := h.newClient(t)
	h.expect(t, http.StatusOK, c, "POST", "/api/v1/auth/login", map[string]string{"email": "novenue@faro.test", "password": pw}, nil)
	for _, route := range []string{
		"POST /api/v1/bar-access/codes",
		"GET /api/v1/bar-access/sessions",
		"DELETE /api/v1/bar-access/sessions",
		"DELETE /api/v1/bar-access/sessions/" + uuid.NewString(),
		"GET /api/v1/venue/stream",
	} {
		method, path, _ := strings.Cut(route, " ")
		if got := decodeBody[apiErrorBody](t, h.expect(t, http.StatusNotFound, c, method, path, nil, nil)); got.Code != "venue_not_found" {
			t.Errorf("%s error code = %q, want venue_not_found", route, got.Code)
		}
	}
}

func TestQueueAPI_RevocationClosesStreams(t *testing.T) {
	h := newQueueHarness(t)
	a := h.newRestaurant(t, "revoke-a@faro.test", "Venue A", "T1", "T2")
	b := h.newRestaurant(t, "revoke-b@faro.test", "Venue B")
	const sessionsPath = "/api/v1/bar-access/sessions"

	tablet1, id1 := h.pairTablet(t, a, "one")
	tablet2, id2 := h.pairTablet(t, a, "two")
	stream1 := h.openStream(t, tablet1, "/api/v1/bar/stream")
	stream2 := h.openStream(t, tablet2, "/api/v1/bar/stream")
	stream1.next(t)
	stream2.next(t)

	list := decodeBody[struct {
		Sessions []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}](t, h.expect(t, http.StatusOK, a.owner, "GET", sessionsPath, nil, nil))
	if len(list.Sessions) != 2 || list.Sessions[0].ID != id2 || list.Sessions[1].Label != "one" {
		t.Errorf("sessions = %+v", list.Sessions)
	}

	// Another venue's owner can neither see nor revoke them.
	other := decodeBody[struct{ Sessions []any }](t, h.expect(t, http.StatusOK, b.owner, "GET", sessionsPath, nil, nil))
	if len(other.Sessions) != 0 {
		t.Errorf("venue B sees %d sessions of venue A", len(other.Sessions))
	}
	h.expect(t, http.StatusNotFound, b.owner, "DELETE", sessionsPath+"/"+id1, nil, nil)
	h.expect(t, http.StatusNoContent, b.owner, "DELETE", sessionsPath, nil, nil)
	stream1.quiet(t, "revocation attempt by venue B")

	h.expect(t, http.StatusBadRequest, a.owner, "DELETE", sessionsPath+"/not-a-uuid", nil, nil)
	h.expect(t, http.StatusForbidden, a.owner, "DELETE", sessionsPath+"/"+id1, nil, map[string]string{"Origin": "https://evil.example"})

	h.expect(t, http.StatusNoContent, a.owner, "DELETE", sessionsPath+"/"+id1, nil, nil)
	stream1.ends(t, "revoked session")
	h.expect(t, http.StatusUnauthorized, tablet1, "GET", "/api/v1/bar/queue", nil, nil)
	h.expect(t, http.StatusUnauthorized, tablet1, "GET", "/api/v1/bar/stream", nil, nil)
	h.expect(t, http.StatusNotFound, a.owner, "DELETE", sessionsPath+"/"+id1, nil, nil)
	stream2.quiet(t, "another session was revoked")

	h.expect(t, http.StatusNoContent, a.owner, "DELETE", sessionsPath, nil, nil)
	stream2.ends(t, "revoke all")
	h.expect(t, http.StatusUnauthorized, tablet2, "GET", "/api/v1/bar/queue", nil, nil)

	// A session removed without a signal gets no further queue data.
	tablet3, id3 := h.pairTablet(t, a, "")
	stream3 := h.openStream(t, tablet3, "/api/v1/bar/stream")
	stream3.next(t)
	if _, err := h.env.Admin.Exec(context.Background(), "DELETE FROM public.bar_sessions WHERE id = $1", id3); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	h.mustPress(t, a.secrets["T1"], "")
	stream3.ends(t, "session deleted in the database")

	// Owner logout closes only that login's console stream.
	console := h.openStream(t, a.owner, "/api/v1/venue/stream")
	console.next(t, "T1")
	h.expect(t, http.StatusNoContent, a.owner, "POST", "/api/v1/auth/logout", nil, nil)
	console.ends(t, "owner logout")
}

func TestQueueAPI_StreamLimitAndShutdown(t *testing.T) {
	h := newQueueHarness(t)
	r := h.newRestaurant(t, "limit@faro.test", "Limit")
	tablet, _ := h.pairTablet(t, r, "")

	streams := make([]queueStream, 20)
	for i := range streams {
		streams[i] = h.openStream(t, tablet, "/api/v1/bar/stream")
		streams[i].next(t)
	}
	refused := h.expect(t, http.StatusServiceUnavailable, tablet, "GET", "/api/v1/bar/stream", nil, nil)
	if got := refused.Header.Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After = %q, want 5", got)
	}

	start := time.Now()
	h.stop()
	for i, s := range streams {
		s.ends(t, fmt.Sprintf("stream %d at shutdown", i))
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("streams closed in %s, want under 1 s", elapsed)
	}
}
