// Package web serves DRED's pages (server-rendered HTML), the sign-in flow,
// the staff upload forms and the open read API.
package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dred/internal/auth"
	"dred/internal/blob"
	"dred/internal/catalog"
	"dred/internal/config"
	"dred/internal/forge"
	"dred/internal/github"
	"dred/internal/mail"
	"dred/internal/ratelimit"
	"dred/internal/scan"
	"dred/internal/signing"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

const (
	sessionCookie = "dred_session"
	csrfCookie    = "dred_csrf"
	loginCookie   = "dred_login"
	sessionTTL    = 30 * 24 * time.Hour
	loginTTL      = 10 * time.Minute
	pendingTTL    = 10 * time.Minute // a sign-in waiting for its 2-step code
)

// Server is the DRED web application.
type Server struct {
	cfg         config.Config
	store       catalog.Store
	blobs       *blob.Store
	scanKick    chan struct{}  // wakes RunScans
	projectMu   sync.Mutex     // project state and hosted source change together
	scanMu      sync.Mutex     // guards scanning
	scanning    map[int64]bool // releases being scanned now
	actions     actionsVerifier
	buildsMu    sync.Mutex // guards buildsReady
	buildsReady bool       // the forge has DRED's build workflow and webhook
	providers   []auth.Provider
	byName      map[string]auth.Provider
	pages       map[string]*template.Template
	apiLimit    *ratelimit.Limiter
	authLimit   *ratelimit.Limiter
	reportLimit *ratelimit.Limiter
	log         *slog.Logger
	now         func() time.Time
	appSums     fileSums // the desktop app's installers

	mailer      mail.Sender    // notices to authors (spec 3.1); nil when no SMTP server is configured
	recipeSlots chan struct{}  // bound expanded language dictionaries in memory
	luaSlots    chan struct{}  // bounds simultaneous compiler processes
	scanner     *scan.Scanner  // antivirus (spec 3.4); nil when none is configured
	signer      signing.Signer // signs release records (spec 3.5); nil on a DRED without one
	gh          *github.Client // linked GitHub repositories (decision 13)
	forge       *forge.Client  // DRED's own Forgejo (spec 7); nil when none is configured
	idp         *idProvider    // DRED as the forge's OpenID provider; nil without forge sign-in
	hookClient  *http.Client   // release announcements
	bg          sync.WaitGroup // announcements, mail and mirror builds in flight
}

// Wait waits for background work (release announcements) to finish.
func (s *Server) Wait() { s.bg.Wait() }

// SetSigner makes every release published from now on carry a signed record.
// Without one, releases are published unsigned. Call it before serving.
func (s *Server) SetSigner(sg signing.Signer) { s.signer = sg }

// New builds the server.
func New(cfg config.Config, store catalog.Store, blobs *blob.Store, providers []auth.Provider, log *slog.Logger) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg: cfg, store: store, blobs: blobs, providers: providers, byName: map[string]auth.Provider{},
		recipeSlots: make(chan struct{}, 2),
		apiLimit:    ratelimit.New(cfg.RatePerMinute, max(cfg.RatePerMinute/4, 10)),
		authLimit:   ratelimit.New(10, 5),
		reportLimit: ratelimit.New(6, 3), // reports and claims from one address
		log:         log, now: time.Now,
		gh:         &github.Client{API: cfg.GitHub.API, Token: cfg.GitHub.Token},
		hookClient: &http.Client{Timeout: 10 * time.Second},
	}
	if cfg.Forge.Actions != nil {
		s.actions = auth.NewActions(*cfg.Forge.Actions, cfg.BaseURL)
	}
	for _, p := range providers {
		s.byName[p.Name()] = p
	}
	if cfg.Mail.SMTP != "" {
		s.mailer = mail.SMTP{Addr: cfg.Mail.SMTP, From: cfg.Mail.From, Username: cfg.Mail.Username, Password: cfg.Mail.Password, TLS: cfg.Mail.TLS}
	}
	if cfg.Forge.URL != "" {
		s.forge = &forge.Client{URL: cfg.Forge.URL, Token: cfg.Forge.Token, Org: cfg.Forge.Org}
		if cfg.Forge.ClientSecret != "" {
			key, err := loadIDKey(cfg.DataDir)
			if err != nil {
				return nil, fmt.Errorf("forge sign-in key: %w", err)
			}
			s.idp = newIDProvider(key)
		}
	}
	if cfg.CheckLua {
		s.luaSlots = make(chan struct{}, 2)
	}
	if len(cfg.ScanCommand) > 0 {
		s.scanner = scan.New(cfg.ScanCommand, time.Minute, 2)
		s.scanKick, s.scanning = make(chan struct{}, 1), map[int64]bool{}
	}
	if err := s.parseTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) parseTemplates() error {
	funcs := template.FuncMap{
		"checkLua":       func() bool { return s.cfg.CheckLua },
		"date":           func(t time.Time) string { return t.UTC().Format("2006-01-02") },
		"datetime":       func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
		"markdown":       renderMarkdown,
		"buildLogPath":   buildLogPath,
		"assets":         assetsVersion,
		"websiteVersion": websiteVersion,
		"bytes":          humanBytes,
		"count":          humanCount,
		"join":           strings.Join,
		"ints":           joinInts,
		"initial":        initial,
		"icon":           iconPath,
		"address":        shortAddress,
		"sortname":       func(s string) string { return sortNames[s] },
		"licences":       func() []licence { return licences },
		"short":          func(s string) string { return s[:min(12, len(s))] },
		"add":            func(a, b int) int { return a + b },
		"plural": func(n int, one, many string) string {
			if n == 1 {
				return one
			}
			return many
		},
		"sub":  func(a, b int) int { return a - b },
		"list": func(xs ...string) []string { return xs },
	}
	pages, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return err
	}
	s.pages = map[string]*template.Template{}
	for _, p := range pages {
		name := strings.TrimSuffix(strings.TrimPrefix(p, "templates/"), ".html")
		if name == "layout" || name == "fields" {
			continue
		}
		t, err := template.New(name).Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/fields.html", p)
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	return nil
}

