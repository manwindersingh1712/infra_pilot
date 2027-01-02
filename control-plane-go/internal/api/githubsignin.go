package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"infrapilot/internal/auth"
	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/tickets"
)

// A sign-in takes two requests, start and finish; a new account one more.
const githubSignInBurst = 10

// Who a state is for. A connect's state is connectSubject, so none of the
// three is accepted in place of another. Neither may hold a dot.
const stateSignIn = "signin"

func stateSignInLink(uid string) string { return "signin-link:" + uid }

// authMethods is GET /auth/methods: what the sign-in page may offer.
func (s *Server) authMethods(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"password": true, "github": s.GitHub != nil})
}

// githubSignInStart is the answer of both starts. Verifier stays in the
// browser that began: the finish needs it, so a callback address made by
// someone else signs nobody in (login CSRF). It is the PKCE verifier too, so
// GitHub exchanges the code only for the browser that asked for it.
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
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	nonce, err := s.GitHub.States.Issue(r.Context(), purpose+" "+verifierHash(verifier))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	state := github.NewState(s.GitHub.StateKey, purpose, nonce, time.Now())
	challenge := sha256.Sum256([]byte(verifier))
	more := url.Values{"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}}
	if purpose != stateSignIn {
		// Turning it on gives a GitHub user this account: let them choose which.
		more.Set("prompt", "select_account")
	}
	writeJSON(w, http.StatusOK, githubSignInStart{AuthorizeURL: s.GitHub.authorizeURL(state, more), State: state, Verifier: verifier})
}

func (s *Server) startGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	s.beginGitHubSignIn(w, r, stateSignIn)
}

// startGitHubSignInLink is POST /github/signin/start {password}. It is where
// the account's password is asked: the state it issues, bound to this user
// and usable once within 10 minutes, is the proof of it, so POST
// /github/signin asks for none. An account made with GitHub has no password
// and GitHub is its only way in: it cannot be given another GitHub user (409
// github_signin_only), or whoever holds its session could lock its owner out
// for ever.
func (s *Server) startGitHubSignInLink(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	has, ok := s.passwordConfirmed(w, r, body.Password)
	if !ok {
		return
	}
	if !has {
		writeError(w, http.StatusConflict, "github_signin_only")
		return
	}
	s.beginGitHubSignIn(w, r, stateSignInLink(userID(r)))
}

// passwordConfirmed is what turning GitHub sign-in on or off asks of an
// account with a password: the current one. A stolen session alone must not
// add a second way in that outlives it, or take the owner's away. ok is
// false when it wrote the answer: 403 password_required for a request
// without one, before anything is taken from the address's login bucket, and
// for one that is checked (one bcrypt comparison, one token of that bucket)
// 403 password_wrong or 429. has is false, and ok true, for an account
// without a password (made with GitHub): nothing is asked or taken, and the
// caller decides. The password is never logged.
func (s *Server) passwordConfirmed(w http.ResponseWriter, r *http.Request, password string) (has, ok bool) {
	hash, has, err := s.Store.UserPassword(r.Context(), userID(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return false, false
	case err != nil:
		s.internalError(w, r, err)
		return false, false
	case !has:
		return false, true
	case password == "":
		writeError(w, http.StatusForbidden, "password_required")
		return true, false
	}
	if ok, wait := s.authLimit.take(requestClientKey(r, s.authLimit.trusted)); !ok {
		writeRetryAfter(w, wait)
		return true, false
	}
	if !auth.CheckPassword(hash, password) {
		writeError(w, http.StatusForbidden, "password_wrong")
		return true, false
	}
	return true, true
}

type githubSignInFinish struct {
	Code     string `json:"code"`
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	// The caller's own session, kept when a change ends the others.
	RefreshToken string `json:"refreshToken"`
	// Not read: POST /github/signin/start checks the password, and pages
	// loaded before that still send it here.
	Password string `json:"password"`
}

// endGitHubSignIn reads {code, state, verifier}, uses the state up and
// exchanges the code. The caller owns the token and must not keep it
// (CTO-2). ok is false when the answer was already written; cancel is always
// set.
func (s *Server) endGitHubSignIn(w http.ResponseWriter, r *http.Request, purpose string) (ctx context.Context, cancel context.CancelFunc, tok github.Token, in githubSignInFinish, ok bool) {
	ctx, cancel = context.WithTimeout(r.Context(), cmp.Or(s.GitHub.connectTimeout, githubConnectTimeout))
	var body githubSignInFinish
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return ctx, cancel, tok, body, false
	}
	if body.Code == "" || len(body.Code) > maxOAuthCodeLen {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return ctx, cancel, tok, body, false
	}
	owner, nonce, err := github.ParseState(s.GitHub.StateKey, body.State, time.Now())
	if err != nil || owner != purpose {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return ctx, cancel, tok, body, false
	}
	bound, err := s.GitHub.States.Redeem(ctx, nonce)
	if err != nil && !errors.Is(err, tickets.ErrInvalid) {
		s.internalError(w, r, err)
		return ctx, cancel, tok, body, false
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(bound), []byte(purpose+" "+verifierHash(body.Verifier))) != 1 {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return ctx, cancel, tok, body, false
	}
	tok, err = s.GitHub.App.ExchangeCode(ctx, s.GitHub.ClientID, s.GitHub.ClientSecret, body.Code, body.Verifier)
	if err != nil {
		s.githubError(w, r, err)
		return ctx, cancel, tok, body, false
	}
	return ctx, cancel, tok, body, true
}

