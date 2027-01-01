package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/tickets"
)

const (
	githubStatusEvery  = 2 * time.Second // 30/min per user (Q2)
	githubStatusBurst  = 30
	githubConnectEvery = 6 * time.Second // 10/min per user
	githubConnectBurst = 10
	// githubConnectTimeout bounds all GitHub calls of one connect, below the
	// server's 30 s WriteTimeout.
	githubConnectTimeout = 20 * time.Second
	maxOAuthCodeLen      = 512 // GitHub's codes have 20 characters
)

// GitHub is the GitHub App as the API uses it (Plan 5).
type GitHub struct {
	App          *github.App
	Slug         string // in the install URL
	ClientID     string
	ClientSecret string `json:"-"`
	StateKey     []byte `json:"-"` // signs the OAuth state, 32 bytes or more
	// States holds the one-time nonces of the OAuth state (value: the user
	// id). Never the stream ticket store (Q2).
	States Tickets
}

// Format and LogValue keep the secrets out of fmt and logs.
func (g GitHub) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "api.GitHub("+g.Slug+")") }
func (g GitHub) LogValue() slog.Value       { return slog.StringValue(g.Slug) }

// needsGitHub answers 404 while the integration is off.
func (s *Server) needsGitHub(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.GitHub == nil {
			writeError(w, http.StatusNotFound, "github_not_configured")
			return
		}
		next(w, r)
	}
}

type githubInstallation struct {
	InstallationID int64  `json:"installationId"`
	AccountLogin   string `json:"accountLogin"`
	AccountType    string `json:"accountType"`
	Suspended      bool   `json:"suspended"`
	LinkedByLogin  string `json:"linkedByLogin"`
	ManageURL      string `json:"manageUrl"`
}

type githubStatusBody struct {
	Configured    bool                 `json:"configured"`
	InstallURL    string               `json:"installUrl"`
	AuthorizeURL  string               `json:"authorizeUrl"`
	Installations []githubInstallation `json:"installations"`
}

// manageURL is GitHub's page for changing or uninstalling an installation.
func manageURL(i store.GithubInstallation) string {
	id := strconv.FormatInt(i.InstallationID, 10)
	if i.AccountType == "Organization" {
		return "https://github.com/organizations/" + url.PathEscape(i.AccountLogin) + "/settings/installations/" + id
	}
	return "https://github.com/settings/installations/" + id
}