// Handler is the whole site.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheFor(time.Hour, http.FileServerFS(static))))
	// Browsers ask for this one by itself.
	mux.Handle("GET /favicon.ico", cacheFor(24*time.Hour, http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })

	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /projects", s.browse)
	mux.HandleFunc("GET /p/{id}", s.project)
	mux.HandleFunc("GET /p/{id}/git", s.publisher(s.connectGit))
	mux.HandleFunc("GET /p/{id}/v/{version}", s.release)
	mux.HandleFunc("GET /p/{id}/v/{version}/download", s.limited(s.download))
	mux.HandleFunc("GET /p/{id}/v/{version}/build.log", s.limited(s.buildLog))
	mux.HandleFunc("GET /p/{id}/builds/{build}/log", s.limited(s.privateBuildLog))
	mux.HandleFunc("POST /p/{id}/builds/{build}/retry", s.admin(s.retryBuild))
	mux.HandleFunc("GET /u/{uid}", s.author)

	mux.HandleFunc("GET /signin", s.signinPage)
	mux.HandleFunc("POST /signin/local", s.signinLocal)
	mux.HandleFunc("GET /auth/{provider}/login", s.authLogin)
	mux.HandleFunc("GET /auth/{provider}/callback", s.authCallback)
	mux.HandleFunc("POST /signout", s.signout)
	mux.HandleFunc("GET /account", s.account)
	mux.HandleFunc("GET /account/sync", s.syncPage)
	mux.HandleFunc("POST /account/sync", s.syncPage)
	mux.HandleFunc("POST /api/v1/sync/pair", s.limited(s.syncAPI))
	mux.HandleFunc("GET /api/v1/sync", s.limited(s.syncAPI))
	mux.HandleFunc("PUT /api/v1/sync", s.limited(s.syncAPI))
	mux.HandleFunc("GET /account/name", s.namePage)
	mux.HandleFunc("POST /account/name", s.nameSave)
	mux.HandleFunc("POST /account/name/check", s.limited(s.nameCheck))
	mux.HandleFunc("GET /account/handle", s.handlePage)
	mux.HandleFunc("POST /account/handle", s.handleSave)
	if s.idp != nil {
		mux.HandleFunc("GET /.well-known/openid-configuration", s.oidcDiscovery)
		mux.HandleFunc("GET /oauth/jwks", s.oidcJWKS)
		mux.HandleFunc("GET /oauth/authorize", s.oidcAuthorize)
		mux.HandleFunc("POST /oauth/token", s.limited(s.oidcToken))
		mux.HandleFunc("GET /oauth/userinfo", s.oidcUserinfo)
		mux.HandleFunc("POST /oauth/userinfo", s.oidcUserinfo)
	}
	mux.HandleFunc("GET /account/2fa", s.accountTwoStep)
	mux.HandleFunc("POST /account/2fa", s.accountTwoStepPost)
	mux.HandleFunc("GET /signin/2fa", s.twoStepPage)
	mux.HandleFunc("POST /signin/2fa", s.twoStepSignin)

	mux.HandleFunc("GET /projects/new", s.publisher(s.newProjectForm))
	mux.HandleFunc("POST /projects", s.publisher(s.createProject))
	mux.HandleFunc("GET /projects/check", s.publisher(s.checkProject))
	mux.HandleFunc("GET /p/{id}/edit", s.publisher(s.editForm))
	mux.HandleFunc("POST /p/{id}/components/import", s.staff(s.importComponent))
	mux.HandleFunc("POST /p/{id}/components", s.publisher(s.saveComponents))
	mux.HandleFunc("POST /p/{id}/edit", s.publisher(s.editSave))
	mux.HandleFunc("POST /p/{id}/list", s.publisher(s.listDraft))
	mux.HandleFunc("POST /p/{id}/screenshots", s.publisher(s.addScreenshot))
	mux.HandleFunc("POST /p/{id}/picture", s.publisher(s.saveIcon))
	mux.HandleFunc("POST /p/{id}/picture/delete", s.publisher(s.deleteIcon))
	mux.HandleFunc("POST /p/{id}/native", s.staff(s.saveNative))
	mux.HandleFunc("POST /p/{id}/native/build", s.staff(s.buildTag))
	mux.HandleFunc("POST /p/{id}/screenshots/{sid}/delete", s.publisher(s.deleteScreenshot))
	mux.HandleFunc("GET /p/{id}/s/{name}", s.screenshot)
	mux.HandleFunc("GET /p/{id}/upload", s.publisher(s.uploadForm))
	mux.HandleFunc("POST /p/{id}/releases", s.publisher(s.uploadRelease))
	mux.HandleFunc("GET /p/{id}/import", s.publisher(s.importPage))
	mux.HandleFunc("POST /p/{id}/import", s.publisher(s.importRelease))
	mux.HandleFunc("POST /p/{id}/repo", s.publisher(s.linkRepo))
	mux.HandleFunc("POST /p/{id}/hook", s.publisher(s.hookSetup))
	mux.HandleFunc("GET /p/{id}/tokens", s.publisher(s.tokensPage))
	mux.HandleFunc("POST /p/{id}/tokens", s.publisher(s.tokensPost))
	mux.HandleFunc("POST /p/{id}/v/{version}/withdraw", s.verified(s.withdrawRelease))
	mux.HandleFunc("POST /p/{id}/v/{version}/delete", s.admin(s.deleteRelease))
	mux.HandleFunc("POST /staff/users/{id}/draft-limit", s.admin(s.draftLimit))
	mux.HandleFunc("POST /staff/users/{id}/ban", s.admin(s.banUser))
	mux.HandleFunc("POST /p/{id}/owners", s.admin(s.changeOwners))
	mux.HandleFunc("GET /staff/queue", s.staff(s.queue))
	mux.HandleFunc("POST /staff/queue/{id}", s.staff(s.decide))
	mux.HandleFunc("GET /terms", s.termsPage)
	mux.HandleFunc("GET /privacy", func(w http.ResponseWriter, r *http.Request) {
		s.render(w, r, http.StatusOK, "privacy", "Privacy", nil)
	})
	mux.HandleFunc("GET /p/{id}/report", s.reportForm(false))
	mux.HandleFunc("POST /p/{id}/report", s.reportSubmit(false))
	mux.HandleFunc("GET /p/{id}/claim", s.reportForm(true))
	mux.HandleFunc("POST /p/{id}/claim", s.reportSubmit(true))
	mux.HandleFunc("POST /staff/reports/{id}", s.staff(s.closeReport))
	mux.HandleFunc("POST /p/{id}/state", s.staff(s.setProjectState))
	mux.HandleFunc("POST /account/terms", s.publisher(s.acceptTerms))
	mux.HandleFunc("POST /hooks/github/{id}", s.limited(s.githubHook))
	mux.HandleFunc("POST /hooks/forge", s.limited(s.forgeHook))
	mux.HandleFunc("POST /forge/builds/{id}/actions", s.limited(s.exchangeActions))
	mux.HandleFunc("GET /forge/builds/{id}/source", s.limited(s.buildSource))
	mux.HandleFunc("POST /forge/builds/{id}/result", s.limited(s.buildResult))
	mux.HandleFunc("GET /staff/audit", s.staff(s.auditLog))

	mux.HandleFunc("GET /app/{name}", s.limited(s.appFile))
	mux.HandleFunc("GET /runtimes/{service}/{target}/{name}", s.limited(s.runtimeFile))
	mux.HandleFunc("GET /get", s.getApp)
	mux.HandleFunc("GET /release-notes", s.releaseNotes)

	mux.HandleFunc("GET /api/v1/key", s.limited(s.apiKey))
	mux.HandleFunc("GET /api/v1/projects", s.limited(s.apiProjects))
	mux.HandleFunc("GET /api/v1/projects/{id}", s.limited(s.apiProject))
	mux.HandleFunc("GET /api/v1/projects/{id}/releases", s.limited(s.apiReleases))
	mux.HandleFunc("POST /api/v1/projects/{id}/releases", s.limited(s.apiUpload))
	mux.HandleFunc("GET /api/v1/projects/{id}/releases/{version}", s.limited(s.apiRelease))
	mux.HandleFunc("POST /api/v1/fingerprints", s.limited(s.apiFingerprints))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.notFound(w, r) })

	return s.securityHeaders(s.withViewer(mux))
}