// newGitHubAccount is a GitHub user without an account here, kept under a
// one-time ticket until they ask for one. Verifier is the hash, as in a state.
type newGitHubAccount struct {
	Verifier string `json:"newAccountVerifier"`
	ID       int64  `json:"id"`
	Login    string `json:"login"`
	Email    string `json:"email"`
}

// newAccountBody is the finish's answer for a GitHub user without an account.
type newAccountBody struct {
	NewAccount struct {
		Login  string `json:"login"`
		Email  string `json:"email"`
		Ticket string `json:"ticket"`
	} `json:"newAccount"`
}

// finishGitHubSignIn is POST /auth/github/finish: it signs in the user this
// GitHub user belongs to, or else offers a new account and makes none: someone
// who has a password account would otherwise end up with a second one that
// holds their GitHub user. An existing account with
// the same email is never used: Infra Pilot does not verify emails, so it may
// be someone else's.
func (s *Server) finishGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	ctx, cancel, tok, in, ok := s.endGitHubSignIn(w, r, stateSignIn)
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
		s.offerGitHubAccount(ctx, w, r, tok, newGitHubAccount{Verifier: verifierHash(in.Verifier), ID: id, Login: login})
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("signed in with github", "userId", u.ID, "requestId", requestID(r))
	s.writeAuth(w, r, u)
}

func (s *Server) offerGitHubAccount(ctx context.Context, w http.ResponseWriter, r *http.Request, tok github.Token, acct newGitHubAccount) {
	email, err := s.GitHub.App.UserEmail(ctx, tok)
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	if !validEmail(email) || email == devEmail {
		writeError(w, http.StatusConflict, "github_email_missing")
		return
	}
	acct.Email = email
	u, err := s.githubUserOrFreeEmail(ctx, acct)
	switch {
	case err == nil:
		s.writeAuth(w, r, u)
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "github_email_in_use")
		return
	case !errors.Is(err, store.ErrNotFound):
		s.internalError(w, r, err)
		return
	}
	value, err := json.Marshal(acct)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var out newAccountBody
	out.NewAccount.Login, out.NewAccount.Email = acct.Login, acct.Email
	if out.NewAccount.Ticket, err = s.GitHub.States.Issue(ctx, string(value)); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// githubUserOrFreeEmail is the account of this GitHub user, which another tab