// githubStatus is GET /github/status: the caller's installations and the two
// links that start a connect. Every call mints a fresh one-time state, which
// both links carry; authorizeUrl is for an install that began on GitHub and
// so came back without a state (Q4).
func (s *Server) githubStatus(w http.ResponseWriter, r *http.Request) {
	ctx, uid := r.Context(), userID(r)
	rows, err := s.Store.ListInstallationsForUser(ctx, uid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	nonce, err := s.GitHub.States.Issue(ctx, uid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	state := github.NewState(s.GitHub.StateKey, uid, nonce, time.Now())
	out := githubStatusBody{
		Configured: true,
		InstallURL: "https://github.com/apps/" + s.GitHub.Slug + "/installations/new?" + url.Values{"state": {state}}.Encode(),
		// No redirect_uri: GitHub then uses the App's registered callback.
		AuthorizeURL:  "https://github.com/login/oauth/authorize?" + url.Values{"client_id": {s.GitHub.ClientID}, "state": {state}}.Encode(),
		Installations: make([]githubInstallation, 0, len(rows)),
	}
	for _, i := range rows {
		out.Installations = append(out.Installations, githubInstallation{
			InstallationID: i.InstallationID, AccountLogin: i.AccountLogin, AccountType: i.AccountType,
			Suspended: i.SuspendedAt != nil, LinkedByLogin: i.LinkedByLogin, ManageURL: manageURL(i),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// redeemGitHubState reports whether state was issued to the caller and is
// unused, and uses it up. A state of another user is refused before its
// nonce is touched.
func (s *Server) redeemGitHubState(ctx context.Context, uid, state string) (bool, error) {
	owner, nonce, err := github.ParseState(s.GitHub.StateKey, state, time.Now())
	if err != nil || owner != uid {
		return false, nil
	}
	bound, err := s.GitHub.States.Redeem(ctx, nonce)
	if errors.Is(err, tickets.ErrInvalid) {
		return false, nil
	}
	return err == nil && bound == uid, err
}

// connectGitHub is POST /github/installations {code, state, installationId?},
// sent by the callback page. It proves with the code that the caller's GitHub
// user can access the installation, then links it; without installationId it
// links every installation of this App that user can access (Q4). The user
// token lives in this handler only (CTO-2). GitHub is read first, so its
// failure links nothing.
func (s *Server) connectGitHub(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code           string `json:"code"`
		State          string `json:"state"`
		InstallationID *int64 `json:"installationId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if body.State == "" {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return
	}
	// Checked before the state is used up.
	if body.Code == "" || len(body.Code) > maxOAuthCodeLen || body.InstallationID != nil && *body.InstallationID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx, uid := r.Context(), userID(r)
	ok, err := s.redeemGitHubState(ctx, uid, body.State)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return
	}

	ghCtx, cancel := context.WithTimeout(ctx, githubConnectTimeout)
	defer cancel()
	links, err := s.visibleInstallations(ghCtx, body.Code, body.InstallationID)
	if errors.Is(err, errInstallationForbidden) {
		writeError(w, http.StatusForbidden, "github_installation_forbidden")
		return
	}
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	taken := false
	for _, l := range links {
		err := s.linkInstallation(ctx, uid, l)
		switch {
		case errors.Is(err, store.ErrInstallationLinked):
			taken = true // the others are still linked
		case errors.Is(err, store.ErrNoSuchUser):
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		case err != nil:
			s.internalError(w, r, err)
			return
		default:
			s.Log.Info("github installation linked", "userId", uid, "installationId", l.row.InstallationID, "requestId", requestID(r))
		}
	}
	if taken {
		writeError(w, http.StatusConflict, "github_installation_linked")
		return
	}
	s.githubStatus(w, r)
}

var errInstallationForbidden = errors.New("installation not visible to the github user")

type installationLink struct {
	row       store.GithubInstallation
	suspended bool
}

// visibleInstallations exchanges the code and reads the installations of this
// App its GitHub user can access: only the wanted one when it is set.
func (s *Server) visibleInstallations(ctx context.Context, code string, wanted *int64) ([]installationLink, error) {
	gh := s.GitHub
	tok, err := gh.App.ExchangeCode(ctx, gh.ClientID, gh.ClientSecret, code)
	if err != nil {
		return nil, err
	}
	ghUserID, login, err := gh.App.User(ctx, tok)
	if err != nil {
		return nil, err
	}
	ids, err := gh.App.UserInstallations(ctx, tok)
	if err != nil {
		return nil, err
	}
	if wanted != nil {
		if !slices.Contains(ids, *wanted) {
			return nil, errInstallationForbidden
		}
		ids = []int64{*wanted}
	}
	links := make([]installationLink, 0, len(ids))
	for _, id := range ids {
		info, err := gh.App.Installation(ctx, id)
		if wanted == nil && errors.Is(err, github.ErrAccessRevoked) {
			continue // uninstalled since it was listed
		}
		if err != nil {
			return nil, err
		}
		links = append(links, installationLink{suspended: info.Suspended, row: store.GithubInstallation{
			InstallationID: id, AccountLogin: info.AccountLogin, AccountType: info.AccountType,
			LinkedByGithubUserID: ghUserID, LinkedByLogin: login,
		}})
	}
	return links, nil
}

// linkInstallation links l to the user. LinkInstallation clears suspendedAt,
// so a suspended installation is marked again in the same transaction.
func (s *Server) linkInstallation(ctx context.Context, uid string, l installationLink) error {
	return s.Store.InTx(ctx, func(tx *store.Store) error {
		if err := tx.LinkInstallation(ctx, uid, l.row); err != nil || !l.suspended {
			return err
		}
		return tx.MarkInstallation(ctx, l.row.InstallationID, store.InstallationSuspended)
	})
}

// disconnectGitHub is DELETE /github/installations/{installationId}: the
// installation is unlinked here and stays installed on GitHub until the user
// removes it there (manageUrl).
func (s *Server) disconnectGitHub(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("installationId")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err == nil && id > 0 && strconv.FormatInt(id, 10) == raw {
		err = s.Store.UnlinkInstallation(r.Context(), userID(r), id)
	} else {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "github_installation_not_found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("github installation unlinked", "userId", userID(r), "installationId", id, "requestId", requestID(r))
	w.WriteHeader(http.StatusNoContent)
}

// githubError answers a failed GitHub call. Errors of internal/github name
// the call and the status only, so they can be logged. Whatever is neither
// the user's doing nor an outage is this server's setup (ErrAppAuth, a wrong
// client secret, ErrUserTokenNoExpiry) or an answer it does not understand:
// 503 for the user and an ERROR for the operator (T2-2).
func (s *Server) githubError(w http.ResponseWriter, r *http.Request, err error) {
	var oe *github.OAuthError
	if errors.As(err, &oe) {
		switch oe.Code {
		case "bad_verification_code": // used, expired or made up
			writeError(w, http.StatusBadRequest, "github_code_invalid")
			return
		case "unverified_user_email":
			writeError(w, http.StatusBadRequest, "github_email_unverified")
			return
		}
	}
	if errors.Is(err, github.ErrAccessRevoked) {
		writeError(w, http.StatusConflict, "github_access_revoked")
		return
	}
	level := slog.LevelError
	if errors.Is(err, github.ErrUnavailable) || errors.Is(err, context.Canceled) {
		level = slog.LevelWarn
	}
	s.Log.Log(r.Context(), level, "github call failed", "path", r.URL.Path, "requestId", requestID(r), "err", err)
	var ue *github.UnavailableError
	if errors.As(err, &ue) && ue.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(ue.RetryAfter.Seconds())))))
	}
	writeError(w, http.StatusServiceUnavailable, "github_unavailable")
}