// --- Middleware -----------------------------------------------------------------

type ctxKey int

const (
	viewerKey ctxKey = iota
	pendingKey
)

// viewer is the signed-in user, if any.
type viewer struct {
	User      catalog.User
	Roles     []catalog.Role
	Staff     bool
	Admin     bool
	Publisher bool // may create projects and upload: staff always, anyone with 2-step verification when uploads are open
	TokenHash string
	Pending   bool // waits for a 2-step code: put under pendingKey, never viewerKey
}

func viewerFrom(r *http.Request) *viewer {
	v, _ := r.Context().Value(viewerKey).(*viewer)
	return v
}

func (s *Server) withViewer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := s.readCookie(r, sessionCookie); err == nil && c.Value != "" {
			if v := s.loadViewer(r.Context(), auth.HashToken(c.Value)); v != nil {
				key := viewerKey
				if nameless(w, r, v) {
					return
				}
				if v.Pending {
					key = pendingKey
				}
				r = r.WithContext(context.WithValue(r.Context(), key, v))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loadViewer(ctx context.Context, hash string) *viewer {
	se, err := s.store.Session(ctx, hash, s.now())
	if err != nil {
		return nil
	}
	u, err := s.store.User(ctx, se.UserID)
	if err != nil || u.Banned {
		return nil
	}
	roles, err := s.store.Roles(ctx, u.ID)
	if err != nil {
		return nil
	}
	return &viewer{User: u, Roles: roles, Staff: catalog.IsStaff(roles), Admin: catalog.HasRole(roles, catalog.RoleAdmin), Publisher: catalog.IsStaff(roles) || s.cfg.OpenUploads, TokenHash: hash, Pending: se.Pending}
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// staff wraps a handler that only moderators and administrators may use, and
// only with 2-step verification turned on (publishing requires it, spec 3.1).
func (s *Server) staff(h http.HandlerFunc) http.HandlerFunc {
	return s.gate(func(v *viewer) bool { return v.Staff }, "Staff only", "Only DRED staff (the dred.moderate or dred.admin role) can do this.", h)
}

// publisher guards the pages that create projects and releases: staff always,
// and every account while uploads are open. Both need 2-step verification.
func (s *Server) publisher(h http.HandlerFunc) http.HandlerFunc {
	return s.gate(func(v *viewer) bool { return v.Publisher }, "Uploads are closed", "Only DRED staff can create projects and upload while uploads are closed.", h)
}

func (s *Server) gate(allow func(*viewer) bool, heading, msg string, h http.HandlerFunc) http.HandlerFunc {
	verified := s.verified(h)
	return func(w http.ResponseWriter, r *http.Request) {
		if v := viewerFrom(r); v != nil && !allow(v) {
			s.errorPage(w, r, http.StatusForbidden, heading, msg)
			return
		}
		verified(w, r)
	}
}

// verified requires sign-in and two-step verification. Withdrawal checks project
// ownership in the handler so owners can pull a bad release even with uploads closed.
func (s *Server) verified(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := viewerFrom(r)
		if v == nil {
			http.Redirect(w, r, "/signin?return="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		on, err := s.twoStepOn(r.Context(), v.User.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if !on {
			s.needTwoStep(w, r)
			return
		}
		h(w, r)
	}
}

// limited applies the per-address rate limit of the open API and downloads.
func (s *Server) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.apiLimit.Allow(s.clientAddr(r)) {
			w.Header().Set("Retry-After", "30")
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSONError(w, http.StatusTooManyRequests, "rate limited: slow down")
			} else {
				http.Error(w, "rate limited: slow down", http.StatusTooManyRequests)
			}
			return
		}
		h(w, r)
	}
}

func cacheFor(d time.Duration, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(d.Seconds())))
		h.ServeHTTP(w, r)
	})
}

