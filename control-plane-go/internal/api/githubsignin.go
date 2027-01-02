package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"infrapilot/internal/auth"
	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/tickets"
)

// A sign-in takes two requests, start and finish.
const githubSignInBurst = 10

// Who a state is for. A connect's state holds the bare user id, so none of
// the three is accepted in place of another. Neither may hold a dot.
const stateSignIn = "signin"

func stateSignInLink(uid string) string { return "signin-link:" + uid }

// authMethods is GET /auth/methods: what the sign-in page may offer.
func (s *Server) authMethods(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"password": true, "github": s.GitHub != nil})
}

// githubSignInStart is the answer of both starts. Verifier stays in the
// browser that began: the finish needs it, so a callback address made by
// someone else signs nobody in (login CSRF).
type githubSignInStart struct {
	AuthorizeURL string `json:"authorizeUrl"`
	State        string `json:"state"`
	Verifier     string `json:"verifier"`
}

func verifierHash(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

func (s *Server) beginGitHubSignIn(w http.ResponseWriter, r *http.Request, purpose string) {
	verifier := rand.Text()
	nonce, err := s.GitHub.States.Issue(r.Context(), purpose+" "+verifierHash(verifier))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	state := github.NewState(s.GitHub.StateKey, purpose, nonce, time.Now())
	writeJSON(w, http.StatusOK, githubSignInStart{AuthorizeURL: s.GitHub.authorizeURL(state), State: state, Verifier: verifier})
}

func (s *Server) startGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	s.beginGitHubSignIn(w, r, stateSignIn)
}

func (s *Server) startGitHubSignInLink(w http.ResponseWriter, r *http.Request) {
	s.beginGitHubSignIn(w, r, stateSignInLink(userID(r)))
}

// endGitHubSignIn reads {code, state, verifier}, uses the state up and
// exchanges the code. The caller owns the token and must not keep it
// (CTO-2). ok is false when the answer was already written; cancel is always
// set.
func (s *Server) endGitHubSignIn(w http.ResponseWriter, r *http.Request, purpose string) (ctx context.Context, cancel context.CancelFunc, tok github.Token, ok bool) {
	ctx, cancel = context.WithTimeout(r.Context(), cmp.Or(s.GitHub.connectTimeout, githubConnectTimeout))
	var body struct {
		Code     string `json:"code"`
		State    string `json:"state"`
		Verifier string `json:"verifier"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return ctx, cancel, tok, false
	}
	if body.Code == "" || len(body.Code) > maxOAuthCodeLen {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return ctx, cancel, tok, false
	}
	owner, nonce, err := github.ParseState(s.GitHub.StateKey, body.State, time.Now())
	if err != nil || owner != purpose {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return ctx, cancel, tok, false
	}
	bound, err := s.GitHub.States.Redeem(ctx, nonce)
	if err != nil && !errors.Is(err, tickets.ErrInvalid) {
		s.internalError(w, r, err)
		return ctx, cancel, tok, false
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(bound), []byte(purpose+" "+verifierHash(body.Verifier))) != 1 {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return ctx, cancel, tok, false
	}
	tok, err = s.GitHub.App.ExchangeCode(ctx, s.GitHub.ClientID, s.GitHub.ClientSecret, body.Code)
	if err != nil {
		s.githubError(w, r, err)
		return ctx, cancel, tok, false
	}
	return ctx, cancel, tok, true
}

// finishGitHubSignIn is POST /auth/github/finish: it signs in the user this
// GitHub user belongs to, or makes a new account. An existing account with
// the same email is never used: Infra Pilot does not verify emails, so it may
// be someone else's.
func (s *Server) finishGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	ctx, cancel, tok, ok := s.endGitHubSignIn(w, r, stateSignIn)
	defer cancel()
	if !ok {
		return
	}
	id, login, err := s.GitHub.App.User(ctx, tok)
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	u, err := s.Store.GetUserByGithubID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		var made bool
		if u, made = s.createGitHubUser(ctx, w, r, tok, id, login); !made {
			return
		}
	} else if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("signed in with github", "userId", u.ID, "requestId", requestID(r))
	s.writeAuth(w, r, u)
}

// createGitHubUser answers the request itself when it returns false.
func (s *Server) createGitHubUser(ctx context.Context, w http.ResponseWriter, r *http.Request, tok github.Token, id int64, login string) (store.User, bool) {
	email, err := s.GitHub.App.UserEmail(ctx, tok)
	if err != nil {
		s.githubError(w, r, err)
		return store.User{}, false
	}
	if !validEmail(email) || email == devEmail {
		writeError(w, http.StatusConflict, "github_email_missing")
		return store.User{}, false
	}
	used, err := s.Store.EmailInUse(ctx, email)
	if err != nil {
		s.internalError(w, r, err)
		return store.User{}, false
	}
	if used {
		writeError(w, http.StatusConflict, "github_email_in_use")
		return store.User{}, false
	}
	// A real hash of a password nobody knows, so a login with this email
	// costs and answers the same as any wrong password.
	hash, err := auth.HashPassword(rand.Text())
	if err != nil {
		s.internalError(w, r, err)
		return store.User{}, false
	}
	u, err := s.Store.CreateGithubUser(ctx, email, hash, id, login)
	if errors.Is(err, store.ErrConflict) {
		// The same GitHub user in two tabs, or the email was just taken.
		if u, err = s.Store.GetUserByGithubID(ctx, id); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, "github_email_in_use")
			return store.User{}, false
		}
	}
	if err != nil {
		s.internalError(w, r, err)
		return store.User{}, false
	}
	return u, true
}

// linkGitHubSignIn is POST /github/signin: the signed-in user lets their
// GitHub user sign in to this account.
func (s *Server) linkGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	uid := userID(r)
	ctx, cancel, tok, ok := s.endGitHubSignIn(w, r, stateSignInLink(uid))
	defer cancel()
	if !ok {
		return
	}
	id, login, err := s.GitHub.App.User(ctx, tok)
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	switch err := s.Store.SetGithubSignIn(ctx, uid, id, login); {
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "github_signin_taken")
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("github sign-in turned on", "userId", uid, "githubUserId", id, "requestId", requestID(r))
	writeJSON(w, http.StatusOK, map[string]string{"signInLogin": login})
}

// unlinkGitHubSignIn is DELETE /github/signin.
func (s *Server) unlinkGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	switch err := s.Store.ClearGithubSignIn(r.Context(), userID(r)); {
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "github_signin_only")
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("github sign-in turned off", "userId", userID(r), "requestId", requestID(r))
	w.WriteHeader(http.StatusNoContent)
}
