package httpapi

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openEventStream serves s over TCP and returns the response and its reader.
func openEventStream(t *testing.T, s eventStream) (*http.Response, *bufio.Reader, <-chan error) {
	t.Helper()
	result := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result <- s.serve(&responseRecorder{ResponseWriter: w}, r, map[string]int{"n": 0})
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp, bufio.NewReader(resp.Body), result
}

func readEvent(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	var lines []string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read event: %v (got %q)", err, lines)
		}
		if line == "\n" {
			return strings.Join(lines, "")
		}
		lines = append(lines, line)
	}
}

func TestEventStream_HeadersAndPingsWithoutSnapshots(t *testing.T) {
	resp, br, _ := openEventStream(t, eventStream{
		snapshot:     func() (any, error) { panic("a ping must not read a snapshot") },
		pingInterval: 10 * time.Millisecond,
		writeTimeout: time.Second,
	})
	if resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Errorf("headers = %v", resp.Header)
	}
	if !resp.Close {
		t.Error("connection would be reused with a stale write deadline")
	}
	if got := readEvent(t, br); got != "event: queue\ndata: {\"n\":0}\n" {
		t.Errorf("first event = %q", got)
	}
	for range 3 {
		if got := readEvent(t, br); !strings.HasPrefix(got, "event: ping\ndata: {\"server_time\":\"") {
			t.Errorf("event = %q, want ping", got)
		}
	}
}

func TestEventStream_EndsCleanlyAfterIdlingPastWriteTimeout(t *testing.T) {
	for _, reason := range []string{"revoked", "stopping"} {
		t.Run(reason, func(t *testing.T) {
			end := make(chan struct{})
			s := eventStream{pingInterval: time.Hour, writeTimeout: 40 * time.Millisecond}
			if reason == "revoked" {
				s.revoked = end
			} else {
				s.stopping = end
			}
			_, br, result := openEventStream(t, s)
			readEvent(t, br)
			time.Sleep(3 * s.writeTimeout) // a leaked deadline would have expired
			close(end)
			if rest, err := io.ReadAll(br); err != nil || len(rest) != 0 {
				t.Errorf("end of stream = %q, %v, want a clean EOF", rest, err)
			}
			if err := <-result; err != nil {
				t.Errorf("serve error = %v, want nil", err)
			}
		})
	}
}

func TestEventStream_SnapshotErrorEndsStream(t *testing.T) {
	updates := make(chan struct{}, 1)
	failure := errors.New("database is down")
	_, br, result := openEventStream(t, eventStream{
		updates:      updates,
		snapshot:     func() (any, error) { return nil, failure },
		pingInterval: time.Hour,
		writeTimeout: time.Second,
	})
	readEvent(t, br)
	updates <- struct{}{}
	if rest, err := io.ReadAll(br); err != nil || len(rest) != 0 {
		t.Errorf("end of stream = %q, %v, want a clean EOF", rest, err)
	}
	if err := <-result; !errors.Is(err, failure) {
		t.Errorf("serve error = %v, want %v", err, failure)
	}
}

func TestRedactNetErr(t *testing.T) {
	opErr := &net.OpError{
		Op:     "write",
		Net:    "tcp",
		Source: &net.TCPAddr{IP: net.ParseIP("10.0.0.1"), Port: 8080},
		Addr:   &net.TCPAddr{IP: net.ParseIP("203.0.113.42"), Port: 54321},
		Err:    errors.New("i/o timeout"),
	}
	got := redactNetErr(opErr).Error()
	if strings.Contains(got, "203.0.113.42") || strings.Contains(got, "10.0.0.1") {
		t.Fatalf("redactNetErr leaked IP address: %q", got)
	}
	if !strings.Contains(got, "write") || !strings.Contains(got, "i/o timeout") {
		t.Fatalf("redactNetErr lost error detail: %q", got)
	}
}
