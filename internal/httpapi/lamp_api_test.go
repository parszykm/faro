package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/lamp"
)

type apiErrorBody struct {
	Error    string `json:"error"`
	Code     string `json:"code"`
	LampName string `json:"lamp_name"`
}

type apiLampDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	PairingCode string `json:"pairing_code"`
	PairedAt    string `json:"paired_at"`
}

type apiListLampsBody struct {
	Lamps []apiLampDTO `json:"lamps"`
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestLampAPI_PairingIsolationErrorsAndLogs(t *testing.T) {
	var logBuf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	h := newAPITestHarnessWith(
		t,
		auth.LoginLimiterConfig{IPBurst: 100, PairBurst: 100, EmailBurst: 100},
		auth.AttemptLimiterConfig{Burst: 10, Refill: 30 * time.Second},
		logger,
	)

	const pw = "strong-lamp-api-pass-123"
	h.seedOwner(t, "lamp-owner-a@faro.test", pw)
	h.seedOwner(t, "lamp-owner-b@faro.test", pw)

	// 1. Unauthenticated requests return 401.
	anon := h.newClient(t)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/lamps", nil},
		{http.MethodPost, "/api/v1/lamps/pair", map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik 1"}},
	} {
		resp := h.doJSON(t, anon, tc.method, tc.path, tc.body, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Sign in Owner A (no venue yet) and Owner B.
	clientA := h.newClient(t)
	r := h.doJSON(t, clientA, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "lamp-owner-a@faro.test", "password": pw,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("owner A login = %d, want 200", r.StatusCode)
	}

	clientB := h.newClient(t)
	r = h.doJSON(t, clientB, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "lamp-owner-b@faro.test", "password": pw,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("owner B login = %d, want 200", r.StatusCode)
	}

	// 2. Cross-origin POST /api/v1/lamps/pair is rejected with 403.
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair",
		map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik 1"},
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"},
	)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin pair = %d, want 403", r.StatusCode)
	}

	// 3. Before venue creation: GET and valid POST return 404 venue_not_found.
	r = h.doJSON(t, clientA, http.MethodGet, "/api/v1/lamps", nil, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/v1/lamps without venue = %d, want 404", r.StatusCode)
	}
	if errBody := decodeBody[apiErrorBody](t, r); errBody.Code != "venue_not_found" {
		t.Errorf("GET without venue code = %q, want venue_not_found", errBody.Code)
	}

	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair",
		map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik 1"}, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /api/v1/lamps/pair without venue = %d, want 404", r.StatusCode)
	}
	if errBody := decodeBody[apiErrorBody](t, r); errBody.Code != "venue_not_found" {
		t.Errorf("POST without venue code = %q, want venue_not_found", errBody.Code)
	}

	// Create Venue A and Venue B.
	const venueAName = "Tajna Restauracja Alfa"
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/venue", map[string]string{"name": venueAName}, nil)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create venue A = %d, want 201", r.StatusCode)
	}
	venueA := decodeBody[struct {
		ID string `json:"id"`
	}](t, r)

	r = h.doJSON(t, clientB, http.MethodPost, "/api/v1/venue", map[string]string{"name": "Restauracja Beta"}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create venue B = %d, want 201", r.StatusCode)
	}

	// 4. Empty list returns 200 {"lamps": []}.
	r = h.doJSON(t, clientA, http.MethodGet, "/api/v1/lamps", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("empty GET /api/v1/lamps = %d, want 200", r.StatusCode)
	}
	rawEmpty, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !strings.Contains(string(rawEmpty), `"lamps":[]`) {
		t.Fatalf("empty list body = %q, want {\"lamps\":[]}", rawEmpty)
	}

	// 5. Validation errors return 400 with exact codes and cost no attempts.
	for _, tc := range []struct {
		name     string
		payload  map[string]string
		wantCode string
	}{
		{"invalid_code", map[string]string{"pairing_code": "BAD", "name": "Stolik 1"}, "invalid_pairing_code"},
		{"forbidden_u", map[string]string{"pairing_code": "7K3U-Q9TX", "name": "Stolik 1"}, "invalid_pairing_code"},
		{"empty_name", map[string]string{"pairing_code": "7K3M-Q9TX", "name": "   "}, "invalid_name"},
		{"control_name", map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik\t1"}, "invalid_name"},
		{"long_name", map[string]string{"pairing_code": "7K3M-Q9TX", "name": strings.Repeat("a", 41)}, "invalid_name"},
		{"long_desc", map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik 1", "description": strings.Repeat("b", 201)}, "invalid_description"},
		{"control_desc", map[string]string{"pairing_code": "7K3M-Q9TX", "name": "Stolik 1", "description": "ok\nline2"}, "invalid_description"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", tc.payload, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400", tc.name, resp.StatusCode)
			}
			got := decodeBody[apiErrorBody](t, resp)
			if got.Code != tc.wantCode {
				t.Errorf("%s code = %q, want %q", tc.name, got.Code, tc.wantCode)
			}
		})
	}

	// Register 2 lamps via operator path.
	lamps, err := lamp.Register(context.Background(), h.mig, 2)
	if err != nil {
		t.Fatalf("Register(2): %v", err)
	}
	secretHash0, _ := lamp.HashDeviceSecret(lamps[0].DeviceSecret)
	secretMarkers := []string{
		lamps[0].DeviceSecret,
		hex.EncodeToString(secretHash0),
		base64.StdEncoding.EncodeToString(secretHash0),
		base64.RawURLEncoding.EncodeToString(secretHash0),
	}

	// 6. Pair lamp 0 in Venue A -> 201 with formatted XXXX-XXXX code and no secret/hash.
	const secretTableName = "Tajny Stolik 42"
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": strings.ToLower(lamps[0].PairingCode),
		"name":         secretTableName,
		"description":  "Przy kominku",
	}, nil)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("pair lamp 0 = %d, want 201", r.StatusCode)
	}
	rawPair, _ := io.ReadAll(r.Body)
	r.Body.Close()
	for _, marker := range secretMarkers {
		if strings.Contains(string(rawPair), marker) {
			t.Fatalf("pair response leaked secret or hash: %s", rawPair)
		}
	}
	var paired0 apiLampDTO
	if err := json.Unmarshal(rawPair, &paired0); err != nil {
		t.Fatalf("unmarshal paired lamp: %v", err)
	}
	wantFormatted0 := lamp.FormatPairingCode(lamps[0].PairingCode)
	if paired0.ID != lamps[0].ID.String() || paired0.PairingCode != wantFormatted0 ||
		paired0.Name != secretTableName || paired0.Description != "Przy kominku" || paired0.PairedAt == "" {
		t.Fatalf("unexpected paired0: %+v", paired0)
	}

	// 7. Unknown code -> 404 unknown_pairing_code.
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": "0000-0000",
		"name":         "Stolik 9",
	}, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown code = %d, want 404", r.StatusCode)
	}
	if errBody := decodeBody[apiErrorBody](t, r); errBody.Code != "unknown_pairing_code" {
		t.Errorf("unknown code body = %+v, want code=unknown_pairing_code", errBody)
	}

	// 8. Own lamp paired again -> 409 lamp_already_paired with lamp_name.
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": wantFormatted0,
		"name":         "Inny Stolik",
	}, nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("already paired = %d, want 409", r.StatusCode)
	}
	errBody := decodeBody[apiErrorBody](t, r)
	if errBody.Code != "lamp_already_paired" || errBody.LampName != secretTableName {
		t.Errorf("already paired body = %+v, want code=lamp_already_paired lamp_name=%q", errBody, secretTableName)
	}

	// 9. Duplicate table name (case-insensitive) -> 409 lamp_name_taken.
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": lamps[1].PairingCode,
		"name":         strings.ToLower(secretTableName),
	}, nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("name taken = %d, want 409", r.StatusCode)
	}
	if errBody := decodeBody[apiErrorBody](t, r); errBody.Code != "lamp_name_taken" {
		t.Errorf("name taken body = %+v, want code=lamp_name_taken", errBody)
	}

	// 10. Owner B trying Owner A's lamp -> 409 lamp_paired_elsewhere with zero details from Venue A.
	r = h.doJSON(t, clientB, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": wantFormatted0,
		"name":         "Stolik B",
	}, nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("owner B pair A's lamp = %d, want 409", r.StatusCode)
	}
	rawElsewhere, _ := io.ReadAll(r.Body)
	r.Body.Close()
	for _, forbidden := range []string{venueAName, venueA.ID, secretTableName, lamps[0].ID.String()} {
		if strings.Contains(string(rawElsewhere), forbidden) {
			t.Fatalf("lamp_paired_elsewhere leaked %q in body: %s", forbidden, rawElsewhere)
		}
	}
	var elsewhereErr apiErrorBody
	if err := json.Unmarshal(rawElsewhere, &elsewhereErr); err != nil {
		t.Fatalf("unmarshal elsewhere error: %v", err)
	}
	if elsewhereErr.Code != "lamp_paired_elsewhere" || elsewhereErr.LampName != "" {
		t.Errorf("elsewhere body = %+v, want code=lamp_paired_elsewhere empty lamp_name", elsewhereErr)
	}

	// 11. Owner B list sees 0 lamps; Owner A list sees lamp 0 with no secret/hash.
	r = h.doJSON(t, clientB, http.MethodGet, "/api/v1/lamps", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("owner B GET /api/v1/lamps = %d, want 200", r.StatusCode)
	}
	if listB := decodeBody[apiListLampsBody](t, r); len(listB.Lamps) != 0 {
		t.Errorf("owner B saw lamps %+v, want empty", listB.Lamps)
	}

	r = h.doJSON(t, clientA, http.MethodGet, "/api/v1/lamps", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("owner A GET /api/v1/lamps = %d, want 200", r.StatusCode)
	}
	rawListA, _ := io.ReadAll(r.Body)
	r.Body.Close()
	for _, marker := range secretMarkers {
		if strings.Contains(string(rawListA), marker) {
			t.Fatalf("list response leaked secret or hash: %s", rawListA)
		}
	}
	var listA apiListLampsBody
	if err := json.Unmarshal(rawListA, &listA); err != nil {
		t.Fatalf("unmarshal listA: %v", err)
	}
	if len(listA.Lamps) != 1 || listA.Lamps[0].ID != lamps[0].ID.String() {
		t.Errorf("listA = %+v, want only lamp 0", listA.Lamps)
	}

	// 12. Request logs contain neither pairing codes nor table names.
	logs := logBuf.String()
	for _, sensitive := range []string{lamps[0].PairingCode, wantFormatted0, secretTableName, lamps[0].DeviceSecret} {
		if strings.Contains(logs, sensitive) {
			t.Fatalf("request logs leaked sensitive value %q:\n%s", sensitive, logs)
		}
	}
}

