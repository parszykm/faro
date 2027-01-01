package httpapi

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/device"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
	"github.com/parszykm/faro/internal/realtime"
	"github.com/parszykm/faro/internal/venue"
)

// OwnerAPIConfig carries explicit dependencies for the owner, bar tablet,
// device, and SPA HTTP handlers.
type OwnerAPIConfig struct {
	Auth              *auth.Service
	Venues            *venue.Service
	Lamps             *lamp.Service
	Limiter           *auth.LoginLimiter
	PairingLimiter    *auth.AttemptLimiter // per owner, lamp pairing
	BarAccess         *barauth.Service
	Queue             *queue.Service
	Hub               *realtime.Hub
	DeviceLimiter     *device.Limiter
	BarPairingLimiter *auth.AttemptLimiter // per IP, bar tablet pairing
	Logger            *slog.Logger
	CookieSecure      bool
	TrustFlyHeaders   bool
	PublicOrigin      string
	SPA               fs.FS

	// Stopping ends open event streams when it closes. Nil never does.
	Stopping <-chan struct{}
}

// OwnerAPI registers the owner, bar tablet, and device API routes, the JSON
// /api/ 404 catch-all, and the embedded SPA onto the ServeMux.
type OwnerAPI struct {
	auth              *auth.Service
	venues            *venue.Service
	lamps             *lamp.Service
	limiter           *auth.LoginLimiter
	pairingLimiter    *auth.AttemptLimiter
	barAccess         *barauth.Service
	queue             *queue.Service
	hub               *realtime.Hub
	deviceLimiter     *device.Limiter
	barPairingLimiter *auth.AttemptLimiter
	stopping          <-chan struct{}
	logger            *slog.Logger
	cookieSecure      bool
	trustFlyHeaders   bool
	publicOrigin      string
	spa               fs.FS
	requestTimeout    time.Duration
	bodyTimeout       time.Duration
}

