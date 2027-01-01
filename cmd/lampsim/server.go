package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/parszykm/faro/internal/lamp"
)

const (
	maxRequestBytes  = 64 << 10 // 100 lamps of `faro lamp create` output fit
	maxResponseBytes = 4 << 10
	callTimeout      = 30 * time.Second // a suspended database takes about 5 s to wake

	targetPlaceholder = "__FARO_TARGET__"
)

//go:embed index.html
var indexHTML string

// bearerToken allows malformed secrets, so that rejections can be tested, but
// nothing that could not be sent in a header.
var bearerToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

type server struct {
	target string
	page   []byte
	client *http.Client
}

type callRequest struct {
	DeviceSecret string `json:"device_secret"`
	PressedMsAgo *int64 `json:"pressed_ms_ago"`
}

type callResponse struct {
	Status     int    `json:"status"`
	LatencyMs  int64  `json:"latency_ms"`
	RetryAfter string `json:"retry_after,omitempty"`
	Body       string `json:"body"`
}

type virtualLamp struct {
	Code   string `json:"code"`
	Secret string `json:"secret"`
}

type parseResponse struct {
	Lamps   []virtualLamp `json:"lamps"`
	Skipped int           `json:"skipped"`
}

// newServer returns the simulator's handler. It never logs requests, because
// their bodies contain device secrets.
func newServer(target string) http.Handler {
	s := &server{
		target: target,
		page:   []byte(strings.ReplaceAll(indexHTML, targetPlaceholder, html.EscapeString(target))),
		client: &http.Client{
			Timeout: callTimeout,
			// A redirect could carry the secret to another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("POST /sim/call", s.handleCall)
	mux.HandleFunc("POST /sim/parse", handleParse)
	// Other websites open in the same browser must not use this proxy.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	_, _ = w.Write(s.page)
}

// handleCall forwards one lamp press. A browser page cannot call Faro itself,
// because Faro deliberately allows no cross-origin requests.
func (s *server) handleCall(w http.ResponseWriter, r *http.Request) {
	var in callRequest
	if !decode(w, r, &in) {
		return
	}
	if !bearerToken.MatchString(in.DeviceSecret) {
		writeError(w, http.StatusBadRequest, "invalid device secret")
		return
	}
	payload := []byte("{}")
	if in.PressedMsAgo != nil {
		payload, _ = json.Marshal(map[string]int64{"pressed_ms_ago": *in.PressedMsAgo})
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.target+"/api/v1/device/call", bytes.NewReader(payload))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build request failed")
		return
	}
	req.Header.Set("Authorization", "Bearer "+in.DeviceSecret)
	req.Header.Set("Content-Type", "application/json")

	start := time.Now()
	res, err := s.client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "no answer from "+s.target)
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		writeError(w, http.StatusBadGateway, "incomplete answer from "+s.target)
		return
	}
	writeJSON(w, http.StatusOK, callResponse{
		Status:     res.StatusCode,
		LatencyMs:  time.Since(start).Milliseconds(),
		RetryAfter: res.Header.Get("Retry-After"),
		Body:       strings.TrimSpace(string(body)),
	})
}

func handleParse(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &in) {
		return
	}
	lamps, skipped := parseLamps(in.Text)
	writeJSON(w, http.StatusOK, parseResponse{Lamps: lamps, Skipped: skipped})
}

// parseLamps reads the output of `faro lamp create`. Each "code:" line starts
// a lamp and the next "secret:" line completes it. skipped counts lamps with a
// missing or malformed part.
func parseLamps(text string) (lamps []virtualLamp, skipped int) {
	lamps = []virtualLamp{}
	code, open := "", false
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(nil, maxRequestBytes)
	for sc.Scan() {
		key, value, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "code":
			if open {
				skipped++
			}
			code, open = value, true
		case "secret":
			canonical, err := lamp.NormalizePairingCode(code)
			_, secretOK := lamp.HashDeviceSecret(value)
			if !open || err != nil || !secretOK {
				skipped++
			} else {
				lamps = append(lamps, virtualLamp{Code: lamp.FormatPairingCode(canonical), Secret: value})
			}
			code, open = "", false
		}
	}
	if open {
		skipped++
	}
	return lamps, skipped
}

// parseTarget accepts only a bare http(s) origin, so that the proxy can reach
// one fixed endpoint and nothing else.
func parseTarget(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" ||
		u.User != nil ||
		u.Path != "" ||
		u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" {
		return "", errors.New("target must be a bare origin in the form scheme://host[:port]")
	}
	return u.Scheme + "://" + u.Host, nil
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
