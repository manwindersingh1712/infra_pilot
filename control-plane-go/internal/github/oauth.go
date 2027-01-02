package github

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OAuthError: GitHub refused the code exchange. Code is one of GitHub's
// documented error codes, "http_<status>", or "unknown".
type OAuthError struct{ Code string }

func (e *OAuthError) Error() string { return "exchange code: " + e.Code }

// Only these are repeated in an error; any other text stays out of it.
var oauthErrorCodes = []string{"bad_verification_code", "incorrect_client_credentials", "redirect_uri_mismatch", "unverified_user_email"}

// ErrUserTokenNoExpiry: the App opted out of expiring user tokens. Infra Pilot
// relies on the expiry, because it never revokes a user token (CTO-2).
var ErrUserTokenNoExpiry = errors.New(`exchange code: GitHub sent a user token that never expires; this server's GitHub App is misconfigured: turn on "Expire user authorization tokens" in the App's settings`)

// ExchangeCode trades the one-time code of the OAuth callback for a user
// token. The refresh token in the answer is never read (CTO-2).
// verifier is the PKCE code verifier, "" when the flow began without one.
func (a *App) ExchangeCode(ctx context.Context, clientID, clientSecret, code, verifier string) (Token, error) {
	const op = "exchange code"
	if code == "" {
		return Token{}, errors.New(op + ": no code")
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
	}
	form := url.Values{"client_id": {clientID}, "client_secret": {clientSecret}, "code": {code}}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	_, err := a.do(ctx, call{op: op, method: http.MethodPost, want: http.StatusOK, out: &out, form: form})
	if ae := (*AccessError)(nil); errors.As(err, &ae) {
		// Nothing was revoked: the client id, the secret or the code is wrong.
		return Token{}, &OAuthError{Code: "http_" + strconv.Itoa(ae.Status)}
	}
	if err != nil {
		return Token{}, err
	}
	// A refused code is a 200 with an error field.
	if out.Error != "" {
		if !slices.Contains(oauthErrorCodes, out.Error) {
			out.Error = "unknown"
		}
		return Token{}, &OAuthError{Code: out.Error}
	}
	if !tokenRe.MatchString(out.AccessToken) || !strings.EqualFold(out.TokenType, "bearer") {
		return Token{}, errUnexpected(op)
	}
	if out.ExpiresIn <= 0 {
		return Token{}, ErrUserTokenNoExpiry
	}
	return NewToken(out.AccessToken, a.now().Add(time.Duration(out.ExpiresIn)*time.Second)), nil
}

// User reads who the user token belongs to.
func (a *App) User(ctx context.Context, userTok Token) (id int64, login string, err error) {
	const op = "get user"
	var out struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if _, err := a.do(ctx, call{op: op, method: http.MethodGet, path: "/user", want: http.StatusOK, token: userTok.Value(), out: &out}); err != nil {
		return 0, "", err
	}
	if out.ID <= 0 || out.Login == "" {
		return 0, "", errUnexpected(op)
	}
	return out.ID, out.Login, nil
}

// UserEmail is the user's primary verified address, or else the address on
// their public profile (GitHub shows verified ones only there), or "". Reading
// the first needs the App's account permission "Email addresses"; without it
// GitHub refuses, which is not an error here.
func (a *App) UserEmail(ctx context.Context, userTok Token) (string, error) {
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	_, err := a.do(ctx, call{op: "get user emails", method: http.MethodGet, path: "/user/emails", query: pageQuery(1), want: http.StatusOK, token: userTok.Value(), out: &emails})
	if err != nil && !errors.Is(err, ErrAccessRevoked) {
		return "", err
	}
	for _, e := range emails {
		if e.Primary && e.Verified {
			return e.Email, nil
		}
	}
	var user struct {
		Email string `json:"email"`
	}
	if _, err := a.do(ctx, call{op: "get user", method: http.MethodGet, path: "/user", want: http.StatusOK, token: userTok.Value(), out: &user}); err != nil {
		return "", err
	}
	return user.Email, nil
}

// UserInstallation is an installation as GET /user/installations describes it.
type UserInstallation struct {
	ID        int64
	AccountID int64
	// AccountLogin is the slug for an enterprise, which has no login.
	AccountLogin string
	AccountType  string // "User", "Organization", or "" for an enterprise
	Suspended    bool
}