// NewOwnerAPI builds an OwnerAPI. A nil service, hub, or limiter panics at
// start-up (programming error); a nil SPA is allowed and yields 503 for UI
// paths.
func NewOwnerAPI(cfg OwnerAPIConfig) *OwnerAPI {
	if cfg.Auth == nil {
		panic("httpapi: OwnerAPIConfig.Auth is required")
	}
	if cfg.Venues == nil {
		panic("httpapi: OwnerAPIConfig.Venues is required")
	}
	if cfg.Lamps == nil {
		panic("httpapi: OwnerAPIConfig.Lamps is required")
	}
	if cfg.Limiter == nil {
		panic("httpapi: OwnerAPIConfig.Limiter is required")
	}
	if cfg.PairingLimiter == nil {
		panic("httpapi: OwnerAPIConfig.PairingLimiter is required")
	}
	if cfg.BarAccess == nil {
		panic("httpapi: OwnerAPIConfig.BarAccess is required")
	}
	if cfg.Queue == nil {
		panic("httpapi: OwnerAPIConfig.Queue is required")
	}
	if cfg.Hub == nil {
		panic("httpapi: OwnerAPIConfig.Hub is required")
	}
	if cfg.DeviceLimiter == nil {
		panic("httpapi: OwnerAPIConfig.DeviceLimiter is required")
	}
	if cfg.BarPairingLimiter == nil {
		panic("httpapi: OwnerAPIConfig.BarPairingLimiter is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &OwnerAPI{
		auth:              cfg.Auth,
		venues:            cfg.Venues,
		lamps:             cfg.Lamps,
		limiter:           cfg.Limiter,
		pairingLimiter:    cfg.PairingLimiter,
		barAccess:         cfg.BarAccess,
		queue:             cfg.Queue,
		hub:               cfg.Hub,
		deviceLimiter:     cfg.DeviceLimiter,
		barPairingLimiter: cfg.BarPairingLimiter,
		stopping:          cfg.Stopping,
		logger:            logger,
		cookieSecure:      cfg.CookieSecure,
		trustFlyHeaders:   cfg.TrustFlyHeaders,
		publicOrigin:      cfg.PublicOrigin,
		spa:               cfg.SPA,
		requestTimeout:    defaultRequestTimeout,
		bodyTimeout:       defaultBodyTimeout,
	}
}

// Register mounts all routes on mux inside the loggingAndRecovery wrapper. The
// /api/ and / catch-alls are method-less so they never conflict with /healthz
// and /readyz.
func (a *OwnerAPI) Register(mux *http.ServeMux) {
	api := func(h http.Handler) http.Handler {
		return withSecurityHeaders(withNoStore(a.withRequestLimits(h)))
	}
	// Streams are long-lived, so they must not get the request deadline.
	stream := func(h http.Handler) http.Handler {
		return withSecurityHeaders(withNoStore(h))
	}
	mux.Handle("POST /api/v1/auth/login", api(a.requireSameOrigin(http.HandlerFunc(a.handleLogin))))
	mux.Handle("POST /api/v1/auth/logout", api(a.requireSameOrigin(http.HandlerFunc(a.handleLogout))))
	mux.Handle("GET /api/v1/auth/me", api(a.requireOwnerSession(http.HandlerFunc(a.handleMe))))
	mux.Handle("GET /api/v1/venue", api(a.requireOwnerSession(http.HandlerFunc(a.handleGetVenue))))
	mux.Handle("POST /api/v1/venue",
		api(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handleCreateVenue)))))
	mux.Handle("GET /api/v1/lamps", api(a.requireOwnerSession(http.HandlerFunc(a.handleListLamps))))
	mux.Handle("POST /api/v1/lamps/pair",
		api(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handlePairLamp)))))
	mux.Handle("GET /api/v1/venue/stream", stream(a.requireOwnerSession(http.HandlerFunc(a.handleVenueStream))))

	mux.Handle("POST /api/v1/bar-access/codes",
		api(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handleCreateBarCode)))))
	mux.Handle("GET /api/v1/bar-access/sessions", api(a.requireOwnerSession(http.HandlerFunc(a.handleListBarSessions))))
	mux.Handle("DELETE /api/v1/bar-access/sessions",
		api(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handleRevokeAllBarSessions)))))
	mux.Handle("DELETE /api/v1/bar-access/sessions/{id}",
		api(a.requireSameOrigin(a.requireOwnerSession(http.HandlerFunc(a.handleRevokeBarSession)))))

	mux.Handle("POST /api/v1/bar/pair", api(a.requireSameOrigin(http.HandlerFunc(a.handleBarPair))))
	mux.Handle("GET /api/v1/bar/queue", api(a.requireBarSession(http.HandlerFunc(a.handleBarQueue))))
	mux.Handle("GET /api/v1/bar/stream", stream(a.requireBarSession(http.HandlerFunc(a.handleBarStream))))

	// Lamps are not browsers: no cookies and no same-origin check.
	mux.Handle("POST /api/v1/device/call", api(http.HandlerFunc(a.handleDeviceCall)))

	mux.Handle("/api/", withSecurityHeaders(withNoStore(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	}))))
	mux.Handle("/", withSecurityHeaders(newSPAHandler(a.spa)))
}

// writeInternalError logs err and answers 503 when the request ran out of time
// or the client went away, or 500 otherwise.
func (a *OwnerAPI) writeInternalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	a.writeOpError(r.Context(), w, r, msg, err)
}

// writeOpError behaves like writeInternalError, evaluating cancellation and
// deadlines against opCtx (which may be detached from r.Context() or carry its
// own timeout) as well as err itself.
func (a *OwnerAPI) writeOpError(opCtx context.Context, w http.ResponseWriter, r *http.Request, msg string, err error) {
	ctxErr := opCtx.Err()
	if !errors.Is(ctxErr, context.Canceled) {
		a.logger.Error(msg, "request_id", RequestID(r.Context()), "err", err)
	}
	if ctxErr != nil || errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusServiceUnavailable, "service temporarily unavailable")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal server error")
}
