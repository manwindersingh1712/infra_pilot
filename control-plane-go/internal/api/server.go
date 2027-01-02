// Package api is the HTTP API used by cp-ui. Every route except health, auth
// and the ticket-authenticated log stream requires a JWT and checks the caller's
// role on what it names (routeRoles).
package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"golang.org/x/time/rate"

	"infrapilot/internal/auth"
	"infrapilot/internal/logs"
	"infrapilot/internal/metrics"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
)

type Pinger interface {
	Ping(ctx context.Context) error
}

// LiveLogs is implemented by *logs.Redis.
type LiveLogs interface {
	Subscribe(ctx context.Context, deploymentID string) (<-chan logs.Entry, func(), error)
}

// Tickets is implemented by *tickets.Store.
type Tickets interface {
	Issue(ctx context.Context, value string) (string, error)
	Redeem(ctx context.Context, ticket string) (string, error)
}

type Deps struct {
	Store          *store.Store
	Redis          Pinger
	Signer         *auth.Signer
	Secrets        *secrets.Box
	Logs           *logs.Aggregator
	Live           LiveLogs
	Tickets        Tickets
	Metrics        *metrics.API
	Log            *slog.Logger
	CORSOrigins    []string
	TrustedProxies []netip.Prefix // TRUSTED_PROXIES; see requestClientKey
	DevLogin       bool           // register POST /dev/login (development only; unset APP_ENV means production)
	AuthBurst      int            // burst of the register/login limiter (10/min); 0 means 5
	RefreshBurst   int            // burst of the refresh/logout limiter (60/min); 0 means 20
	Stream         StreamConfig
	// BuildLogsFull (APP_ENV=development) serves every build log line.
	// Otherwise only build lines starting "[info] ", "[hint] " or "[error] "
	// are served, in getLogs and the SSE stream (Plan 4 Task 7 ruling 3,
	// SEC-4): defence in depth in front of the worker's summary mode. Lifted
	// with the worker gate (FS-6).
	BuildLogsFull bool
	// ExposeManagedPorts (EXPOSE_MANAGED_PORTS, development only): the
	// Connect route also returns the managed database's 127.0.0.1 URL.
	ExposeManagedPorts bool
	// RegistryHost (REGISTRY_HOST) is the internal registry holding every
	// tenant's built images: an image service may never name its host
	// (Plan 4 P2-7, SEC-5; imageref.Check).
	RegistryHost string
	// GitHub is the GitHub App integration (Plan 5); nil means off, and every
	// /github route answers 404 github_not_configured.
	GitHub *GitHub
}

type Server struct {
	Deps
	authLimit    *ipLimiter // register, login
	refreshLimit *ipLimiter // refresh, logout
	streamLimit  *ipLimiter // stream-ticket, stream (its own bucket, see routes)
	logsLimit    *ipLimiter // GET /logs/deployments/{id} (its own bucket, see routes)
	detectLimit  *ipLimiter // POST /services/{id}/detect, keyed by user (Plan 4 Task 11)
	// Plan 5 Task 3. GET /github/status (each call mints a state) is keyed by
	// user; POST /github/installations has a bucket per address and one per user.
	githubStatusLimit  *ipLimiter
	githubConnectLimit *ipLimiter
	githubUserLimit    *ipLimiter
	githubSignInLimit  *ipLimiter // POST /auth/github/*, per address; not the login bucket
	// Plan 5 Task 4, keyed by user: the two picker lists together, and the
	// creates and links that read from GitHub.
	githubListLimit *ipLimiter
	githubLinkLimit *ipLimiter
	// POST /workspaces, keyed by user; the two invite routes, per address.
	workspaceLimit *ipLimiter
	// POST /workspaces/{id}/invites, per user.
	makeInviteLimit *ipLimiter
	inviteLimit     *ipLimiter
	githubTokens    *githubCache // tokens and lists; nil while GitHub is off
	// POST /webhooks/github (Plan 5 Task 6): webhookLimit counts bad
	// signatures only. The two logs are written at most once a minute.
	webhookLimit   *ipLimiter
	webhookSlots   *bodySlots
	webhookBadLog  *rate.Sometimes
	webhookBusyLog *rate.Sometimes
	streams        *streamSlots
}

