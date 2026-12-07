// Package api is xzdrive's HTTP API (see api/openapi.yaml).
//
// The web app is a static SPA on another origin (a sibling subdomain), so the
// API answers CORS with credentials for the configured origins only, and
// state-changing requests must either come from an allowed Origin or carry no
// Origin at all (non-browser clients such as the mobile app).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"xzdrive/internal/backend"
	"xzdrive/internal/backup"
	"xzdrive/internal/jobs"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/thumb"
	"xzdrive/internal/vfs"
	"xzdrive/internal/xzcrypt"
)

// Config holds the server settings. Zero values get defaults in New.
type Config struct {
	// AllowedOrigins are the web app origins, e.g. "https://drive.example.com".
	AllowedOrigins []string
	// PublicURL is the API's own external base URL, used for signed links.
	PublicURL string
	// CookieSecure sets the Secure flag on the session cookie.
	CookieSecure bool
	SessionTTL   time.Duration
	LinkTTL      time.Duration
	// StagingDir holds partial uploads. It needs room for the largest file.
	StagingDir string
	// ThumbDir caches previews of plain (unencrypted) images. Empty: no cache.
	ThumbDir string
	// ChunkMax caps one PATCH body or WebSocket frame (keep under proxy limits).
	ChunkMax  int64
	UploadTTL time.Duration
	// SetupToken must be presented to the first-run setup endpoint, so a
	// fresh server exposed to the internet can't be claimed by someone else.
	SetupToken string
	// TrustedIPHeader names a header set by a trusted proxy with the client
	// IP (e.g. "CF-Connecting-IP"). Empty: use the TCP peer address.
	TrustedIPHeader string
	// Argon is used for the login password hash.
	Argon   xzcrypt.Argon2Params
	Version string
	// BackupDir is where backups kept on the server go (default: "backups"
	// next to StagingDir).
	BackupDir string
	Logger    *slog.Logger
}

type Server struct {
	cfg     Config
	st      *store.Store
	keys    *keys.Manager
	vfs     *vfs.VFS
	log     *slog.Logger
	mux     *http.ServeMux
	routes  []string // "METHOD /pattern", for the spec contract test
	limiter *limiter
	// davLimiter counts wrong WebDAV app passwords, apart from sign-ins.
	davLimiter *limiter
	uploads    *uploads
	jobs       *jobs.Runner
	backups    *backup.Service
	backupMu   sync.Mutex // one backup queued at a time
	zips       zipRequests
	usage      usageCache

	connects connects
	thumbSem chan struct{}
	// googleEndpoint and createMountFn are swappable in tests.
	googleEndpoint oauth2.Endpoint
	createMountFn  func(context.Context, vfs.MountConfig) (*vfs.Mount, error)

	setupMu sync.Mutex
}