// UserInstallations lists this App's installations that the user can access,
// at most 10 pages of 100. Access to one repository is enough for GitHub to
// list an installation, so it does not mean that the account is the user's
// (T3-1).
func (a *App) UserInstallations(ctx context.Context, userTok Token) ([]UserInstallation, error) {
	list := []UserInstallation{}
	for page, more := 1, true; more; page++ {
		var out struct {
			Installations []struct {
				ID      int64 `json:"id"`
				AppID   int64 `json:"app_id"`
				Account struct {
					ID    int64  `json:"id"`
					Login string `json:"login"`
					Slug  string `json:"slug"`
					Type  string `json:"type"`
				} `json:"account"`
				SuspendedAt *time.Time `json:"suspended_at"`
			} `json:"installations"`
		}
		var err error
		if more, err = a.list(ctx, "list user installations", "/user/installations", userTok, page, &out); err != nil {
			return nil, err
		}
		for _, i := range out.Installations {
			if i.AppID != a.ID || i.ID <= 0 {
				continue
			}
			list = append(list, UserInstallation{ID: i.ID, AccountID: i.Account.ID, AccountType: i.Account.Type,
				AccountLogin: cmp.Or(i.Account.Login, i.Account.Slug), Suspended: i.SuspendedAt != nil})
		}
	}
	return list, nil
}

// ErrOrgUnreadable: GitHub does not let the App read whether the user is an
// administrator of the organisation. The App lacks the organisation permission
// "Members: read", the organisation has not approved it yet, or it blocks the
// App.
var ErrOrgUnreadable = errors.New("organisation membership not readable")

// OrgAdmin reports whether the user is an active administrator of the
// organisation (login, and its id, so that a login that changed hands does not
// count). GitHub: GET /user/memberships/orgs/{org} with a user token, needs the
// organisation permission "Members" (read); state is "active" or "pending",
// role "admin", "member" or "billing_manager"; 404 for somebody who is not
// affiliated, 403 when the App may not ask (ErrOrgUnreadable).
func (a *App) OrgAdmin(ctx context.Context, userTok Token, login string, orgID int64) (bool, error) {
	if !orgLoginRe.MatchString(login) || orgID <= 0 {
		return false, nil
	}
	var out struct {
		State        string `json:"state"`
		Role         string `json:"role"`
		Organization struct {
			ID int64 `json:"id"`
		} `json:"organization"`
	}
	_, err := a.do(ctx, call{op: "get organization membership", method: http.MethodGet, path: "/user/memberships/orgs/" + login,
		want: http.StatusOK, token: userTok.Value(), out: &out})
	if ae := (*AccessError)(nil); errors.As(err, &ae) {
		switch ae.Status {
		case http.StatusNotFound:
			return false, nil
		case http.StatusForbidden:
			return false, ErrOrgUnreadable
		}
	}
	if err != nil {
		return false, err
	}
	return out.State == "active" && out.Role == "admin" && out.Organization.ID == orgID, nil
}

// orgLoginRe keeps a login from changing the request's path.
var orgLoginRe = regexp.MustCompile(`\A[A-Za-z0-9_-]{1,100}\z`)

// ErrStateInvalid covers every refused state: malformed, tampered or expired.
var ErrStateInvalid = errors.New("github state invalid")

const (
	stateVersion  = "v1"
	stateTTL      = 10 * time.Minute
	minStateKey   = 32
	statePartsLen = 5 // version, subject, nonce, expiry, MAC
)

func stateMAC(key []byte, payload string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// NewState binds an OAuth round trip to one subject (who it is for and what
// for) for 10 minutes: v1.<subject>.<nonce>.<unix expiry>.<HMAC-SHA256>. The
// caller consumes the nonce once. subject and nonce must be non-empty and hold no dot, and key at
// least 32 bytes; otherwise ParseState refuses the result.
func NewState(key []byte, subject, nonce string, now time.Time) string {
	payload := strings.Join([]string{stateVersion, subject, nonce, strconv.FormatInt(now.Add(stateTTL).Unix(), 10)}, ".")
	return payload + "." + stateMAC(key, payload)
}

// ParseState checks the MAC (constant time) and the expiry.
func ParseState(key []byte, s string, now time.Time) (subject, nonce string, err error) {
	p := strings.Split(s, ".")
	if len(key) < minStateKey || len(p) != statePartsLen || p[0] != stateVersion || p[1] == "" || p[2] == "" {
		return "", "", ErrStateInvalid
	}
	// Compared as text, so there is exactly one valid encoding.
	if !hmac.Equal([]byte(p[4]), []byte(stateMAC(key, strings.Join(p[:4], ".")))) {
		return "", "", ErrStateInvalid
	}
	exp, err := strconv.ParseInt(p[3], 10, 64)
	if err != nil || now.Unix() >= exp {
		return "", "", ErrStateInvalid
	}
	return p[1], p[2], nil
}
