package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL  = "https://api.github.com"
	defaultOAuthURL = "https://github.com/login/oauth/access_token" // #nosec G101 -- a public URL, not a credential
	apiVersion      = "2022-11-28"
	userAgent       = "infrapilot"
	requestTimeout  = 10 * time.Second
	maxBodyBytes    = 1 << 20
	maxListBytes    = 4 << 20 // a page of repositories or branches (T4-1)
	perPage         = 100
	maxPages        = 10
	maxRedirects    = 3
	// GitHub asks for at least a minute after a rate limit without a header;
	// the cap keeps a nonsense header from parking a caller.
	defaultRetryAfter = time.Minute
	maxRetryAfter     = time.Hour
)

var (
	// ErrAppAuth: GitHub refuses the App itself, a 401 on a call signed with
	// the App JWT: wrong App id, a deleted or wrong key, or a wrong clock. The
	// server is misconfigured; no user's access changed.
	ErrAppAuth = errors.New("github app authentication failed")
	// ErrAccessRevoked: GitHub refuses this installation, token or repository (401, 403, 404, a suspended installation, or a 422 on a token
	// request naming a repository outside the installation). Not retryable.
	ErrAccessRevoked = errors.New("github access revoked")
	// ErrUnavailable: a timeout, a network failure, a 5xx or a rate limit.
	// errors.As with *UnavailableError gives RetryAfter.
	ErrUnavailable = errors.New("github unavailable")
)

// AppAuthError is ErrAppAuth with the call; the status is always 401.
type AppAuthError struct{ Op string }

func (e *AppAuthError) Error() string        { return e.Op + ": 401 (the App's own credentials were refused)" }
func (e *AppAuthError) Is(target error) bool { return target == ErrAppAuth }

// AccessError is ErrAccessRevoked with the call and the status.
type AccessError struct {
	Op     string
	Status int
}

func (e *AccessError) Error() string        { return fmt.Sprintf("%s: %d", e.Op, e.Status) }
func (e *AccessError) Is(target error) bool { return target == ErrAccessRevoked }

// UnavailableError is ErrUnavailable with the call and its cause.
type UnavailableError struct {
	Op         string
	Status     int           // 0 when GitHub did not answer
	Reason     string        // set when Status is 0
	RetryAfter time.Duration // 0 when GitHub named no delay
}

func (e *UnavailableError) Error() string {
	if e.Status == 0 {
		return e.Op + ": " + e.Reason
	}
	return fmt.Sprintf("%s: %d", e.Op, e.Status)
}
func (e *UnavailableError) Is(target error) bool { return target == ErrUnavailable }

// errUnexpected is an answer with the right status and the wrong content.
func errUnexpected(op string) error { return errors.New(op + ": unexpected response body") }

func (a *App) base() string {
	if a.BaseURL != "" {
		return a.BaseURL
	}
	return defaultBaseURL
}

func (a *App) oauthURL() string {
	if a.OAuthURL != "" {
		return a.OAuthURL
	}
	return defaultOAuthURL
}