// New builds the server and loads pending upload sessions from StagingDir.
// ctx bounds background work (upload finalisation, cleanup).
func New(ctx context.Context, cfg Config, st *store.Store, km *keys.Manager, v *vfs.VFS) (*Server, error) {
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = 30 * 24 * time.Hour
	}
	if cfg.LinkTTL == 0 {
		cfg.LinkTTL = 6 * time.Hour
	}
	if cfg.ChunkMax == 0 {
		cfg.ChunkMax = 32 << 20
	}
	if cfg.UploadTTL == 0 {
		cfg.UploadTTL = 24 * time.Hour
	}
	if cfg.Argon == (xzcrypt.Argon2Params{}) {
		cfg.Argon = xzcrypt.DefaultArgon2
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.StagingDir == "" {
		return nil, errors.New("api: StagingDir is required")
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	s := &Server{
		cfg:     cfg,
		st:      st,
		keys:    km,
		vfs:     v,
		log:     cfg.Logger,
		mux:     http.NewServeMux(),
		limiter: newLimiter(10, 15*time.Minute),
		// File managers retry a saved wrong password a lot; be roomier.
		davLimiter: newLimiter(30, 15*time.Minute),

		thumbSem:       make(chan struct{}, thumbConcurrency),
		googleEndpoint: google.Endpoint,
		createMountFn:  v.CreateMount,
	}
	var err error
	if s.uploads, err = newUploads(ctx, s); err != nil {
		return nil, err
	}
	if err := s.startJobs(ctx); err != nil {
		return nil, err
	}
	s.registerRoutes()
	return s, nil
}

func (s *Server) handle(pattern string, h http.HandlerFunc) {
	s.routes = append(s.routes, pattern)
	s.mux.HandleFunc(pattern, h)
}

func (s *Server) registerRoutes() {
	pub, auth := s.handle, func(p string, h http.HandlerFunc) { s.handle(p, s.requireAuth(h)) }

	pub("GET /v1/status", s.getStatus)
	pub("POST /v1/setup", s.setup)
	pub("POST /v1/setup/restore", s.restoreSetup)
	pub("POST /v1/session", s.login)
	auth("DELETE /v1/session", s.logout)

	auth("GET /v1/encryption", s.getEncryption)
	auth("POST /v1/encryption/unlock", s.unlock)
	auth("POST /v1/encryption/lock", s.lock)
	auth("GET /v1/encryption/recovery-kit", s.getRecoveryKit)
	auth("PUT /v1/encryption/passphrase", s.changePassphrase)
	auth("PUT /v1/encryption/auto-unlock", s.setAutoUnlock)

	auth("GET /v1/mounts", s.listMounts)
	auth("POST /v1/mounts", s.createMount)
	auth("PATCH /v1/mounts/{name}", s.updateMount)
	auth("DELETE /v1/mounts/{name}", s.deleteMount)

	auth("GET /v1/google/client", s.getGoogleClient)
	auth("PUT /v1/google/client", s.setGoogleClient)
	auth("POST /v1/google/connect", s.startGoogleConnect)
	auth("POST /v1/google/connect/finish", s.finishGoogleConnect)

	auth("GET /v1/fs/list", s.listDir)
	auth("GET /v1/fs/stat", s.stat)
	auth("POST /v1/fs/mkdir", s.mkdir)
	auth("POST /v1/fs/move", s.move)
	auth("POST /v1/fs/delete", s.deletePath)
	auth("GET /v1/fs/policy", s.getPolicy)
	auth("PUT /v1/fs/policy", s.setPolicy)
	auth("POST /v1/fs/convert", s.convert)
	auth("POST /v1/fs/dedupe", s.dedupe)
	auth("POST /v1/fs/link", s.createLink)
	auth("POST /v1/fs/zip", s.createZip)
	auth("GET /v1/fs/thumb", s.thumbnail)

	auth("GET /v1/search", s.search)

	auth("GET /v1/favorites", s.listFavorites)
	auth("POST /v1/favorites", s.addFavorite)
	auth("DELETE /v1/favorites", s.removeFavorite)
	auth("GET /v1/recent", s.listRecent)
	auth("DELETE /v1/recent", s.clearRecent)

	auth("GET /v1/jobs", s.listJobs)
	auth("DELETE /v1/jobs", s.clearJobs)
	auth("POST /v1/jobs/transfer", s.createTransfer)
	auth("POST /v1/jobs/convert", s.createConvert)
	auth("POST /v1/jobs/{id}/cancel", s.cancelJob)
	auth("POST /v1/jobs/{id}/retry", s.retryJob)
	auth("DELETE /v1/jobs/{id}", s.deleteJob)

	auth("GET /v1/settings", s.getSettings)
	auth("PUT /v1/settings", s.putSettings)
	auth("GET /v1/backups", s.getBackupStatus)
	auth("POST /v1/backups/run", s.runBackup)
	auth("POST /v1/backups/verify", s.verifyBackup)

	auth("GET /v1/trash", s.listTrash)
	auth("DELETE /v1/trash", s.emptyTrash)
	auth("POST /v1/trash/{id}/restore", s.restoreTrash)
	auth("DELETE /v1/trash/{id}", s.purgeTrash)

	pub("GET /dl/{token}", s.download)

	auth("POST /v1/uploads", s.createUpload)
	auth("GET /v1/uploads/{id}", s.getUpload)
	auth("PATCH /v1/uploads/{id}", s.appendUpload)
	auth("DELETE /v1/uploads/{id}", s.cancelUpload)
	auth("GET /v1/uploads/{id}/ws", s.uploadWS)

	auth("GET /v1/app-passwords", s.listAppPasswords)
	auth("POST /v1/app-passwords", s.createAppPassword)
	auth("DELETE /v1/app-passwords/{id}", s.deleteAppPassword)

	// WebDAV isn't part of the REST spec (and its methods aren't REST), so it
	// is registered directly rather than through handle.
	dav := s.davHandler()
	s.mux.Handle(davPrefix, dav)
	s.mux.Handle(davPrefix+"/", dav)
}

// Handler returns the full middleware chain.
func (s *Server) Handler() http.Handler {
	return s.timed(s.cors(s.originGuard(s.mux)))
}

// slowRequest is how long an API call may take before it's logged.
const slowRequest = 500 * time.Millisecond

// timed logs API calls that take long, to find what makes the app feel
// slow. Downloads, uploads and WebDAV run long by nature and are left out.
func (s *Server) timed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if d := time.Since(start); d > slowRequest && strings.HasPrefix(r.URL.Path, "/v1/") &&
			!strings.HasPrefix(r.URL.Path, "/v1/uploads") {
			s.log.Warn("slow request", "method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery, "took", d.Round(time.Millisecond))
		}
	})
}

// --- origin handling ---

func (s *Server) originAllowed(origin string) bool {
	return slices.Contains(s.cfg.AllowedOrigins, origin) || (s.cfg.PublicURL != "" && origin == s.cfg.PublicURL)
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Upload-Offset, Range")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			h.Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges, Upload-Offset")
		} else if origin != "" {
			w.Header().Add("Vary", "Origin")
		}
		next.ServeHTTP(w, r)
	})
}

