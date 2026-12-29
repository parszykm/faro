package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/httpapi"
	"github.com/parszykm/faro/internal/venue"
)

type apiTestHarness struct {
	env     *dbtest.Env
	srv     *httptest.Server
	mig     *pgx.Conn
	authSvc *auth.Service
}

func newAPITestHarness(t *testing.T, limiterCfg auth.LoginLimiterConfig) *apiTestHarness {
	t.Helper()
	env := dbtest.New(t)
	ctx := context.Background()

	mig, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	t.Cleanup(func() { mig.Close(context.Background()) })

	authSvc := auth.NewService(env.App)
	venueSvc := venue.NewService(env.App)
	limiter := auth.NewLoginLimiter(limiterCfg)
	ownerAPI := httpapi.NewOwnerAPI(httpapi.OwnerAPIConfig{
		Auth:         authSvc,
		Venues:       venueSvc,
		Limiter:      limiter,
		Logger:       slog.New(slog.DiscardHandler),
		CookieSecure: false, // httptest server runs plain HTTP
	})
	handler := httpapi.NewRouter(httpapi.Config{
		Pinger:      env.App,
		Version:     "test-sha",
		Logger:      slog.New(slog.DiscardHandler),
		ExtraRoutes: ownerAPI.Register,
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &apiTestHarness{
		env:     env,
		srv:     srv,
		mig:     mig,
		authSvc: authSvc,
	}
}

func (h *apiTestHarness) seedOwner(t *testing.T, email, password string) {
	t.Helper()
	if _, err := auth.CreateOwner(context.Background(), h.mig, email, password); err != nil {
		t.Fatalf("CreateOwner(%s): %v", email, err)
	}
}

func (h *apiTestHarness) newClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	return &http.Client{Jar: jar}
}

func (h *apiTestHarness) doJSON(t *testing.T, client *http.Client, method, path string, body any, headers map[string]string) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, h.srv.URL+path, r)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", h.srv.URL)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func decodeBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	defer resp.Body.Close()
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode JSON body: %v", err)
	}
	return out
}

