// Package github is Infra Pilot's GitHub App client (Plan 5): App JWT and
// installation tokens, the few REST calls it needs, the OAuth code exchange
// with its signed state, and webhook verification. It is the only package
// that talks to GitHub's API. Tokens, the App key, the client secret, the
// OAuth code and the webhook secret never reach an error or a log line:
// errors name the call and the status only ("create installation token: 404"),
// never a header or a body.
package github

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"infrapilot/internal/secrets"
)

const redacted = "[REDACTED]"

// App is the GitHub App. ID and Key are required; the zero value of every
// other field is GitHub's production default (tests point them at a fake).
type App struct {
	ID       int64
	Key      *rsa.PrivateKey  `json:"-"`
	BaseURL  string           // default https://api.github.com
	OAuthURL string           // default https://github.com/login/oauth/access_token
	HTTP     *http.Client     `json:"-"` // its timeout is capped at 10 s
	Now      func() time.Time `json:"-"`
}

// Format and LogValue keep the key out of every fmt verb and log line.
func (a App) Format(s fmt.State, _ rune) { _, _ = fmt.Fprintf(s, "github.App(%d)", a.ID) }
func (a App) LogValue() slog.Value       { return slog.Int64Value(a.ID) }

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// JWT signs the App's own short-lived credential. GitHub allows at most 10
// minutes ahead, and recommends an iat 60 s back against clock drift.
func (a *App) JWT() (string, error) {
	if a.Key == nil {
		return "", errors.New("sign app jwt: no private key")
	}
	now := a.now()
	s, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		IssuedAt:  jwt.NewNumericDate(now.Add(-60 * time.Second)),
		ExpiresAt: jwt.NewNumericDate(now.Add(9 * time.Minute)),
		Issuer:    strconv.FormatInt(a.ID, 10),
	}).SignedString(a.Key)
	if err != nil {
		return "", errors.New("sign app jwt: signing failed")
	}
	return s, nil
}

// Token is an installation or user access token. The value sits behind an
// unexported pointer: fmt and slog cannot call a type's methods on an
// unexported struct field, but they print a nested pointer as an address, so
// no nesting, verb, handler or JSON shows it. Only Value returns it.
type Token struct {
	value     *string
	ExpiresAt time.Time
}

// NewToken wraps a token GitHub issued (or a test's fake one).
func NewToken(value string, expiresAt time.Time) Token {
	return Token{value: &value, ExpiresAt: expiresAt}
}

// Value is the secret itself, "" for the zero Token.
func (t Token) Value() string {
	if t.value == nil {
		return ""
	}
	return *t.value
}

func (t Token) String() string               { return redacted }
func (t Token) Format(s fmt.State, _ rune)   { _, _ = io.WriteString(s, redacted) }
func (t Token) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (t Token) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// tokenRe is RFC 6750's bearer token alphabet: a value outside it must not
// reach a header. Length is not checked, GitHub's formats vary.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// maxTokenRepos is GitHub's limit of repository_ids in one token request.
const maxTokenRepos = 500

// InstallationToken mints a one-hour token. repoIDs narrows it to those
// repositories; nil means every repository of the installation (an empty
// non-nil list is refused, GitHub would read it as all of them). readOnly
// narrows it to reading contents; otherwise it has the App's permissions.
func (a *App) InstallationToken(ctx context.Context, installationID int64, repoIDs []int64, readOnly bool) (Token, error) {
	const op = "create installation token"
	if installationID <= 0 {
		return Token{}, errors.New(op + ": invalid installation id")
	}
	if repoIDs != nil && (len(repoIDs) == 0 || len(repoIDs) > maxTokenRepos) {
		return Token{}, fmt.Errorf("%s: between 1 and %d repositories", op, maxTokenRepos)
	}
	for _, id := range repoIDs {
		if id <= 0 {
			return Token{}, errors.New(op + ": invalid repository id")
		}
	}
	body := struct {
		RepositoryIDs []int64           `json:"repository_ids,omitempty"`
		Permissions   map[string]string `json:"permissions,omitempty"`
	}{RepositoryIDs: repoIDs}
	if readOnly {
		body.Permissions = map[string]string{"contents": "read"}
	}
	auth, err := a.JWT()
	if err != nil {
		return Token{}, fmt.Errorf("%s: %w", op, err)
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := a.do(ctx, call{op: op, method: http.MethodPost, want: http.StatusCreated, token: auth, appJWT: true, body: body, out: &out,
		path:             "/app/installations/" + strconv.FormatInt(installationID, 10) + "/access_tokens",
		revokedOnInvalid: true}); err != nil {
		return Token{}, err
	}
	if !tokenRe.MatchString(out.Token) || out.ExpiresAt.IsZero() {
		return Token{}, errUnexpected(op)
	}
	return NewToken(out.Token, out.ExpiresAt), nil
}

// RevokeToken ends an installation token before its expiry.
func (a *App) RevokeToken(ctx context.Context, t Token) error {
	const op = "revoke installation token"
	if t.Value() == "" {
		return errors.New(op + ": no token")
	}
	_, err := a.do(ctx, call{op: op, method: http.MethodDelete, path: "/installation/token", want: http.StatusNoContent, token: t.Value()})
	return err
}

// InstallationInfo is who an installation belongs to and whether it is usable.
type InstallationInfo struct {
	ID                        int64
	AccountLogin, AccountType string
	Suspended                 bool
}

// Installation reads one installation of this App.
func (a *App) Installation(ctx context.Context, id int64) (InstallationInfo, error) {
	const op = "get installation"
	if id <= 0 {
		return InstallationInfo{}, errors.New(op + ": invalid installation id")
	}
	auth, err := a.JWT()
	if err != nil {
		return InstallationInfo{}, fmt.Errorf("%s: %w", op, err)
	}
	var out struct {
		ID          int64      `json:"id"`
		Account     Account    `json:"account"`
		SuspendedAt *time.Time `json:"suspended_at"`
	}
	if _, err := a.do(ctx, call{op: op, method: http.MethodGet, path: "/app/installations/" + strconv.FormatInt(id, 10),
		want: http.StatusOK, token: auth, appJWT: true, out: &out}); err != nil {
		return InstallationInfo{}, err
	}
	if out.ID != id {
		return InstallationInfo{}, errUnexpected(op)
	}
	return InstallationInfo{ID: out.ID, AccountLogin: out.Account.Login, AccountType: out.Account.Type, Suspended: out.SuspendedAt != nil}, nil
}

// minKeyBits is the smallest RSA key accepted (GitHub issues 2048).
const minKeyBits = 2048

// ParsePrivateKey reads the App's RSA key from PEM: PKCS#1 (GitHub's
// download) or PKCS#8, unencrypted. Errors never hold any of the input.
func ParsePrivateKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("not a PEM file")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("not a valid unencrypted RSA private key")
		}
		key = k
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("not a valid unencrypted RSA private key")
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("not an RSA private key")
		}
		key = rk
	default:
		return nil, errors.New("not an unencrypted RSA private key (PKCS#1 or PKCS#8)")
	}
	if key.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("RSA key must have at least %d bits", minKeyBits)
	}
	return key, nil
}