// clientAddr is the caller's address: the connection's, or the first hop
// the front proxy recorded when trust_proxy is set.
func (s *Server) clientAddr(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// --- Cookies and CSRF ------------------------------------------------------------

// cookieName is the name a cookie is set and read under. Over https every
// DRED cookie takes the __Host- prefix: browsers then insist on Secure,
// Path=/ and no Domain, and refuse to let another host (the forge at
// git.<DRED host> included) set or overwrite it, so a subdomain cannot plant a
// session or a CSRF token (cookie tossing, spec 5). Plain http, a local trial
// with an http base_url, keeps the bare names, which browsers would not store
// with the prefix.
func (s *Server) cookieName(base string) string {
	if s.cfg.SecureCookies() {
		return "__Host-" + base
	}
	return base
}

// readCookie reads a cookie set by setCookie; a bare-named one tossed in by a
// subdomain is not read over https.
func (s *Server) readCookie(r *http.Request, base string) (*http.Cookie, error) {
	return r.Cookie(s.cookieName(base))
}

func (s *Server) setCookie(w http.ResponseWriter, base, value, path string, maxAge int, site http.SameSite) {
	if s.cfg.SecureCookies() {
		path = "/" // the __Host- prefix requires it
	}
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(base), Value: value, Path: path, MaxAge: maxAge, HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: site})
}