// client copies the configured client with the timeout capped and redirects
// restricted: requests carry credentials, so only a read is redirected
// (GitHub answers 301 for a renamed repository) and only on the same host.
func (a *App) client() *http.Client {
	c := &http.Client{}
	if a.HTTP != nil {
		*c = *a.HTTP
	}
	if c.Timeout <= 0 || c.Timeout > requestTimeout {
		c.Timeout = requestTimeout
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0]
		if first.Method != http.MethodGet || len(via) > maxRedirects ||
			req.URL.Scheme != first.URL.Scheme || req.URL.Host != first.URL.Host {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return c
}

// call is one request. Exactly one of body (JSON) and form may be set.
type call struct {
	op     string // names the call in errors
	method string
	path   string // under BaseURL; with form set, unused: the OAuth endpoint is called
	query  url.Values
	token  string // bearer
	appJWT bool   // token is the App JWT: a 401 is ErrAppAuth
	body   any
	form   url.Values
	want   int
	out    any
	// revokedOnInvalid maps 422 to ErrAccessRevoked: the token endpoint answers
	// it for a repository that is not part of the installation.
	revokedOnInvalid bool
	maxBytes         int // of the answer; 0 is maxBodyBytes
}

// do sends c and decodes the answer into c.out. No error holds a header, a
// body or a URL.
func (a *App) do(ctx context.Context, c call) (http.Header, error) {
	target, accept, contentType := a.base()+c.path, "application/vnd.github+json", ""
	var body io.Reader
	switch {
	case c.form != nil:
		target, accept, contentType = a.oauthURL(), "application/json", "application/x-www-form-urlencoded"
		body = strings.NewReader(c.form.Encode())
	case c.body != nil:
		b, err := json.Marshal(c.body)
		if err != nil {
			return nil, errors.New(c.op + ": cannot encode the request")
		}
		contentType, body = "application/json", bytes.NewReader(b)
	}
	if len(c.query) > 0 {
		target += "?" + c.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, c.method, target, body)
	if err != nil {
		return nil, errors.New(c.op + ": cannot build the request")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	if c.form == nil {
		req.Header.Set("X-GitHub-Api-Version", apiVersion)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := a.client().Do(req) // #nosec G704 -- the fixed GitHub base URL; ids are integers and names are checked
	if err != nil {
		return nil, transportError(ctx, c.op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	limit := cmp.Or(c.maxBytes, maxBodyBytes)
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if resp.StatusCode != c.want {
		// Whatever arrived of an error body is enough to recognise a rate limit.
		return nil, a.statusError(c, resp, data)
	}
	if err != nil {
		return nil, transportError(ctx, c.op, err)
	}
	if len(data) > limit {
		return nil, errors.New(c.op + ": response too large")
	}
	if c.out != nil {
		if err := json.Unmarshal(data, c.out); err != nil {
			return nil, errUnexpected(c.op) // the JSON error could quote the body
		}
	}
	return resp.Header, nil
}

func (a *App) statusError(c call, resp *http.Response, body []byte) error {
	s := resp.StatusCode
	limited := s == http.StatusTooManyRequests ||
		s == http.StatusForbidden && (resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			bytes.Contains(bytes.ToLower(body), []byte("rate limit")))
	switch {
	case limited || s >= 500:
		return &UnavailableError{Op: c.op, Status: s, RetryAfter: a.retryAfter(resp.Header, limited)}
	case s == http.StatusUnauthorized && c.appJWT:
		return &AppAuthError{Op: c.op}
	case s == http.StatusUnauthorized, s == http.StatusForbidden, s == http.StatusNotFound,
		s == http.StatusUnprocessableEntity && c.revokedOnInvalid:
		return &AccessError{Op: c.op, Status: s}
	}
	return fmt.Errorf("%s: unexpected status %d", c.op, s)
}

// retryAfter follows GitHub's order: Retry-After, then the reset time of an
// exhausted limit, then a minute.
func (a *App) retryAfter(h http.Header, limited bool) time.Duration {
	var d time.Duration
	if n, err := strconv.ParseInt(h.Get("Retry-After"), 10, 64); err == nil {
		d = time.Duration(min(max(n, 0), int64(maxRetryAfter/time.Second))) * time.Second
	} else if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		d = min(time.Unix(reset, 0).Sub(a.now()), maxRetryAfter)
	}
	if d <= 0 {
		if !limited {
			return 0
		}
		return defaultRetryAfter
	}
	return d
}

// transportError drops the *url.Error (it holds the URL) and keeps only a
// dial or read failure's own text, which names addresses, never the request.
func transportError(ctx context.Context, op string, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("%s: %w", op, context.Canceled)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &UnavailableError{Op: op, Reason: "timed out"}
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		return &UnavailableError{Op: op, Reason: oe.Error()}
	}
	return &UnavailableError{Op: op, Reason: "request failed"}
}

func pageQuery(page int) url.Values {
	return url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
}

// list reads one page of a list. Pages past the cap are empty without a
// request, and the last allowed page reports no next one.
func (a *App) list(ctx context.Context, op, path string, tok Token, page int, out any) (hasNext bool, err error) {
	next, err := a.listPage(ctx, op, path, tok, page, 0, out)
	return next && page < maxPages, err
}

// listPage is list with its own answer limit; next is what GitHub says, on
// the last allowed page too.
func (a *App) listPage(ctx context.Context, op, path string, tok Token, page, maxBytes int, out any) (next bool, err error) {
	if page < 1 {
		return false, errors.New(op + ": page must be 1 or more")
	}
	if page > maxPages {
		return false, nil
	}
	h, err := a.do(ctx, call{op: op, method: http.MethodGet, path: path, query: pageQuery(page), want: http.StatusOK, token: tok.Value(), out: out, maxBytes: maxBytes})
	if err != nil {
		return false, err
	}
	return hasNextLink(h.Get("Link")), nil
}

// hasNextLink reports a rel="next" entry. The URL itself is never followed.
func hasNextLink(link string) bool {
	for _, l := range strings.Split(link, ",") {
		for _, p := range strings.Split(l, ";")[1:] {
			if strings.TrimSpace(p) == `rel="next"` {
				return true
			}
		}
	}
	return false
}

// Repo is a repository as GitHub describes it now. ID survives renames and
// transfers; the names and URLs do not.
type Repo struct {
	ID            int64
	FullName      string
	HTMLURL       string
	CloneURL      string
	DefaultBranch string
	Private       bool
	PushedAt      time.Time // zero for a repository without pushes
	Archived      bool      // read-only: it never gets a push
	Disabled      bool      // by GitHub: it cannot be read
	// Empty: GitHub counts no content. It updates the size with a delay, so
	// only a branch list without branches is proof.
	Empty bool
}

type repoJSONBody struct {
	ID            int64      `json:"id"`
	FullName      string     `json:"full_name"`
	HTMLURL       string     `json:"html_url"`
	CloneURL      string     `json:"clone_url"`
	DefaultBranch string     `json:"default_branch"`
	Private       bool       `json:"private"`
	PushedAt      *time.Time `json:"pushed_at"`
	Archived      bool       `json:"archived"`
	Disabled      bool       `json:"disabled"`
	Size          *int       `json:"size"`
}

func (r repoJSONBody) repo() Repo {
	out := Repo{ID: r.ID, FullName: r.FullName, HTMLURL: r.HTMLURL, CloneURL: r.CloneURL, DefaultBranch: r.DefaultBranch, Private: r.Private,
		Archived: r.Archived, Disabled: r.Disabled, Empty: r.Size != nil && *r.Size == 0}
	if r.PushedAt != nil {
		out.PushedAt = *r.PushedAt
	}
	return out
}

// Repo reads a repository by its id, so a renamed one is still found. GitHub
// serves GET /repositories/{id} (it redirects renamed repositories there and
// uses it in Link headers) but does not list it in the REST reference.
func (a *App) Repo(ctx context.Context, tok Token, repoID int64) (Repo, error) {
	const op = "get repository"
	if repoID <= 0 {
		return Repo{}, errors.New(op + ": invalid repository id")
	}
	var out repoJSONBody
	if _, err := a.do(ctx, call{op: op, method: http.MethodGet, path: "/repositories/" + strconv.FormatInt(repoID, 10),
		want: http.StatusOK, token: tok.Value(), out: &out}); err != nil {
		return Repo{}, err
	}
	if out.ID != repoID {
		return Repo{}, errUnexpected(op)
	}
	return out.repo(), nil
}

var fullNameRe = regexp.MustCompile(`\A[A-Za-z0-9_-]+/[A-Za-z0-9._-]+\z`)

func validFullName(s string) bool {
	return fullNameRe.MatchString(s) && !strings.HasSuffix(s, "/.") && !strings.HasSuffix(s, "/..")
}

// ListBranches lists branch names of owner/name, 100 per page and at most 10
// pages; truncated is true on the tenth when there are more. Names are
// GitHub's: one may fail gitsrc.ValidBranch.
func (a *App) ListBranches(ctx context.Context, tok Token, fullName string, page int) (branches []string, hasNext, truncated bool, err error) {
	const op = "list branches"
	if !validFullName(fullName) {
		return nil, false, false, errors.New(op + ": invalid repository name")
	}
	var out []struct {
		Name string `json:"name"`
	}
	next, err := a.listPage(ctx, op, "/repos/"+fullName+"/branches", tok, page, maxListBytes, &out)
	if err != nil {
		return nil, false, false, err
	}
	branches = make([]string, 0, len(out))
	for _, b := range out {
		branches = append(branches, b.Name)
	}
	return branches, next && page < maxPages, next && page >= maxPages, nil
}
