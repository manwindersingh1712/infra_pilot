package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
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
	// WebhookSecret verifies POST /webhooks/github; empty verifies nothing.
	WebhookSecret []byte `json:"-"`
	// States holds the one-time nonces of the OAuth state (value: the user
	// id). Never the stream ticket store (Q2).
	States Tickets

	connectTimeout time.Duration // 0 means githubConnectTimeout; tests shorten it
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
	// SignInLogin is the GitHub account the user signs in with, null when off.
	SignInLogin *string `json:"signInLogin"`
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
	out, err := s.newGitHubStatus(r.Context(), userID(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) newGitHubStatus(ctx context.Context, uid string) (githubStatusBody, error) {
	rows, err := s.Store.ListInstallationsForUser(ctx, uid)
	if err != nil {
		return githubStatusBody{}, err
	}
	signIn, err := s.Store.GithubSignIn(ctx, uid)
	if err != nil {
		return githubStatusBody{}, err
	}
	nonce, err := s.GitHub.States.Issue(ctx, uid)
	if err != nil {
		return githubStatusBody{}, err
	}
	state := github.NewState(s.GitHub.StateKey, uid, nonce, time.Now())
	out := githubStatusBody{
		Configured: true,
		InstallURL: "https://github.com/apps/" + s.GitHub.Slug + "/installations/new?" + url.Values{"state": {state}}.Encode(),
		// No redirect_uri: GitHub then uses the App's registered callback.
		AuthorizeURL:  s.GitHub.authorizeURL(state, nil),
		SignInLogin:   signIn,
		Installations: make([]githubInstallation, 0, len(rows)),
	}
	for _, i := range rows {
		out.Installations = append(out.Installations, githubInstallation{
			InstallationID: i.InstallationID, AccountLogin: i.AccountLogin, AccountType: i.AccountType,
			Suspended: i.SuspendedAt != nil, LinkedByLogin: i.LinkedByLogin, ManageURL: manageURL(i),
		})
	}
	return out, nil
}

func (g *GitHub) authorizeURL(state string, more url.Values) string {
	q := url.Values{"client_id": {g.ClientID}, "state": {state}}
	maps.Copy(q, more)
	return "https://github.com/login/oauth/authorize?" + q.Encode()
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

// connectBody is the answer of a connect: the status after it and what it did
// with each installation (T3-6).
type connectBody struct {
	githubStatusBody
	Linked  []int64               `json:"linked"`
	Skipped []skippedInstallation `json:"skipped"`
}

type skippedInstallation struct {
	InstallationID int64  `json:"installationId"`
	AccountLogin   string `json:"accountLogin"`
	Reason         string `json:"reason"`
}

// Why a connect without installationId did not link an installation.
const (
	skipLinkedElsewhere = "linked_elsewhere"    // another Infra Pilot user holds it
	skipDisconnected    = "disconnected"        // this user removed it; naming its id restores it
	skipNotOwner        = "not_account_owner"   // someone else's personal account
	skipUnsupported     = "unsupported_account" // neither a user nor an organisation
)

// linkRefusal is why GitHub user ghUserID may not link i, or "". GitHub lists
// an installation to everyone who can read one of its repositories, so a
// personal account must be the user's own. An organisation is accepted from
// anyone who sees it: the App is private to the operator's account (T3-1).
func linkRefusal(i github.UserInstallation, ghUserID int64) string {
	switch i.AccountType {
	case "User":
		if i.AccountID != ghUserID {
			return skipNotOwner
		}
		return ""
	case "Organization":
		return ""
	}
	return skipUnsupported
}

// connectGitHub is POST /github/installations {code, state, installationId?},
// sent by the callback page. It proves with the code which installations the
// caller's GitHub user can access, then links installationId, or without it
// every one it may (Q4), listing the others as skipped. The user token lives
// in this handler only (CTO-2). GitHub is read first, so its failure links
// nothing.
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

	ghCtx, cancel := context.WithTimeout(ctx, cmp.Or(s.GitHub.connectTimeout, githubConnectTimeout))
	defer cancel()
	found, err := s.visibleInstallations(ghCtx, body.Code)
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	byID := body.InstallationID != nil
	var removed []int64
	if byID {
		i := slices.IndexFunc(found.list, func(i github.UserInstallation) bool { return i.ID == *body.InstallationID })
		if i < 0 || linkRefusal(found.list[i], found.userID) != "" {
			writeError(w, http.StatusForbidden, "github_installation_forbidden")
			return
		}
		found.list = found.list[i : i+1]
	} else if removed, err = s.Store.RemovedInstallationIDs(ctx, uid); err != nil {
		s.internalError(w, r, err)
		return
	}

	out := connectBody{Linked: []int64{}, Skipped: []skippedInstallation{}}
	for _, i := range found.list {
		reason := linkRefusal(i, found.userID)
		if reason == "" && slices.Contains(removed, i.ID) {
			reason = skipDisconnected
		}
		if reason == "" {
			err := s.linkInstallation(ctx, uid, found, i)
			switch {
			case errors.Is(err, store.ErrInstallationLinked) && byID:
				writeError(w, http.StatusConflict, "github_installation_linked")
				return
			case errors.Is(err, store.ErrInstallationLinked):
				reason = skipLinkedElsewhere
			case errors.Is(err, store.ErrNoSuchUser):
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			case err != nil:
				s.internalError(w, r, err)
				return
			}
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, skippedInstallation{InstallationID: i.ID, AccountLogin: i.AccountLogin, Reason: reason})
			continue
		}
		out.Linked = append(out.Linked, i.ID)
		s.githubTokens.Invalidate(i.ID) // the user may come from changing its repositories
		s.Log.Info("github installation linked", "userId", uid, "installationId", i.ID, "requestId", requestID(r))
	}
	if out.githubStatusBody, err = s.newGitHubStatus(ctx, uid); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// foundInstallations is what one GitHub user can access.
type foundInstallations struct {
	userID int64
	login  string
	list   []github.UserInstallation
}

// visibleInstallations exchanges the code and reads its GitHub user and the
// installations of this App that user can access.
func (s *Server) visibleInstallations(ctx context.Context, code string) (f foundInstallations, err error) {
	gh := s.GitHub
	tok, err := gh.App.ExchangeCode(ctx, gh.ClientID, gh.ClientSecret, code, "")
	if err != nil {
		return f, err
	}
	if f.userID, f.login, err = gh.App.User(ctx, tok); err != nil {
		return f, err
	}
	f.list, err = gh.App.UserInstallations(ctx, tok)
	return f, err
}

// linkInstallation links i to the user. LinkInstallation clears suspendedAt,
// so a suspended installation is marked again in the same transaction.
func (s *Server) linkInstallation(ctx context.Context, uid string, by foundInstallations, i github.UserInstallation) error {
	return s.Store.InTx(ctx, func(tx *store.Store) error {
		err := tx.LinkInstallation(ctx, uid, store.GithubInstallation{
			InstallationID: i.ID, AccountLogin: i.AccountLogin, AccountType: i.AccountType,
			LinkedByGithubUserID: by.userID, LinkedByLogin: by.login,
		})
		if err != nil || !i.Suspended {
			return err
		}
		return tx.MarkInstallation(ctx, i.ID, store.InstallationSuspended)
	})
}

// disconnectGitHub is DELETE /github/installations/{installationId}: the
// installation is unlinked here and stays installed on GitHub until the user
// removes it there (manageUrl).
func (s *Server) disconnectGitHub(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("installationId")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err == nil && id > 0 && strconv.FormatInt(id, 10) == raw {
		// Retried: a push locks the same services in another order (T6-4).
		err = s.Store.InTxRetry(r.Context(), func(tx *store.Store) error {
			return tx.UnlinkInstallation(r.Context(), userID(r), id)
		})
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
	s.githubTokens.Invalidate(id)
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