func TestOwnerAPI_CrossTenantIsolationAndLifecycle(t *testing.T) {
	h := newAPITestHarness(t, auth.LoginLimiterConfig{IPBurst: 100, EmailBurst: 100})
	const pw = "strong-restaurant-pass-123"
	h.seedOwner(t, "owner-a@faro.test", pw)
	h.seedOwner(t, "owner-b@faro.test", pw)
	h.seedOwner(t, "owner-c@faro.test", pw)

	// 1. Unauthenticated requests return 401.
	anon := h.newClient(t)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/auth/me", nil},
		{http.MethodGet, "/api/v1/venue", nil},
		{http.MethodPost, "/api/v1/venue", map[string]string{"name": "Sneaky"}},
	} {
		resp := h.doJSON(t, anon, tc.method, tc.path, tc.body, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	// 2. Owner A logs in, has no venue yet (404), creates trimmed Venue A (201).
	clientA := h.newClient(t)
	resp := h.doJSON(t, clientA, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "Owner-A@Faro.Test",
		"password": pw,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Owner A login status = %d, want 200", resp.StatusCode)
	}
	loginA := decodeBody[struct {
		Owner struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"owner"`
		Venue *struct {
			ID string `json:"id"`
		} `json:"venue"`
	}](t, resp)
	if loginA.Owner.Email != "owner-a@faro.test" || loginA.Venue != nil {
		t.Fatalf("unexpected loginA: %+v", loginA)
	}

	resp = h.doJSON(t, clientA, http.MethodGet, "/api/v1/venue", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("Owner A GET /api/v1/venue before create = %d, want 404", resp.StatusCode)
	}

	resp = h.doJSON(t, clientA, http.MethodPost, "/api/v1/venue", map[string]string{"name": "  Bistro Faro  "}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("Owner A POST /api/v1/venue = %d, want 201", resp.StatusCode)
	}
	venueA := decodeBody[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, resp)
	if venueA.ID == "" || venueA.Name != "Bistro Faro" {
		t.Fatalf("unexpected venueA: %+v", venueA)
	}

	// Second venue attempt by Owner A returns 409 Conflict.
	resp = h.doJSON(t, clientA, http.MethodPost, "/api/v1/venue", map[string]string{"name": "Second"}, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("Owner A second POST /api/v1/venue = %d, want 409", resp.StatusCode)
	}

	// 3. Owner B logs in and creates Venue B with the EXACT SAME name.
	clientB := h.newClient(t)
	resp = h.doJSON(t, clientB, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "owner-b@faro.test",
		"password": pw,
	}, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Owner B login status = %d, want 200", resp.StatusCode)
	}

	resp = h.doJSON(t, clientB, http.MethodPost, "/api/v1/venue", map[string]string{"name": "Bistro Faro"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("Owner B POST /api/v1/venue same name = %d, want 201", resp.StatusCode)
	}
	venueB := decodeBody[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, resp)
	if venueB.ID == "" || venueB.ID == venueA.ID {
		t.Fatalf("venueB ID = %q, must be distinct from venueA %q", venueB.ID, venueA.ID)
	}

	// 4. Owner A attempting to smuggle Venue B's id still sees ONLY Venue A.
	resp = h.doJSON(t, clientA, http.MethodGet, "/api/v1/venue?venue_id="+venueB.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Owner A GET /api/v1/venue = %d, want 200", resp.StatusCode)
	}
	gotA := decodeBody[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, resp)
	if gotA.ID != venueA.ID {
		t.Fatalf("Owner A saw venue %q, want %q", gotA.ID, venueA.ID)
	}

	resp = h.doJSON(t, clientA, http.MethodGet, "/api/v1/auth/me?venue_id="+venueB.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Owner A GET /api/v1/auth/me = %d, want 200", resp.StatusCode)
	}
	meA := decodeBody[struct {
		Venue *struct {
			ID string `json:"id"`
		} `json:"venue"`
	}](t, resp)
	if meA.Venue == nil || meA.Venue.ID != venueA.ID {
		t.Fatalf("Owner A /auth/me venue = %+v, want %q", meA.Venue, venueA.ID)
	}

	// 5. Concurrent POST /api/v1/venue for Owner C: exactly 1 x 201 and 4 x 409.
	clientC := h.newClient(t)
	resp = h.doJSON(t, clientC, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    "owner-c@faro.test",
		"password": pw,
	}, nil)
	resp.Body.Close()

	const workers = 5
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		created   int
		conflicts int
		other     []int
	)
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r := h.doJSON(t, clientC, http.MethodPost, "/api/v1/venue", map[string]string{"name": "Race Cafe"}, nil)
			r.Body.Close()
			mu.Lock()
			defer mu.Unlock()
			switch r.StatusCode {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
				conflicts++
			default:
				other = append(other, r.StatusCode)
			}
		}()
	}
	close(start)
	wg.Wait()
	if created != 1 || conflicts != workers-1 || len(other) > 0 {
		t.Fatalf("concurrent POST /api/v1/venue: 201=%d 409=%d other=%v, want 1/%d/[]",
			created, conflicts, other, workers-1)
	}
}

func TestOwnerAPI_SecuritySlidingCookieLogoutAndReset(t *testing.T) {
	h := newAPITestHarness(t, auth.LoginLimiterConfig{
		IPBurst:     10,
		IPRefill:    time.Minute,
		EmailBurst:  2,
		EmailRefill: time.Minute,
	})
	const pw = "security-test-password-123"
	h.seedOwner(t, "sec@faro.test", pw)

	// 1. Wrong password and unknown email produce identical 401 JSON bodies.
	anon := h.newClient(t)
	rWrong := h.doJSON(t, anon, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "sec@faro.test", "password": "wrong-password-1234",
	}, nil)
	bWrong, _ := io.ReadAll(rWrong.Body)
	rWrong.Body.Close()

	rUnknown := h.doJSON(t, anon, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "nobody@faro.test", "password": "wrong-password-1234",
	}, nil)
	bUnknown, _ := io.ReadAll(rUnknown.Body)
	rUnknown.Body.Close()

	if rWrong.StatusCode != http.StatusUnauthorized || rUnknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("statuses = (%d, %d), want (401, 401)", rWrong.StatusCode, rUnknown.StatusCode)
	}
	if string(bWrong) != string(bUnknown) {
		t.Fatalf("401 bodies differ:\n wrong:   %q\n unknown: %q", bWrong, bUnknown)
	}

	// 2. Exceeding login rate limit for sec@faro.test (burst=2, 1 already spent) returns 429 + Retry-After.
	r2 := h.doJSON(t, anon, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "sec@faro.test", "password": "wrong-password-1234",
	}, nil)
	r2.Body.Close()
	rLimited := h.doJSON(t, anon, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "sec@faro.test", "password": pw,
	}, nil)
	rLimited.Body.Close()
	if rLimited.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate-limited login status = %d, want 429", rLimited.StatusCode)
	}
	if rLimited.Header.Get("Retry-After") == "" {
		t.Error("429 response missing Retry-After header")
	}

	// Use a second owner with fresh email bucket for session/CSRF tests.
	h.seedOwner(t, "flow@faro.test", pw)
	dev1 := h.newClient(t)
	dev2 := h.newClient(t)

	// 3. Login on device 1 & device 2.
	rLogin1 := h.doJSON(t, dev1, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "flow@faro.test", "password": pw,
	}, nil)
	rLogin1.Body.Close()
	if rLogin1.StatusCode != http.StatusOK {
		t.Fatalf("dev1 login status = %d, want 200", rLogin1.StatusCode)
	}
	rLogin2 := h.doJSON(t, dev2, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "flow@faro.test", "password": pw,
	}, nil)
	rLogin2.Body.Close()
	if rLogin2.StatusCode != http.StatusOK {
		t.Fatalf("dev2 login status = %d, want 200", rLogin2.StatusCode)
	}

	// 4. CSRF & Content-Type checks.
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"cross_site_fetch", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"spoofed_x_forwarded_host", map[string]string{"Origin": "https://evil.example", "X-Forwarded-Host": "evil.example"}, http.StatusForbidden},
		{"missing_origin", map[string]string{"Origin": ""}, http.StatusForbidden},
		{"text_plain_content_type", map[string]string{"Content-Type": "text/plain"}, http.StatusUnsupportedMediaType},
		{"form_content_type", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := h.doJSON(t, dev1, http.MethodPost, "/api/v1/venue", map[string]string{"name": "Test"}, tc.headers)
			r.Body.Close()
			if r.StatusCode != tc.want {
				t.Fatalf("%s status = %d, want %d", tc.name, r.StatusCode, tc.want)
			}
		})
	}

	// 5. Sliding cookie: unthrottled request returns no Set-Cookie; after
	// backdating last_seen_at > 1h, GET /api/v1/auth/me re-issues Set-Cookie.
	rMeFresh := h.doJSON(t, dev1, http.MethodGet, "/api/v1/auth/me", nil, nil)
	rMeFresh.Body.Close()
	if len(rMeFresh.Cookies()) != 0 {
		t.Fatalf("fresh /auth/me unexpectedly set cookies: %v", rMeFresh.Cookies())
	}

	earlier := time.Now().UTC().Add(5 * 24 * time.Hour)
	if _, err := h.env.Admin.Exec(context.Background(), `
		UPDATE public.owner_sessions
		   SET last_seen_at = now() - interval '2 hours',
		       expires_at   = $1`, earlier); err != nil {
		t.Fatalf("backdate sessions: %v", err)
	}
	rMeRefreshed := h.doJSON(t, dev1, http.MethodGet, "/api/v1/auth/me", nil, nil)
	rMeRefreshed.Body.Close()
	if rMeRefreshed.StatusCode != http.StatusOK {
		t.Fatalf("refreshed /auth/me status = %d, want 200", rMeRefreshed.StatusCode)
	}
	cookies := rMeRefreshed.Cookies()
	if len(cookies) != 1 || cookies[0].Name != "faro_owner_session" {
		t.Fatalf("refreshed /auth/me cookies = %v, want 1 faro_owner_session cookie", cookies)
	}
	if !cookies[0].Expires.After(earlier.Add(24 * time.Hour)) {
		t.Errorf("re-issued cookie Expires = %v, want > %v", cookies[0].Expires, earlier.Add(24*time.Hour))
	}

	// 6. Re-login on dev1 revokes its previous session token.
	u, _ := url.Parse(h.srv.URL)
	oldCookies := dev1.Jar.Cookies(u)
	if len(oldCookies) != 1 {
		t.Fatalf("expected 1 cookie on dev1 before re-login, got %d", len(oldCookies))
	}
	oldToken := oldCookies[0].Value

	h.seedOwner(t, "relogin@faro.test", pw)
	rRelogin := h.doJSON(t, dev1, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "relogin@faro.test", "password": pw,
	}, nil)
	rRelogin.Body.Close()
	if rRelogin.StatusCode != http.StatusOK {
		t.Fatalf("re-login status = %d, want 200", rRelogin.StatusCode)
	}

	// Old token must now return 401.
	reqOld, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/api/v1/auth/me", nil)
	reqOld.AddCookie(&http.Cookie{Name: "faro_owner_session", Value: oldToken})
	rOld, err := http.DefaultClient.Do(reqOld)
	if err != nil {
		t.Fatalf("old token check: %v", err)
	}
	rOld.Body.Close()
	if rOld.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old token after re-login status = %d, want 401", rOld.StatusCode)
	}

	// 7. Logout on dev1 revokes dev1 only; dev2 stays authenticated.
	rLogout := h.doJSON(t, dev1, http.MethodPost, "/api/v1/auth/logout", nil, nil)
	rLogout.Body.Close()
	if rLogout.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", rLogout.StatusCode)
	}
	rAfterLogout := h.doJSON(t, dev1, http.MethodGet, "/api/v1/auth/me", nil, nil)
	rAfterLogout.Body.Close()
	if rAfterLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dev1 after logout status = %d, want 401", rAfterLogout.StatusCode)
	}
	rDev2Still := h.doJSON(t, dev2, http.MethodGet, "/api/v1/auth/me", nil, nil)
	rDev2Still.Body.Close()
	if rDev2Still.StatusCode != http.StatusOK {
		t.Fatalf("dev2 after dev1 logout status = %d, want 200", rDev2Still.StatusCode)
	}

	// 8. Operator password reset immediately invalidates dev2's session.
	if err := auth.ResetOwnerPassword(context.Background(), h.mig, "flow@faro.test", "brand-new-password-789"); err != nil {
		t.Fatalf("ResetOwnerPassword: %v", err)
	}
	rAfterReset := h.doJSON(t, dev2, http.MethodGet, "/api/v1/auth/me", nil, nil)
	rAfterReset.Body.Close()
	if rAfterReset.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dev2 after password reset status = %d, want 401", rAfterReset.StatusCode)
	}

	// Verify Cache-Control: no-store on auth response.
	if got := rAfterReset.Header.Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Errorf("auth response Cache-Control = %q, want no-store", got)
	}
}