// newServer builds the Server with its two rate limiters (defaults applied).
func newServer(d Deps) *Server {
	strict, refresh := d.AuthBurst, d.RefreshBurst
	if strict <= 0 {
		strict = defaultStrictBurst
	}
	if refresh <= 0 {
		refresh = defaultRefreshBurst
	}
	streamBurst := d.Stream.Burst
	if streamBurst <= 0 {
		streamBurst = defaultStreamBurst
	}
	lim := func(burst int, every time.Duration) *ipLimiter {
		l := newIPLimiter(burst, every)
		l.trusted = d.TrustedProxies
		return l
	}
	var tokens *githubCache
	if d.GitHub != nil {
		tokens = newGithubCache(d.GitHub.App)
	}
	return &Server{Deps: d,
		authLimit:          lim(strict, strictEvery),
		refreshLimit:       lim(refresh, refreshEvery),
		streamLimit:        lim(streamBurst, streamEvery),
		logsLimit:          lim(logsBurst, logsEvery),
		detectLimit:        newIPLimiter(detectBurst, detectEvery),
		githubStatusLimit:  newIPLimiter(githubStatusBurst, githubStatusEvery),
		githubConnectLimit: lim(defaultStrictBurst, strictEvery), // the login routes' numbers, not their bucket (T3-3)
		githubUserLimit:    newIPLimiter(githubConnectBurst, githubConnectEvery),
		githubSignInLimit:  lim(githubSignInBurst, strictEvery),
		githubListLimit:    newIPLimiter(githubListBurst, githubListEvery),
		githubLinkLimit:    newIPLimiter(githubLinkBurst, githubLinkEvery),
		workspaceLimit:     newIPLimiter(workspaceBurst, workspaceEvery),
		makeInviteLimit:    newIPLimiter(makeInviteBurst, makeInviteEvery),
		inviteLimit:        lim(inviteBurst, strictEvery),
		githubTokens:       tokens,
		webhookLimit:       lim(webhookBadBurst, webhookBadEvery),
		webhookSlots:       newBodySlots(webhookSlots, webhookAddrSlots, webhookSlotWait, webhookReadTime),
		webhookBadLog:      &rate.Sometimes{Interval: time.Minute},
		webhookBusyLog:     &rate.Sometimes{Interval: time.Minute},
		streams:            newStreamSlots(d.Stream)}
}

func NewHandler(d Deps) http.Handler {
	_, h := buildHandler(d)
	return h
}

// buildHandler is NewHandler that also returns the Server (tests inspect it).
func buildHandler(d Deps) (*Server, http.Handler) {
	s := newServer(d)
	mux := http.NewServeMux()
	s.routes(mux)
	return s, withSecurityHeaders(withRequestID(withCORS(d.CORSOrigins, s.withRecover(jsonErrors(mux)))))
}

// router is the part of *http.ServeMux that routes() uses; the route-walk test
// substitutes a recorder to enumerate every registered pattern.
type router interface {
	Handle(pattern string, h http.Handler)
	HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request))
}

