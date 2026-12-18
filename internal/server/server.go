// Package server is the histori sync server behind `histori serve`: an
// account store (passkeys, device tokens; ported from banjo/nota) and an
// append-only log of sealed records per account. The server never sees
// plaintext: records are encrypted on the device with the account key.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/protocol"
)

// DefaultMaxBytes is the default per-account quota of stored ciphertext.
const DefaultMaxBytes = 5 << 30

// Config configures a Server.
type Config struct {
	// DataDir holds the database (histori.db).
	DataDir string
	// Logger receives one wide event per request; slog.Default if nil.
	Logger *slog.Logger
	// KeepAlive is the SSE keepalive interval; 25 s if 0.
	KeepAlive time.Duration
	// PublicURL is where the server is reached, e.g.
	// https://histori.banjoanton.com. Its origin is the only browser
	// origin allowed for passkeys and cookie requests.
	PublicURL string
	// RPID is the WebAuthn relying party ID (the domain). Passkeys are
	// off when empty.
	RPID string
	// ExtraOrigins are further allowed browser origins (local dev).
	ExtraOrigins []string
	// CookieInsecure drops the Secure flag (plain-http local dev only).
	CookieInsecure bool
	// Signup is who may create an account (default SignupInvite).
	Signup SignupMode
	// SessionTTL is how long an unused browser session lives.
	SessionTTL time.Duration
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is
	// believed (see ParseProxies).
	TrustedProxies []netip.Prefix
	// AuthRateLimit is sign-in attempts per IP per minute (default 30);
	// negative turns the limit off.
	AuthRateLimit int
	// PollInterval is the minimum device-code poll interval.
	PollInterval time.Duration
	// MaxBytes is the per-account ciphertext quota (DefaultMaxBytes if 0).
	MaxBytes int64
	// Now is the clock (time.Now if nil); tests move it.
	Now func() time.Time
}

// Server is the sync server. Create it with New and serve Handler.
type Server struct {
	cfg    Config
	store  *Store
	log    *slog.Logger
	mux    *http.ServeMux
	broker *broker
	wa     *webauthn.WebAuthn
	limit  *limiter
	// claimLimit counts pairing claims per account.
	claimLimit *limiter
}

// DBFile is the database file name inside the data directory.
const DBFile = brand.Name + ".db"

// OpenData opens the store in a data directory, creating it if needed.
func OpenData(ctx context.Context, dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("server: no data directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	return OpenStore(ctx, filepath.Join(dir, DBFile))
}

// origin returns scheme://host of a URL.
func origin(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme == "" || p.Host == "" {
		return ""
	}
	return p.Scheme + "://" + p.Host
}

// New opens the data directory and returns a server ready to serve.
func New(ctx context.Context, cfg Config) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = 25 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Signup == "" {
		cfg.Signup = SignupInvite
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	cfg.PollInterval = max(cfg.PollInterval.Round(time.Second), time.Second)
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	var wa *webauthn.WebAuthn
	if cfg.RPID != "" {
		origins := cfg.webOrigins()
		if len(origins) == 0 {
			return nil, errors.New("server: passkeys need a public URL (HISTORI_SERVER_PUBLIC_URL)")
		}
		var err error
		wa, err = webauthn.New(&webauthn.Config{RPID: cfg.RPID, RPDisplayName: brand.Name, RPOrigins: origins})
		if err != nil {
			return nil, fmt.Errorf("server: passkeys: %w", err)
		}
	}
	st, err := OpenData(ctx, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	st.now = cfg.Now
	s := &Server{cfg: cfg, store: st, log: cfg.Logger, mux: http.NewServeMux(), broker: newBroker(), wa: wa}
	if cfg.AuthRateLimit >= 0 {
		n := cfg.AuthRateLimit
		if n == 0 {
			n = 30
		}
		s.limit = newLimiter(n, 20, cfg.Now)
	}
	s.claimLimit = newLimiter(protocol.PairingClaims, protocol.PairingClaims, cfg.Now)
	s.routes()
	return s, nil
}

// webOrigins are the browser origins allowed for passkeys and cookies.
func (c Config) webOrigins() []string {
	var out []string
	if o := origin(c.PublicURL); o != "" {
		out = append(out, o)
	}
	return append(out, c.ExtraOrigins...)
}

// Store returns the server's database.
func (s *Server) Store() *Store { return s.store }

// DataDir is the server's data directory.
func (s *Server) DataDir() string { return s.cfg.DataDir }

// Close closes the database. Call it after the HTTP server has shut down.
func (s *Server) Close() error {
	s.broker.close()
	return s.store.Close()
}

// ready checks that the database answers and the data directory takes
// writes.
func (s *Server) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var one int
	if err := s.store.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	f, err := os.CreateTemp(s.cfg.DataDir, ".ready-*")
	if err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	f.Close()
	return os.Remove(f.Name())
}

// Handler returns the HTTP handler of the whole server.
func (s *Server) Handler() http.Handler { return s.logged(s.cors(s.mux)) }

// handlerFunc is an API handler: it returns an error to send instead of
// writing one itself.
type handlerFunc func(w http.ResponseWriter, r *http.Request, p Principal) error

func (s *Server) routes() {
	// /healthz says the process serves HTTP (liveness); /readyz also
	// checks the database and the data directory (readiness).
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if err := s.ready(r.Context()); err != nil {
			info(r).attrs = append(info(r).attrs, "err", err.Error())
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready\n"))
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	v1 := func(pattern string, h handlerFunc) { s.mux.Handle(pattern, s.v1(h)) }
	v1("POST /v1/records", s.pushRecords)
	v1("GET /v1/records", s.pullRecords)
	v1("DELETE /v1/records", s.deleteRecords)
	v1("GET /v1/hosts", s.hosts)
	v1("GET /v1/events", s.events)
	v1("GET /v1/keys", s.getKeys)
	v1("PUT /v1/keys", s.putKey)
	v1("POST /v1/pairing", s.createPairing)
	v1("POST /v1/pairing/{id}/claim", s.claimPairing)
	s.authRoutes()
	s.flowRoutes()
	s.webRoutes()
	s.mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		s.writeErr(w, r, &apiErr{http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Message: "no such route"}})
	})
}