// originGuard rejects browser requests from other sites. Unsafe methods and
// the upload WebSocket (a GET) must come from an allowed origin; requests
// without an Origin header are non-browser clients and pass.
func (s *Server) originGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		if origin != "" && !s.originAllowed(origin) && (!safe || isWebSocket(r)) {
			writeErr(w, http.StatusForbidden, "unauthorized", "origin not allowed")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}
		next.ServeHTTP(w, r)
	})
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// clientIP returns the address used for rate limiting.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustedIPHeader != "" {
		if ip := strings.TrimSpace(r.Header.Get(s.cfg.TrustedIPHeader)); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// --- JSON and errors ---

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var errBadRequest = errors.New("bad request")

func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errBadRequest}, a...)...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Code: code, Message: msg})
}

// errStatus maps an internal error to an HTTP status and API error code.
func errStatus(err error) (int, string) {
	switch {
	case errors.Is(err, errBadRequest),
		errors.Is(err, vfs.ErrBadPath), errors.Is(err, vfs.ErrIsRoot), errors.Is(err, vfs.ErrCrossMount),
		errors.Is(err, vfs.ErrBadMountName), errors.Is(err, vfs.ErrSizeMismatch),
		errors.Is(err, backend.ErrIsDir), errors.Is(err, backend.ErrNotDir), errors.Is(err, jobs.ErrUnknownKind),
		errors.Is(err, keys.ErrBadRecoveryKit), errors.Is(err, xzcrypt.ErrBadSealedKEK),
		errors.Is(err, xzcrypt.ErrWeakArgon2), errors.Is(err, backend.ErrUnsupported):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, errUnauthorized), errors.Is(err, errWrongLogin), errors.Is(err, xzcrypt.ErrWrongKey):
		return http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, errForbidden):
		return http.StatusForbidden, "unauthorized"
	case errors.Is(err, vfs.ErrNotFound), errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, backend.ErrChanged):
		return http.StatusConflict, "changed"
	case errors.Is(err, backend.ErrExists), errors.Is(err, vfs.ErrMountExists), errors.Is(err, errBusy), errors.Is(err, vfs.ErrMountBusy),
		errors.Is(err, jobs.ErrRunning):
		return http.StatusConflict, "conflict"
	case errors.Is(err, keys.ErrNotSetUp), errors.Is(err, errNotSetUp):
		return http.StatusConflict, "not_set_up"
	case errors.Is(err, keys.ErrAlreadySetUp), errors.Is(err, errAlreadySetUp):
		return http.StatusConflict, "already_set_up"
	case errors.Is(err, vfs.ErrLocked):
		return http.StatusLocked, "locked"
	case errors.Is(err, errTooMany):
		return http.StatusTooManyRequests, "too_many_requests"
	}
	if errors.Is(err, thumb.ErrUnsupported) {
		return http.StatusUnsupportedMediaType, "bad_request"
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) || errors.Is(err, errTooLarge) {
		return http.StatusRequestEntityTooLarge, "bad_request"
	}
	return http.StatusInternalServerError, "internal"
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, code := errStatus(err)
	msg := err.Error()
	if status == http.StatusInternalServerError {
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		if errors.Is(err, xzcrypt.ErrCorrupt) {
			msg = "the stored file is corrupt or was modified outside xzdrive"
		}
		if errors.Is(err, xzcrypt.ErrUnknownKEK) {
			msg = "this file was encrypted with a key this server doesn't have (probably by another xzdrive setup), so it can't be read here"
		}
	}
	writeErr(w, status, code, msg)
}

// decode reads a JSON request body (max 1 MiB). Requiring the JSON content
// type also keeps plain HTML forms from reaching these endpoints.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		return badRequest("Content-Type must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return badRequest("invalid JSON body: %v", err)
	}
	return nil
}

// --- rate limiting ---

var errTooMany = errors.New("too many failed attempts; try again later")

// limiter counts failures per key in fixed windows.
type limiter struct {
	max    int
	window time.Duration

	mu   sync.Mutex
	hits map[string]*window
}

type window struct {
	n     int
	reset time.Time
}

func newLimiter(max int, w time.Duration) *limiter {
	return &limiter{max: max, window: w, hits: map[string]*window{}}
}

// Allow reports whether key may try again.
func (l *limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.hits[key]
	return !ok || time.Now().After(w.reset) || w.n < l.max
}

// Fail records a failed attempt.
func (l *limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.hits) > 10000 {
		for k, w := range l.hits {
			if now.After(w.reset) {
				delete(l.hits, k)
			}
		}
	}
	w, ok := l.hits[key]
	if !ok || now.After(w.reset) {
		w = &window{reset: now.Add(l.window)}
		l.hits[key] = w
	}
	w.n++
}