// routes registers every endpoint. s.private requires a JWT. Each endpoint
// class has its own per-IP bucket: authLimit for register and login,
// refreshLimit for refresh and logout, so a login burst cannot block token
// refresh behind one shared address.
func (s *Server) routes(mux router) {
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)

	strict := func(h http.HandlerFunc) http.Handler { return s.authLimit.wrap(h) }
	refresh := func(h http.HandlerFunc) http.Handler { return s.refreshLimit.wrap(h) }
	mux.Handle("POST /auth/register", strict(s.register))
	mux.Handle("POST /auth/login", strict(s.login))
	mux.Handle("POST /auth/refresh", refresh(s.refresh))
	mux.Handle("POST /auth/logout", refresh(s.logout))
	// Sign in with GitHub.
	mux.HandleFunc("GET /auth/methods", s.authMethods)
	mux.Handle("POST /auth/github/start", s.githubSignInLimit.wrap(s.needsGitHub(s.startGitHubSignIn)))
	mux.Handle("POST /auth/github/finish", s.githubSignInLimit.wrap(s.needsGitHub(s.finishGitHubSignIn)))
	mux.Handle("POST /auth/github/create", s.githubSignInLimit.wrap(s.needsGitHub(s.createGitHubAccount)))
	if s.DevLogin {
		mux.HandleFunc("POST /dev/login", devHostOnly(s.devLogin))
	}

	mux.Handle("GET /workspaces", s.private(s.listWorkspaces))
	mux.Handle("POST /workspaces", s.private(userLimited(s.workspaceLimit, s.createWorkspace)))
	mux.Handle("PATCH /workspaces/{id}", s.private(s.renameWorkspace))
	mux.Handle("DELETE /workspaces/{id}", s.private(s.deleteWorkspace))
	mux.Handle("GET /workspaces/{id}/members", s.private(s.listMembers))
	mux.Handle("PATCH /workspaces/{id}/members/{userId}", s.private(s.setMemberRole))
	mux.Handle("DELETE /workspaces/{id}/members/{userId}", s.private(s.removeMember))
	mux.Handle("GET /workspaces/{id}/access", s.private(s.workspaceAccess))
	mux.Handle("PUT /workspaces/{id}/members/{userId}/grants", s.private(s.setGrant))
	mux.Handle("DELETE /workspaces/{id}/members/{userId}/grants/{grantId}", s.private(s.removeGrant))
	mux.Handle("GET /projects/{id}/access", s.private(s.projectAccess))
	mux.Handle("GET /services/{id}/access", s.private(s.serviceAccess))
	mux.Handle("GET /deployments/{id}/access", s.private(s.deploymentAccess))
	mux.Handle("GET /workspaces/{id}/invites", s.private(s.listInvites))
	mux.Handle("POST /workspaces/{id}/invites", s.private(userLimited(s.makeInviteLimit, s.createInvite)))
	mux.Handle("DELETE /workspaces/{id}/invites/{inviteId}", s.private(s.revokeInvite))
	mux.Handle("POST /invites/preview", s.inviteLimit.wrap(s.private(s.previewInvite)))
	mux.Handle("POST /invites/accept", s.inviteLimit.wrap(s.private(s.acceptInvite)))

	mux.Handle("POST /projects", s.private(s.createProject))
	mux.Handle("GET /projects", s.private(s.listProjects))
	mux.Handle("GET /projects/{id}", s.private(s.getProject))
	// Plan 4 P2-6: shared variables and the names references can use.
	mux.Handle("GET /projects/{id}/variables", s.private(s.getProjectVariables))
	mux.Handle("POST /projects/{id}/variables", s.private(s.setProjectVariable))
	mux.Handle("DELETE /projects/{id}/variables/{key}", s.private(s.deleteProjectVariable))
	mux.Handle("GET /projects/{id}/references", s.private(s.getProjectReferences))

	mux.Handle("POST /services", s.private(s.createService))
	mux.Handle("GET /services", s.private(s.listServices))
	mux.Handle("GET /services/{id}", s.private(s.getService))      // P2-7
	mux.Handle("PATCH /services/{id}", s.private(s.renameService)) // P2-1
	mux.Handle("DELETE /services/{id}", s.private(s.deleteService))
	mux.Handle("POST /services/{id}/deploy", s.private(s.deployService))
	mux.Handle("GET /services/{id}/env", s.private(s.getServiceEnv))
	mux.Handle("POST /services/{id}/env", s.private(s.setServiceEnv))
	mux.Handle("DELETE /services/{id}/env/{key}", s.private(s.deleteServiceEnv))
	mux.Handle("GET /services/{id}/connect", s.private(s.getServiceConnect)) // Plan 4 P2-5
	// Plan 4 Task 11: settings and the detect preview. The detect POST may
	// start a clone and `railpack prepare` on the worker, so it has its own
	// per-user bucket (6/min).
	mux.Handle("PATCH /services/{id}/settings", s.private(s.updateSettings))
	mux.Handle("POST /services/{id}/detect", s.private(userLimited(s.detectLimit, s.startDetect)))
	mux.Handle("GET /services/{id}/detect/{runId}", s.private(s.getDetect))
	mux.Handle("POST /services/{id}/convert", s.private(s.convertService)) // Plan 4 Task 13

	mux.Handle("GET /projects/{id}/canvas", s.private(s.getCanvas))
	mux.Handle("PUT /projects/{id}/canvas", s.private(s.updateCanvas))
	mux.Handle("POST /projects/{id}/canvas/auto-layout", s.private(s.autoLayout))
	mux.Handle("POST /services/{id}/position", s.private(s.updatePosition))
	mux.Handle("POST /services/connections", s.private(s.createConnection))
	mux.Handle("DELETE /services/connections/{id}", s.private(s.deleteConnection))

	// Plan 5: connect GitHub. The POST has its own per-address bucket, so
	// retries never block a login (T3-3), and a per-user one.
	mux.Handle("GET /github/status", s.private(s.needsGitHub(userLimited(s.githubStatusLimit, s.githubStatus))))
	mux.Handle("POST /github/installations", s.githubConnectLimit.wrap(s.private(s.needsGitHub(userLimited(s.githubUserLimit, s.connectGitHub)))))
	mux.Handle("DELETE /github/installations/{installationId}", s.private(s.needsGitHub(s.disconnectGitHub)))

	mux.Handle("POST /github/signin/start", s.private(s.needsGitHub(userLimited(s.githubUserLimit, s.startGitHubSignInLink))))
	mux.Handle("POST /github/signin", s.private(s.needsGitHub(userLimited(s.githubUserLimit, s.linkGitHubSignIn))))
	mux.Handle("DELETE /github/signin", s.private(s.needsGitHub(s.unlinkGitHubSignIn)))

	mux.Handle("GET /github/repos", s.private(s.needsGitHub(userLimited(s.githubListLimit, s.listGithubRepos))))
	mux.Handle("GET /github/repos/{repoId}/branches", s.private(s.needsGitHub(userLimited(s.githubListLimit, s.listGithubBranches))))

	// Plan 5 Task 6: no Bearer token, GitHub signs the body. The handler
	// limits bad signatures itself: a signed push is never refused for them.
	mux.HandleFunc("POST /webhooks/github", s.needsGitHub(s.githubWebhook))

	mux.Handle("GET /deployments", s.private(s.listDeployments))
	mux.Handle("GET /deployments/{id}", s.private(s.getDeployment))

	// Log history. Rate-limit bucket: logsLimit, one per client address
	// (Plan 4 Task 7 SEC-R2-1: a ?sources= query scans Redis pages, bounded,
	// and a client must not run many at once).
	mux.Handle("GET /logs/deployments/{id}", s.logsLimit.wrap(s.private(s.getLogs)))
	mux.Handle("GET /logs/health", s.private(s.logsHealth))

	// Log stream tickets. Rate-limit bucket: streamLimit, one per client
	// address, separate from the auth buckets so a log viewer reconnecting in a
	// loop cannot lock a user out of login or refresh, and not shared with
	// refresh because a ticket is requested on every stream (re)connect.
	stream := func(h http.HandlerFunc) http.Handler { return s.streamLimit.wrap(h) }
	mux.Handle("POST /logs/deployments/{id}/stream-ticket", stream(s.private(s.streamTicket).ServeHTTP))
	// The stream authenticates with the ticket, not a Bearer token. The limiter
	// runs first, so a request over the limit does not consume the ticket.
	mux.Handle("GET /logs/deployments/{id}/stream", stream(s.streamLogs))
}

