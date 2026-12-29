package httpapi

import (
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/venue"
)

// OwnerAPIConfig carries explicit dependencies for the owner auth, venue, and
// SPA HTTP handlers.
type OwnerAPIConfig struct {
	Auth            *auth.Service
	Venues          *venue.Service
	Limiter         *auth.LoginLimiter
	Logger          *slog.Logger
	CookieSecure    bool
	TrustFlyHeaders bool
	PublicOrigin    string
	SPA             fs.FS
}

// OwnerAPI registers the S-01 owner authentication, venue onboarding, JSON
// /api/ 404 catch-all, and embedded SPA routes onto F-02's ServeMux.
type OwnerAPI struct {
	auth            *auth.Service
	venues          *venue.Service
	limiter         *auth.LoginLimiter
	logger          *slog.Logger
	cookieSecure    bool
	trustFlyHeaders bool
	publicOrigin    string
	spa             fs.FS
}

// NewOwnerAPI builds an OwnerAPI. Nil Auth, Venues, or Limiter panics at
// start-up (programming error); a nil SPA is allowed and yields 503 for UI paths.
func NewOwnerAPI(cfg OwnerAPIConfig) *OwnerAPI {
	if cfg.Auth == nil {
		panic("httpapi: OwnerAPIConfig.Auth is required")
	}
	if cfg.Venues == nil {
		panic("httpapi: OwnerAPIConfig.Venues is required")
	}
	if cfg.Limiter == nil {
		panic("httpapi: OwnerAPIConfig.Limiter is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &OwnerAPI{
		auth:            cfg.Auth,
		venues:          cfg.Venues,
		limiter:         cfg.Limiter,
		logger:          logger,
		cookieSecure:    cfg.CookieSecure,
		trustFlyHeaders: cfg.TrustFlyHeaders,
		publicOrigin:    cfg.PublicOrigin,
		spa:             cfg.SPA,
	}
}

// Register mounts S-01 routes on mux inside F-02's loggingAndRecovery wrapper.
// The /api/ and / catch-alls are method-less so they never conflict with F-02's
// /healthz, /readyz, or temporary sseprobe routes.
func (a *OwnerAPI) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/auth/login",
		withSecurityHeaders(withNoStore(a.requireSameOrigin(http.HandlerFunc(a.handleLogin)))))
	mux.Handle("POST /api/v1/auth/logout",
		withSecurityHeaders(withNoStore(a.requireSameOrigin(http.HandlerFunc(a.handleLogout)))))
	mux.Handle("GET /api/v1/auth/me",
		withSecurityHeaders(withNoStore(a.requireOwnerSession(http.HandlerFunc(a.handleMe)))))
	mux.Handle("GET /api/v1/venue",
		withSecurityHeaders(withNoStore(a.requireOwnerSession(http.HandlerFunc(a.handleGetVenue)))))
	mux.Handle("POST /api/v1/venue",
		withSecurityHeaders(withNoStore(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handleCreateVenue))))))

	mux.Handle("/api/", withSecurityHeaders(withNoStore(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	}))))
	mux.Handle("/", withSecurityHeaders(newSPAHandler(a.spa)))
}