// KeyFingerprint is the first 12 hex characters of the SHA-256 of the DER
// public key. GitHub's settings page shows the same hash in base64.
func KeyFingerprint(key *rsa.PrivateKey) string {
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "unknown"
	}
	return secrets.Fingerprint(der)
}

// refreshBefore is how long before its expiry a cached token is replaced.
const refreshBefore = 10 * time.Minute

// TokenCache keeps one read-only, installation-wide token per installation in
// memory, for the API's repository and branch lists only. The worker mints a
// narrowed token per build and never uses it.
type TokenCache struct {
	app *App
	mu  sync.Mutex // guards m and every entry's tok
	m   map[int64]*cacheEntry
}

type cacheEntry struct {
	sem chan struct{} // held while minting, so one caller mints
	tok Token
}

func NewTokenCache(app *App) *TokenCache {
	return &TokenCache{app: app, m: map[int64]*cacheEntry{}}
}

func (c *TokenCache) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "github.TokenCache") }

func (c *TokenCache) entry(id int64) *cacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[id]
	if e == nil {
		e = &cacheEntry{sem: make(chan struct{}, 1)}
		c.m[id] = e
	}
	return e
}

// current returns e's token and whether e is still the installation's entry
// (Invalidate replaces it).
func (c *TokenCache) current(id int64, e *cacheEntry) (Token, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return e.tok, c.m[id] == e
}

// Get returns the installation's token, minting one when there is none or it
// expires within 10 minutes. A failed mint is not cached. The caller has
// checked that the installation is the user's.
func (c *TokenCache) Get(ctx context.Context, installationID int64) (Token, error) {
	for {
		tok, ok, err := c.get(ctx, installationID, c.entry(installationID))
		if ok || err != nil {
			return tok, err
		}
	}
}

// get is one attempt on entry e; ok is false when e was invalidated while the
// caller waited for it.
func (c *TokenCache) get(ctx context.Context, id int64, e *cacheEntry) (tok Token, ok bool, err error) {
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		return Token{}, false, fmt.Errorf("create installation token: %w", ctx.Err())
	}
	defer func() { <-e.sem }()
	tok, ok = c.current(id, e)
	if !ok || tok.ExpiresAt.Sub(c.app.now()) > refreshBefore {
		return tok, ok, nil
	}
	if tok, err = c.app.InstallationToken(ctx, id, nil, true); err != nil {
		return Token{}, false, err
	}
	// If Invalidate ran meanwhile, e is no longer in the map and the token
	// serves this caller only.
	c.mu.Lock()
	e.tok = tok
	c.mu.Unlock()
	return tok, true, nil
}

// InvalidateToken drops the installation's cached token if it is still tok:
// for a caller whose request GitHub refused with 401. A caller arriving late
// with an already replaced token changes nothing.
func (c *TokenCache) InvalidateToken(installationID int64, tok Token) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[installationID]; e != nil && e.tok.Value() == tok.Value() {
		e.tok = Token{}
	}
}

// Invalidate drops whatever is cached for the installation: for a webhook
// saying that its access changed. It never waits for a running mint, whose
// result is then not cached.
func (c *TokenCache) Invalidate(installationID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, installationID)
}