// withSecurityHeaders marks every response (including preflights and errors)
// as non-sniffable and uncacheable by shared caches.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// statusCapture records what a handler would write, discarding the body.
type statusCapture struct {
	h      http.Header
	status int
}

func (c *statusCapture) Header() http.Header         { return c.h }
func (c *statusCapture) WriteHeader(code int)        { c.status = code }
func (c *statusCapture) Write(b []byte) (int, error) { return len(b), nil }

// jsonErrors answers the mux's own 404 and 405 with the API's JSON error shape
// (keeping the Allow header). Matched routes go through mux.ServeHTTP so
// r.Pattern is set for metrics.
func jsonErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern == "" {
			c := &statusCapture{h: http.Header{}, status: http.StatusOK}
			h.ServeHTTP(c, r)
			switch c.status {
			case http.StatusNotFound:
				writeError(w, http.StatusNotFound, "not_found")
				return
			case http.StatusMethodNotAllowed:
				if allow := c.h.Get("Allow"); allow != "" {
					w.Header().Set("Allow", allow)
				}
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// NewHTTPServer builds the API http.Server. WriteTimeout covers ordinary
// routes; the log stream extends its own write deadline per write, so it
// outlives WriteTimeout (TestStreamOutlivesServerWriteTimeout).
func NewHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		WriteTimeout:      30 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}