// reqInfo collects the fields of a request's wide log event.
type reqInfo struct {
	user, device string
	code         string
	attrs        []any
}

type ctxKey struct{}

func info(r *http.Request) *reqInfo {
	if ri, ok := r.Context().Value(ctxKey{}).(*reqInfo); ok {
		return ri
	}
	return &reqInfo{}
}

// statusWriter records the status and size of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Flush lets SSE flush through the wrapper.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the original writer to http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type countingBody struct {
	r interface {
		Read([]byte) (int, error)
		Close() error
	}
	n atomic.Int64
}

func (c *countingBody) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(int64(n))
	return n, err
}

func (c *countingBody) Close() error { return c.r.Close() }

// logged wraps h with one wide log event per request. Bodies are never
// logged (they are ciphertext anyway); only sizes.
func (s *Server) logged(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ri := &reqInfo{}
		body := &countingBody{r: r.Body}
		r.Body = body
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, ri))
		sw := &statusWriter{ResponseWriter: w}
		h.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		attrs := []any{"method", r.Method, "route", route, "status", status,
			"duration", time.Since(start).Round(time.Microsecond), "bytes_in", body.n.Load(), "bytes_out", sw.bytes}
		if ri.user != "" {
			attrs = append(attrs, "user", ri.user, "device", ri.device)
		}
		if ri.code != "" {
			attrs = append(attrs, "code", ri.code)
		}
		attrs = append(attrs, ri.attrs...)
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		}
		s.log.Log(r.Context(), level, "request", attrs...)
	})
}

// v1 checks the protocol version and the device token, then runs h.
func (s *Server) v1(h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
		if err := checkProtocol(r); err != nil {
			s.writeErr(w, r, err)
			return
		}
		p, err := s.authenticate(r)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		ri := info(r)
		ri.user, ri.device = p.Email, p.Device
		if err := h(w, r, p); err != nil {
			s.writeErr(w, r, err)
		}
	})
}

func checkProtocol(r *http.Request) error {
	v := r.Header.Get(protocol.HeaderProtocol)
	if v == "" {
		v = r.URL.Query().Get(protocol.QueryProtocol)
	}
	supported := []int{protocol.Version}
	if v == "" {
		return &apiErr{http.StatusUpgradeRequired, protocol.Error{Code: protocol.CodeUnsupportedProtocol, Supported: supported,
			Message: fmt.Sprintf("missing %s header; this server speaks sync protocol %d", protocol.HeaderProtocol, protocol.Version)}}
	}
	major, err := protocol.ParseVersion(v)
	if err != nil || major != protocol.Version {
		return &apiErr{http.StatusUpgradeRequired, protocol.Error{Code: protocol.CodeUnsupportedProtocol, Supported: supported,
			Message: fmt.Sprintf("sync protocol %q is not supported by this server (it speaks %d); update %s", v, protocol.Version, brand.Name)}}
	}
	return nil
}

func (s *Server) authenticate(r *http.Request) (Principal, error) {
	unauthorized := func(msg string) error {
		return &apiErr{http.StatusUnauthorized, protocol.Error{Code: protocol.CodeUnauthorized, Message: msg}}
	}
	auth := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || strings.TrimSpace(tok) == "" {
		return Principal{}, unauthorized("missing bearer token")
	}
	p, err := s.store.Authenticate(r.Context(), strings.TrimSpace(tok))
	if errors.Is(err, ErrNotFound) {
		return Principal{}, unauthorized("unknown or revoked token")
	}
	return p, err
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apiErr
	var pe *protocol.Error
	switch {
	case errors.As(err, &ae):
	case errors.As(err, &pe):
		ae = &apiErr{http.StatusBadRequest, *pe}
	case errors.Is(err, ErrNotFound):
		ae = &apiErr{http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}}
	case errors.Is(err, ErrExists):
		ae = &apiErr{http.StatusConflict, protocol.Error{Code: protocol.CodeExists, Message: err.Error()}}
	case errors.Is(err, context.Canceled):
		ae = &apiErr{499, protocol.Error{Code: "canceled", Message: "client went away"}}
	default:
		info(r).attrs = append(info(r).attrs, "err", err.Error())
		ae = &apiErr{http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Message: "internal error"}}
	}
	info(r).code = ae.body.Code
	writeJSON(w, ae.status, ae.body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// ListenAndServe serves on addr until ctx is done, then shuts down
// gracefully. ready, when not nil, is called with the bound address.
func (s *Server) ListenAndServe(ctx context.Context, addr string, grace time.Duration, ready func(net.Addr)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return context.WithoutCancel(ctx) }}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	if ready != nil {
		ready(ln.Addr())
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	s.broker.close() // ends SSE streams so Shutdown does not wait on them
	sctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