// may have just made. ErrNotFound: there is none and the email is free.
// ErrConflict: there is none and the email belongs to another account.
func (s *Server) githubUserOrFreeEmail(ctx context.Context, acct newGitHubAccount) (store.User, error) {
	used, err := s.Store.EmailInUse(ctx, acct.Email)
	if err != nil {
		return store.User{}, err
	}
	// Read after the email: an account made in between is found.
	u, err := s.Store.GetUserByGithubID(ctx, acct.ID)
	if used && errors.Is(err, store.ErrNotFound) {
		return store.User{}, store.ErrConflict
	}
	return u, err
}

// createGitHubAccount is POST /auth/github/create: {ticket, verifier} of a
// finish that offered a new account, in the browser that began the sign-in.
func (s *Server) createGitHubAccount(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body struct {
		Ticket   string `json:"ticket"`
		Verifier string `json:"verifier"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	value, err := s.GitHub.States.Redeem(ctx, body.Ticket)
	if err != nil && !errors.Is(err, tickets.ErrInvalid) {
		s.internalError(w, r, err)
		return
	}
	// A state's nonce is no ticket: its value is not JSON.
	var acct newGitHubAccount
	if err != nil || json.Unmarshal([]byte(value), &acct) != nil || acct.ID == 0 ||
		subtle.ConstantTimeCompare([]byte(acct.Verifier), []byte(verifierHash(body.Verifier))) != 1 {
		writeError(w, http.StatusBadRequest, "github_state_invalid")
		return
	}
	u, err := s.githubUserOrFreeEmail(ctx, acct)
	if errors.Is(err, store.ErrNotFound) {
		u, err = s.insertGitHubUser(ctx, acct)
	}
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "github_email_in_use")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.Log.Info("account made with github", "userId", u.ID, "requestId", requestID(r))
	s.writeAuth(w, r, u)
}

func (s *Server) insertGitHubUser(ctx context.Context, acct newGitHubAccount) (store.User, error) {
	// A real hash of a password nobody knows, so a login with this email
	// costs and answers the same as any wrong password.
	hash, err := auth.HashPassword(rand.Text())
	if err != nil {
		return store.User{}, err
	}
	u, err := s.Store.CreateGithubUser(ctx, acct.Email, hash, acct.ID, acct.Login)
	if errors.Is(err, store.ErrConflict) {
		// The same GitHub user in two tabs, or the email was just taken.
		return s.githubUserOrFreeEmail(ctx, acct)
	}
	return u, err
}

// linkGitHubSignIn is POST /github/signin: the signed-in user lets their
// GitHub user sign in to this account. The state, which only POST
// /github/signin/start issues and only after the password, is what allows
// it. An account without a password keeps the GitHub user it has (409
// github_signin_only for another one, whatever state is shown).
func (s *Server) linkGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	uid := userID(r)
	ctx, cancel, tok, in, ok := s.endGitHubSignIn(w, r, stateSignInLink(uid))
	defer cancel()
	if !ok {
		return
	}
	id, login, err := s.GitHub.App.User(ctx, tok)
	if err != nil {
		s.githubError(w, r, err)
		return
	}
	switch err := s.Store.SetGithubSignIn(ctx, uid, id, login, auth.HashRefreshToken(in.RefreshToken)); {
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "github_signin_taken")
		return
	case errors.Is(err, store.ErrGithubSignInOnly):
		writeError(w, http.StatusConflict, "github_signin_only")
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

// unlinkGitHubSignIn is DELETE /github/signin {password, refreshToken?}. It
// asks for the account's password like turning it on (passwordConfirmed): a
// stolen session must not take the owner's way in away. It ends the
// account's other sessions, which the GitHub user may have; the optional
// refreshToken names the caller's own, which stays. An account without a
// password is 409 github_signin_only.
func (s *Server) unlinkGitHubSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password     string `json:"password"`
		RefreshToken string `json:"refreshToken"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if _, ok := s.passwordConfirmed(w, r, body.Password); !ok {
		return
	}
	switch err := s.Store.ClearGithubSignIn(r.Context(), userID(r), auth.HashRefreshToken(body.RefreshToken)); {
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