// csrfToken returns the double-submit token for forms, setting the cookie if
// the browser has none yet.
func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := s.readCookie(r, csrfCookie); err == nil && len(c.Value) >= 32 {
		return c.Value
	}
	t := auth.RandomToken(32)
	s.setCookie(w, csrfCookie, t, "/", 0, http.SameSiteStrictMode)
	return t
}

// checkPost refuses a form post that does not carry the CSRF token or that
// comes from another origin. The form must already be parsed.
func (s *Server) checkPost(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && o != s.cfg.BaseURL {
		return false
	}
	c, err := s.readCookie(r, csrfCookie)
	if err != nil || len(c.Value) < 32 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostFormValue("csrf"))) == 1
}

// --- Rendering -----------------------------------------------------------------

type page struct {
	PendingReviews int
	Site           string
	Title          string
	Viewer         *viewer
	CSRF           string
	Query          string
	Bezgelor       bool
	ForgeURL       string // DRED's forge, when there is one
	Open           bool   // uploads are open to every account with 2-step verification
	Providers      []auth.Provider
	App            bool // this DRED offers the desktop app
	D              any
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	t, ok := s.pages[name]
	if !ok {
		panic("no template " + name)
	}
	p := page{Site: s.cfg.SiteName, Title: title, Viewer: viewerFrom(r), CSRF: s.csrfToken(w, r), Query: r.URL.Query().Get("q"),
		Bezgelor: s.cfg.Bezgelor.Enabled, ForgeURL: s.cfg.Forge.URL, Open: s.cfg.OpenUploads, Providers: s.providers, D: data}
	_, files := s.appDownloads()
	p.App = len(files) > 0
	if p.Viewer != nil && p.Viewer.Staff {
		n, err := s.store.PendingReviews(r.Context())
		if err != nil {
			s.log.Error("count pending reviews", "err", err)
		}
		p.PendingReviews = n
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if name == "queue" || name == "sync" {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.WriteHeader(status)
	if err := t.ExecuteTemplate(w, "layout", p); err != nil {
		s.log.Error("render", "template", name, "err", err)
	}
}

type errorData struct{ Heading, Message string }

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, heading, msg string) {
	s.render(w, r, status, "error", heading, errorData{heading, msg})
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.errorPage(w, r, http.StatusNotFound, "Not found", "Nothing is filed under this address.")
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "err", err)
	s.errorPage(w, r, http.StatusInternalServerError, "Something broke", "The server failed to answer. It has been logged.")
}

func (s *Server) audit(r *http.Request, actor int64, action, target, detail string) {
	if err := s.store.Audit(r.Context(), catalog.AuditEntry{At: s.now(), ActorID: actor, Action: action, Target: target, Detail: detail, Addr: s.clientAddr(r)}); err != nil {
		s.log.Error("audit write failed", "action", action, "err", err)
	}
}

// --- Small helpers ---------------------------------------------------------------

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func humanCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.FormatInt(n, 10)
}

func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

func initial(s string) string {
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// safeReturn keeps only a local path, refusing open redirects.
func safeReturn(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") || strings.ContainsAny(p, "\r\n") {
		return "/"
	}
	return p
}

// assetsVersion names the current stylesheet, so a visitor's cached copy of an
// older one is never paired with newer pages.
var assetsVersion = sync.OnceValue(func() string {
	b, _ := staticFS.ReadFile("static/dred.css")
	return fmt.Sprintf("%x", sha256.Sum256(b))[:10]
})
