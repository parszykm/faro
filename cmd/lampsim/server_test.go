package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parszykm/faro/internal/lamp"
)

func newSecret(t *testing.T) string {
	t.Helper()
	secret, _, err := lamp.GenerateDeviceSecret()
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func post(t *testing.T, h http.Handler, path, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestParseTarget(t *testing.T) {
	for _, ok := range []string{"http://127.0.0.1:8080", "https://faro.example", " https://faro.example "} {
		if got, err := parseTarget(ok); err != nil || got != strings.TrimSpace(ok) {
			t.Errorf("parseTarget(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{
		"", "faro.example", "ftp://faro.example", "file:///etc/passwd", "http://", "http://:8080",
		"https://faro.example/", "https://faro.example/path", "https://faro.example?x=1",
		"https://faro.example?", "https://faro.example#x", "https://user:pw@faro.example",
	} {
		if got, err := parseTarget(bad); err == nil {
			t.Errorf("parseTarget(%q) = %q, want an error", bad, got)
		}
	}
}

func TestCall_ForwardsDeviceContract(t *testing.T) {
	secret := newSecret(t)
	for _, tc := range []struct{ name, extra, wantBody string }{
		{"no press time", "", `{}`},
		{"press time", `,"pressed_ms_ago":2500`, `{"pressed_ms_ago":2500}`},
		{"zero press time", `,"pressed_ms_ago":0`, `{"pressed_ms_ago":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got *http.Request
			var gotBody string
			faro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got, gotBody = r, string(b)
				w.WriteHeader(http.StatusAccepted)
			}))
			defer faro.Close()

			rec := post(t, newServer(faro.URL), "/sim/call", fmt.Sprintf(`{"device_secret":%q%s}`, secret, tc.extra), "Cookie", "private=1")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			if got.Method != http.MethodPost || got.URL.Path != "/api/v1/device/call" {
				t.Errorf("forwarded %s %s", got.Method, got.URL.Path)
			}
			if h := got.Header.Get("Authorization"); h != "Bearer "+secret {
				t.Error("Authorization header was not forwarded as a Bearer secret")
			}
			if h := got.Header.Get("Content-Type"); h != "application/json" {
				t.Errorf("Content-Type = %q", h)
			}
			if got.Header.Get("Cookie") != "" {
				t.Error("browser cookies were forwarded")
			}
			if gotBody != tc.wantBody {
				t.Errorf("body = %s, want %s", gotBody, tc.wantBody)
			}
		})
	}
}

func TestCall_PassesResponseThrough(t *testing.T) {
	secret := newSecret(t)
	for _, tc := range []struct {
		status     int
		retryAfter string
	}{{202, ""}, {401, ""}, {403, ""}, {429, "7"}, {307, ""}, {503, ""}} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			hits := 0
			faro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits++
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				if tc.status == 307 {
					w.Header().Set("Location", "/elsewhere")
				}
				w.WriteHeader(tc.status)
				fmt.Fprintln(w, `{"x":1}`)
			}))
			defer faro.Close()

			rec := post(t, newServer(faro.URL), "/sim/call", fmt.Sprintf(`{"device_secret":%q}`, secret))
			var out callResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if rec.Code != 200 || out.Status != tc.status || out.RetryAfter != tc.retryAfter || out.Body != `{"x":1}` || out.LatencyMs < 0 {
				t.Errorf("code %d, response %+v", rec.Code, out)
			}
			if hits != 1 {
				t.Errorf("requests to Faro = %d, want 1", hits)
			}
		})
	}
}

func TestCall_Rejections(t *testing.T) {
	hits := 0
	faro := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	h := newServer(faro.URL)
	valid := fmt.Sprintf(`{"device_secret":%q}`, newSecret(t))

	for _, tc := range []struct {
		name, body string
		header     []string
		want       int
	}{
		{"empty secret", `{"device_secret":""}`, nil, 400},
		{"header injection", `{"device_secret":"a\r\nX-Evil: 1"}`, nil, 400},
		{"malformed JSON", `{`, nil, 400},
		{"fractional press time", `{"device_secret":"a","pressed_ms_ago":1.5}`, nil, 400},
		{"wrong content type", valid, []string{"Content-Type", "text/plain"}, 415},
		{"other website", valid, []string{"Sec-Fetch-Site", "cross-site"}, 403},
	} {
		if rec := post(t, h, "/sim/call", tc.body, tc.header...); rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	if hits != 0 {
		t.Errorf("rejected requests reached Faro %d times", hits)
	}

	faro.Close()
	if rec := post(t, h, "/sim/call", valid); rec.Code != http.StatusBadGateway {
		t.Errorf("Faro down: status = %d, want 502", rec.Code)
	}
}

func TestParseLamps(t *testing.T) {
	s1, s2 := newSecret(t), newSecret(t)
	// Same layout as cmd/server/lamp_cli.go, with and without links.
	text := "registered 2 lamp(s) — store each device secret now; it will not be shown again\n" +
		"\nlamp 1\nid: 0199\ncode: 7K3M-9QXZ\nlink: http://127.0.0.1:8080/pair#7K3M-9QXZ\nsecret: " + s1 + "\n" +
		"\r\nlamp 2\r\nid: 0200\r\n  code: abcd-2345\r\nsecret: " + s2 + "\r\n"
	lamps, skipped := parseLamps(text)
	want := []virtualLamp{{"7K3M-9QXZ", s1}, {"ABCD-2345", s2}}
	if skipped != 0 || len(lamps) != 2 || lamps[0] != want[0] || lamps[1] != want[1] {
		t.Errorf("got %d lamps, skipped %d", len(lamps), skipped)
	}

	for name, tc := range map[string]struct {
		text        string
		lamps, skip int
	}{
		"empty":                {"", 0, 0},
		"other text":           {"hello\nnote: x", 0, 0},
		"secret without code":  {"secret: " + s1, 0, 1},
		"code without secret":  {"code: 7K3M-9QXZ", 0, 1},
		"malformed code":       {"code: 7K3M\nsecret: " + s1, 0, 1},
		"malformed secret":     {"code: 7K3M-9QXZ\nsecret: short", 0, 1},
		"broken then complete": {"code: 7K3M-9QXZ\ncode: ABCD-2345\nsecret: " + s2, 1, 1},
	} {
		if lamps, skipped := parseLamps(tc.text); len(lamps) != tc.lamps || skipped != tc.skip {
			t.Errorf("%s: %d lamps, %d skipped", name, len(lamps), skipped)
		}
	}
}

func TestParseEndpoint_FullBatch(t *testing.T) {
	var b strings.Builder
	for i := range lamp.MaxRegisterCount {
		fmt.Fprintf(&b, "\nlamp %d\nid: 01999999-9999-7999-8999-999999999999\ncode: 7K3M-9QXZ\nlink: https://parszykm-faro.fly.dev/pair#7K3M-9QXZ\nsecret: %s\n", i+1, newSecret(t))
	}
	body, _ := json.Marshal(map[string]string{"text": b.String()})
	rec := post(t, newServer("http://127.0.0.1:1"), "/sim/parse", string(body))
	var out parseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(out.Lamps) != lamp.MaxRegisterCount || out.Skipped != 0 {
		t.Errorf("status %d, %d lamps, %d skipped", rec.Code, len(out.Lamps), out.Skipped)
	}
}

func TestIndex_ShowsTarget(t *testing.T) {
	rec := httptest.NewRecorder()
	newServer("https://faro.example").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `content="https://faro.example"`) {
		t.Errorf("status %d, target missing from page", rec.Code)
	}
	if strings.Contains(rec.Body.String(), targetPlaceholder) {
		t.Error("placeholder was not replaced")
	}
}
