package httpapi_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/httpapi"
)

func TestReadyz_Integration(t *testing.T) {
	env := dbtest.New(t)

	h := httpapi.NewRouter(httpapi.Config{
		Pinger:  env.App,
		Version: "test-integration",
		Logger:  slog.New(slog.DiscardHandler),
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}