func TestLampAPI_RateLimitParallelRefillAndSuccessRefunds(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	h := newAPITestHarnessWith(
		t,
		auth.LoginLimiterConfig{IPBurst: 100, PairBurst: 100, EmailBurst: 100},
		auth.AttemptLimiterConfig{Burst: 10, Refill: 30 * time.Second, Now: clock},
		slog.New(slog.DiscardHandler),
	)

	const pw = "rate-limit-test-pass-123"
	h.seedOwner(t, "rl-a@faro.test", pw)
	h.seedOwner(t, "rl-b@faro.test", pw)

	loginAndCreateVenue := func(email, venueName string) *http.Client {
		t.Helper()
		c := h.newClient(t)
		r := h.doJSON(t, c, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": pw}, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("login %s = %d, want 200", email, r.StatusCode)
		}
		r = h.doJSON(t, c, http.MethodPost, "/api/v1/venue", map[string]string{"name": venueName}, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create venue %s = %d, want 201", venueName, r.StatusCode)
		}
		return c
	}

	clientA := loginAndCreateVenue("rl-a@faro.test", "Venue RL A")
	clientB := loginAndCreateVenue("rl-b@faro.test", "Venue RL B")

	// Register 17 lamps: 15 for sequential success test on B, 2 for A (post-limit check + refill check).
	registered, err := lamp.Register(context.Background(), h.mig, 17)
	if err != nil {
		t.Fatalf("Register(17): %v", err)
	}

	// 1. Pairing 15 lamps in a row is never rate-limited (successful pairs refund tokens).
	for i := range 15 {
		r := h.doJSON(t, clientB, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
			"pairing_code": registered[i].PairingCode,
			"name":         fmt.Sprintf("Stolik %d", i+1),
		}, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("owner B lamp %d status = %d, want 201", i+1, r.StatusCode)
		}
	}

	// 2. Parallel guessing by Owner A: 15 concurrent unknown guesses against burst=10 ->
	// strictly 10 get 404 and 5 get 429 with Retry-After.
	const workers = 15
	start := make(chan struct{})
	var (
		wg          sync.WaitGroup
		resMu       sync.Mutex
		notFoundCnt int
		limitedCnt  int
		other       []int
	)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			code := fmt.Sprintf("0000-00%02d", idx)
			resp := h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
				"pairing_code": code,
				"name":         "Guess",
			}, nil)
			status := resp.StatusCode
			retryHeader := resp.Header.Get("Retry-After")
			errBody := decodeBody[apiErrorBody](t, resp)

			resMu.Lock()
			defer resMu.Unlock()
			switch status {
			case http.StatusNotFound:
				notFoundCnt++
			case http.StatusTooManyRequests:
				limitedCnt++
				if errBody.Code != "too_many_attempts" {
					t.Errorf("429 code = %q, want too_many_attempts", errBody.Code)
				}
				if secs, err := strconv.Atoi(retryHeader); err != nil || secs < 1 {
					t.Errorf("429 Retry-After = %q, want positive integer seconds", retryHeader)
				}
			default:
				other = append(other, status)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if notFoundCnt != 10 || limitedCnt != workers-10 || len(other) > 0 {
		t.Fatalf("parallel guesses: 404=%d 429=%d other=%v, want 10/%d/[]", notFoundCnt, limitedCnt, other, workers-10)
	}

	// 3. While limited, even a valid unpaired code is rejected with 429.
	r := h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": registered[15].PairingCode,
		"name":         "Valid Blocked",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("valid code while limited = %d, want 429", r.StatusCode)
	}

	// 4. Owner B is completely unaffected by Owner A's limit.
	r = h.doJSON(t, clientB, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": registered[16].PairingCode,
		"name":         "Stolik 16",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("owner B while A limited = %d, want 201", r.StatusCode)
	}

	// 5. After 30s refill, Owner A can pair the valid code.
	advance(30 * time.Second)
	r = h.doJSON(t, clientA, http.MethodPost, "/api/v1/lamps/pair", map[string]string{
		"pairing_code": registered[15].PairingCode,
		"name":         "Recovered Table",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("owner A after 30s refill = %d, want 201", r.StatusCode)
	}
}
