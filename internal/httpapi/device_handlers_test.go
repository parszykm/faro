package httpapi

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/parszykm/faro/internal/device"
	"github.com/parszykm/faro/internal/lamp"
)

func TestDecodeDeviceCall(t *testing.T) {
	const jsonType = "application/json"
	cases := []struct {
		name, contentType, body string
		want                    time.Duration
		wantStatus              int // 0 means accepted
	}{
		{"empty", "", "", 0, 0},
		{"whitespace", "", " \r\n", 0, 0},
		{"empty_object", jsonType, "{}", 0, 0},
		{"charset", "application/json; charset=utf-8", `{"pressed_ms_ago":1500}`, 1500 * time.Millisecond, 0},
		{"null", jsonType, `{"pressed_ms_ago":null}`, 0, 0},
		{"unknown_fields", jsonType, `{"battery_mv":3700,"rssi":-61,"nested":{"a":[1]},"pressed_ms_ago":20}`, 20 * time.Millisecond, 0},
		{"negative", jsonType, `{"pressed_ms_ago":-1}`, 0, 0},
		{"maximum", jsonType, `{"pressed_ms_ago":30000}`, 30 * time.Second, 0},
		{"above_maximum", jsonType, `{"pressed_ms_ago":30001}`, 30 * time.Second, 0},
		{"beyond_int64", jsonType, `{"pressed_ms_ago":99999999999999999999}`, 30 * time.Second, 0},
		{"below_int64", jsonType, `{"pressed_ms_ago":-99999999999999999999}`, 0, 0},
		{"fraction", jsonType, `{"pressed_ms_ago":1.5}`, 0, http.StatusBadRequest},
		{"string", jsonType, `{"pressed_ms_ago":"10"}`, 0, http.StatusBadRequest},
		{"boolean", jsonType, `{"pressed_ms_ago":true}`, 0, http.StatusBadRequest},
		{"malformed", jsonType, `{"pressed_ms_ago":`, 0, http.StatusBadRequest},
		{"trailing_data", jsonType, `{} {}`, 0, http.StatusBadRequest},
		{"not_an_object", jsonType, `[]`, 0, http.StatusBadRequest},
		{"wrong_content_type", "text/plain", `{}`, 0, http.StatusBadRequest},
		{"missing_content_type", "", `{}`, 0, http.StatusBadRequest},
		{"too_large", jsonType, `{"x":"` + strings.Repeat("a", maxDeviceBodyBytes) + `"}`, 0, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/device/call", strings.NewReader(tc.body))
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
			w := httptest.NewRecorder()
			got, ok := decodeDeviceCall(w, r)
			if ok != (tc.wantStatus == 0) || got != tc.want {
				t.Errorf("decodeDeviceCall = (%s, %v), want %s", got, ok, tc.want)
			}
			if tc.wantStatus != 0 && w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tc.wantStatus)
			}
		})
	}
}

func TestDeviceSecretHash_RejectsMalformedHeaders(t *testing.T) {
	valid := strings.Repeat("A", 43)
	for header, want := range map[string]bool{
		"Bearer " + valid:                     true,
		"bearer " + valid:                     true,
		"":                                    false,
		"Bearer":                              false,
		"Bearer ":                             false,
		"Basic " + valid:                      false,
		"Bearer  " + valid:                    false,
		"Bearer " + valid + "=":               false,
		"Bearer " + valid[:42]:                false,
		"Bearer " + strings.Repeat("A", 8192): false,
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Authorization", header)
		if _, ok := deviceSecretHash(r); ok != want {
			t.Errorf("header of %d bytes %.20q accepted = %v, want %v", len(header), header, ok, want)
		}
	}
}

func TestHandleDeviceCall_ExhaustedIPDoesNotEvictPerLampLRU(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	lim := device.NewLimiter(device.LimiterConfig{
		PerLampBurst:  1,
		PerLampRefill: time.Minute,
		IPFailBurst:   1,
		IPFailRefill:  time.Minute,
		MaxEntries:    4,
		Now:           func() time.Time { return now },
	})
	api := &OwnerAPI{deviceLimiter: lim}

	realRaw := make([]byte, 32)
	realRaw[0] = 0x42
	realToken := base64.RawURLEncoding.EncodeToString(realRaw)
	realHash, ok := lamp.HashDeviceSecret(realToken)
	if !ok {
		t.Fatal("HashDeviceSecret failed")
	}
	var realKey [32]byte
	copy(realKey[:], realHash)
	lim.MarkValidated(realKey)
	if allowed, _ := lim.AllowDevice(realKey); !allowed {
		t.Fatal("initial real lamp AllowDevice denied")
	}

	// Exhaust the attacker's IP failure bucket once.
	if allowed, _ := lim.ReserveIPFailure("203.0.113.7"); !allowed {
		t.Fatal("initial IP reserve denied")
	}

	// Flood random 43-char tokens from the exhausted IP; none may touch perLamp LRU.
	for i := range 20 {
		raw := make([]byte, 32)
		raw[0] = byte(i + 1)
		raw[1] = 0x99
		tok := base64.RawURLEncoding.EncodeToString(raw)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/device/call", strings.NewReader("{bad"))
		r.RemoteAddr = "203.0.113.7:12345"
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.handleDeviceCall(w, r)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("flood[%d] status = %d, want 429", i, w.Code)
		}
	}

	// The real lamp's exhausted perLamp bucket must still be in the LRU (not evicted).
	if allowed, _ := lim.AllowDevice(realKey); allowed {
		t.Fatal("real lamp perLamp bucket was evicted by exhausted-IP flood")
	}
}
