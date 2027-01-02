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
	"strings"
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
	// States holds the one-time nonces of the OAuth state (value: its
	// subject, connectSubject). Never the stream ticket store (Q2).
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
	Configured  bool   `json:"configured"`
	WorkspaceID string `json:"workspaceId"`
	// CanManage: the caller may connect and disconnect here. The two links
	// are empty otherwise.
	CanManage     bool                 `json:"canManage"`
	InstallURL    string               `json:"installUrl"`
	AuthorizeURL  string               `json:"authorizeUrl"`
	Installations []githubInstallation `json:"installations"`
	// SignInLogin is the GitHub account the user signs in with, null when off.
	SignInLogin *string `json:"signInLogin"`
	// HasPassword: the account has a password, which turning GitHub sign-in
	// on or off asks for. False for an account made with GitHub.
	HasPassword bool `json:"hasPassword"`
}

// manageURL is GitHub's page for changing or uninstalling an installation.
func manageURL(i store.GithubInstallation) string {
	id := strconv.FormatInt(i.InstallationID, 10)
	if i.AccountType == "Organization" {
		return "https://github.com/organizations/" + url.PathEscape(i.AccountLogin) + "/settings/installations/" + id
	}
	return "https://github.com/settings/installations/" + id
}

// githubStatus is GET /github/status?workspaceId=: the workspace's
// installations (the personal one's without workspaceId) and, for an admin, the
// two links that start a connect there. Every such call mints a fresh one-time
// state, which both links carry; authorizeUrl is for an install that began on
// GitHub and so came back without a state (Q4).
func (s *Server) githubStatus(w http.ResponseWriter, r *http.Request) {
	var id *string
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		id = &v
	}
	ws, ok := s.workspaceOr404(w, r, id)
	if !ok {
		return
	}
	out, err := s.newGitHubStatus(r.Context(), userID(r), ws)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) newGitHubStatus(ctx context.Context, uid string, ws store.Workspace) (githubStatusBody, error) {
	rows, err := s.Store.ListInstallations(ctx, ws.ID)
	if err != nil {
		return githubStatusBody{}, err
	}
	signIn, err := s.Store.GithubSignIn(ctx, uid)
	if err != nil {
		return githubStatusBody{}, err
	}
	_, hasPassword, err := s.Store.UserPassword(ctx, uid)
	if err != nil {
		return githubStatusBody{}, err
	}
	out := githubStatusBody{
		Configured:    true,
		HasPassword:   hasPassword,
		WorkspaceID:   ws.ID,
		CanManage:     ws.Role.AtLeast(connectRole),
		SignInLogin:   signIn,
		Installations: make([]githubInstallation, 0, len(rows)),
	}
	if out.CanManage {
		subject := connectSubject(uid, ws.ID)
		nonce, err := s.GitHub.States.Issue(ctx, subject)
		if err != nil {
			return githubStatusBody{}, err
		}
		state := github.NewState(s.GitHub.StateKey, subject, nonce, time.Now())
		out.InstallURL = "https://github.com/apps/" + s.GitHub.Slug + "/installations/new?" + url.Values{"state": {state}}.Encode()
		// No redirect_uri: GitHub then uses the App's registered callback.
		out.AuthorizeURL = s.GitHub.authorizeURL(state, nil)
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

// connectRole connects and disconnects GitHub.
const connectRole = store.RoleAdmin

// connectSubject is who and what a connect's state is for. Ids hold no colon.
func connectSubject(uid, workspaceID string) string { return "connect:" + uid + ":" + workspaceID }

// redeemGitHubState returns the workspace that state was issued to the caller
// for, and uses it up; "" when it is not the caller's or not unused. A state of
// another user is refused before its nonce is touched.
func (s *Server) redeemGitHubState(ctx context.Context, uid, state string) (workspaceID string, err error) {
	subject, nonce, err := github.ParseState(s.GitHub.StateKey, state, time.Now())
	if err != nil {
		return "", nil
	}
	workspaceID, mine := strings.CutPrefix(subject, connectSubject(uid, ""))
	if !mine || !idShape.MatchString(workspaceID) {
		return "", nil
	}
	bound, err := s.GitHub.States.Redeem(ctx, nonce)
	if errors.Is(err, tickets.ErrInvalid) || err == nil && bound != subject {
		return "", nil
	}
	return workspaceID, err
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
	skipLinkedElsewhere = "linked_elsewhere"    // another workspace holds it
	skipDisconnected    = "disconnected"        // it was removed from this workspace; naming its id restores it
	skipNeedsChoice     = "needs_choice"        // may be linked to this shared workspace, by its id
	skipNotOwner        = "not_account_owner"   // someone else's personal account
	skipUnsupported     = "unsupported_account" // neither a user nor an organisation
	skipNotOrgAdmin     = "not_org_admin"       // the GitHub user is no administrator of the organisation
	skipOrgUnreadable   = "org_unreadable"      // GitHub does not let the App ask: github.ErrOrgUnreadable
)

// Sentences for the refusals the user can do something about, in the answer of
// a connect that names an installation.
var linkRefusalText = map[string]string{
	skipNotOrgAdmin:   "Only an administrator of this GitHub organisation can connect it.",
	skipOrgUnreadable: "Infra Pilot cannot check whether you administer this GitHub organisation. Its GitHub App needs the organisation permission \"Members: read\", and the organisation must approve it.",
}

// linkRefusal is why the GitHub user may not link i, or "". GitHub lists an
// installation to everyone who can read one of its repositories, so seeing it
// proves nothing: a personal account must be the user's own, and an
// organisation needs one of its administrators.
func (s *Server) linkRefusal(ctx context.Context, f foundInstallations, i github.UserInstallation) (string, error) {
	switch i.AccountType {
	case "User":
		if i.AccountID != f.userID {
			return skipNotOwner, nil
		}
		return "", nil
	case "Organization":
		admin, err := s.GitHub.App.OrgAdmin(ctx, f.token, i.AccountLogin, i.AccountID)
		switch {
		case errors.Is(err, github.ErrOrgUnreadable):
			return skipOrgUnreadable, nil
		case err != nil:
			return "", err
		case !admin:
			return skipNotOrgAdmin, nil
		}
		return "", nil
	}
	return skipUnsupported, nil
}

// connectGitHub is POST /github/installations {code, state, installationId?},
// sent by the callback page. It proves with the code which installations the
// caller's GitHub user can access, then links installationId, or without it
// every one it may (Q4), listing the others as skipped. In a shared workspace
// nothing new is linked without its id. The workspace is the one the state was
// made for. What that workspace holds already is refreshed,
// without asking again who may link it. The user token lives in this handler
// only (CTO-2). GitHub is read first, so its failure links nothing.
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
	wsID, err := s.redeemGitHubState(ctx, uid, body.State)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if wsID == "" {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return
	}
	// The role may have changed since the state was made.
	ws, ok := s.workspaceOr404(w, r, &wsID)
	if !ok {
		return
	}
	held, err := s.Store.ListInstallations(ctx, ws.ID)
	if err != nil {
		s.internalError(w, r, err)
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
		if i < 0 {
			writeError(w, http.StatusForbidden, "github_installation_forbidden")
			return
		}
		found.list = found.list[i : i+1]
	} else if removed, err = s.Store.RemovedInstallationIDs(ctx, ws.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	isHeld := func(id int64) bool {
		return slices.ContainsFunc(held, func(h store.GithubInstallation) bool { return h.InstallationID == id })
	}
	refusals := map[int64]string{}
	for _, i := range found.list {
		if isHeld(i.ID) {
			continue
		}
		reason := skipDisconnected
		if !slices.Contains(removed, i.ID) {
			if reason, err = s.linkRefusal(ghCtx, found, i); err != nil {
				s.githubError(w, r, err)
				return
			}
		}
		if reason == "" && !byID && !ws.Personal {
			// The other members get its private repositories, so the user
			// names it first.
			reason = skipNeedsChoice
		}
		if reason == "" {
			continue
		}
		if byID {
			answer := map[string]string{"error": "github_installation_forbidden"}
			if text := linkRefusalText[reason]; text != "" {
				answer["reason"], answer["message"] = reason, text
			}
			writeJSON(w, http.StatusForbidden, answer)
			return
		}
		refusals[i.ID] = reason
	}

	out := connectBody{Linked: []int64{}, Skipped: []skippedInstallation{}}
	for _, i := range found.list {
		reason := refusals[i.ID]
		if reason == "" {
			err := s.linkInstallation(ctx, uid, ws.ID, found, i, isHeld(i.ID))
			switch {
			case errors.Is(err, errNoLongerHeld) && byID:
				writeError(w, http.StatusForbidden, "github_installation_forbidden")
				return
			case errors.Is(err, errNoLongerHeld):
				reason = skipDisconnected
			case errors.Is(err, store.ErrInstallationLinked) && byID:
				writeError(w, http.StatusConflict, "github_installation_linked")
				return
			case errors.Is(err, store.ErrInstallationLinked):
				reason = skipLinkedElsewhere
			case s.refused(w, r, err, "workspace_not_found"):
				return
			}
		}
		if reason != "" {
			out.Skipped = append(out.Skipped, skippedInstallation{InstallationID: i.ID, AccountLogin: i.AccountLogin, Reason: reason})
			continue
		}
		out.Linked = append(out.Linked, i.ID)
		s.githubTokens.Invalidate(i.ID) // the user may come from changing its repositories
		s.Log.Info("github installation linked", "userId", uid, "workspaceId", ws.ID, "installationId", i.ID, "requestId", requestID(r))
	}
	if out.githubStatusBody, err = s.newGitHubStatus(ctx, uid, ws); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// foundInstallations is what one GitHub user can access, and the token that
// showed it. It lives in connectGitHub only.
type foundInstallations struct {
	token  github.Token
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
	f.token = tok
	if f.userID, f.login, err = gh.App.User(ctx, tok); err != nil {
		return f, err
	}
	f.list, err = gh.App.UserInstallations(ctx, tok)
	return f, err
}

var errNoLongerHeld = errors.New("installation disconnected meanwhile")

// linkInstallation links i to the workspace, or refreshes one it holds: that
// nobody was asked about, so it must not link one that was disconnected
// meanwhile. The caller's role is read again under the workspace's lock.
// LinkInstallation clears suspendedAt, so a suspended installation is marked
// again in the same transaction.
func (s *Server) linkInstallation(ctx context.Context, uid, workspaceID string, by foundInstallations, i github.UserInstallation, held bool) error {
	return s.Store.InTxRetry(ctx, func(tx *store.Store) error {
		if _, err := tx.LockWorkspace(ctx, workspaceID, uid, connectRole); err != nil {
			return err
		}
		in := store.GithubInstallation{
			InstallationID: i.ID, AccountLogin: i.AccountLogin, AccountType: i.AccountType,
			LinkedByGithubUserID: by.userID, LinkedByLogin: by.login,
		}
		if held {
			ok, err := tx.RefreshInstallation(ctx, workspaceID, in, i.Suspended)
			if err == nil && !ok {
				return errNoLongerHeld
			}
			return err
		}
		err := tx.LinkInstallation(ctx, uid, workspaceID, in)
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
			i, err := tx.InstallationFor(r.Context(), userID(r), id, requiredRole(r))
			if err != nil {
				return err
			}
			return tx.UnlinkInstallation(r.Context(), i.WorkspaceID, id)
		})
	} else {
		err = store.ErrNotFound
	}
	if s.refused(w, r, err, "github_installation_not_found") {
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
