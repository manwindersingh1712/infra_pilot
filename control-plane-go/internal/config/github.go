package config

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"

	"infrapilot/internal/github"
)

// GitHubConfig is the GitHub App (Plan 5). The integration is on iff
// GITHUB_APP_ID is set; RequireAPI and RequireWorker then need the rest.
type GitHubConfig struct {
	AppID          int64
	AppSlug        string          // GITHUB_APP_SLUG, in the App's install URL
	PrivateKeyFile string          // GITHUB_APP_PRIVATE_KEY_FILE
	PrivateKey     *rsa.PrivateKey `json:"-"` // read from PrivateKeyFile; secret
	ClientID       string
	ClientSecret   string `json:"-"` // API only; secret
	WebhookSecret  string `json:"-"` // API only; secret

	keyErr     error // why PrivateKeyFile gave no usable key
	keyExposed bool  // group or others can access the file (development only)
}

// LogValue and Format keep the secrets out of logs and fmt.
func (g GitHubConfig) LogValue() slog.Value {
	set := func(s string) string {
		if s == "" {
			return "unset"
		}
		return "set"
	}
	fp := "none"
	if g.PrivateKey != nil {
		fp = github.KeyFingerprint(g.PrivateKey)
	}
	return slog.GroupValue(
		slog.Int64("id", g.AppID),
		slog.String("slug", g.AppSlug),
		slog.String("keyFingerprint", fp),
		slog.String("clientSecret", set(g.ClientSecret)),
		slog.String("webhookSecret", set(g.WebhookSecret)),
	)
}

func (g GitHubConfig) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, g.LogValue().String()) }

var githubSlugRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

const (
	maxGitHubKeyFileBytes = 64 << 10
	minWebhookSecretBytes = 32
)

// loadGitHub reads GITHUB_*. It reports nothing itself: malformed values (the
// second result), missing ones and an unusable key file are all refused by
// RequireAPI and RequireWorker. No message repeats a value: a PEM or a secret may have been
// pasted into the wrong variable.
func loadGitHub(getenv func(string) string, development bool) (*GitHubConfig, []string) {
	get := func(key string) string { return strings.TrimSpace(getenv(key)) }
	var invalid []string
	if get("GITHUB_APP_PRIVATE_KEY") != "" {
		invalid = append(invalid, "GITHUB_APP_PRIVATE_KEY is not supported: use GITHUB_APP_PRIVATE_KEY_FILE (the path of the .pem file)")
	}
	rawID := get("GITHUB_APP_ID")
	if rawID == "" {
		return nil, invalid
	}
	g := &GitHubConfig{
		AppSlug:        get("GITHUB_APP_SLUG"),
		PrivateKeyFile: get("GITHUB_APP_PRIVATE_KEY_FILE"),
		ClientID:       get("GITHUB_APP_CLIENT_ID"),
		ClientSecret:   get("GITHUB_APP_CLIENT_SECRET"),
		WebhookSecret:  get("GITHUB_WEBHOOK_SECRET"),
	}
	var err error
	if g.AppID, err = strconv.ParseInt(rawID, 10, 64); err != nil || g.AppID <= 0 {
		invalid = append(invalid, "GITHUB_APP_ID must be the App's numeric id")
	}
	if g.AppSlug != "" && !githubSlugRE.MatchString(g.AppSlug) {
		invalid = append(invalid, "GITHUB_APP_SLUG must be 1 to 64 lower-case letters, digits or '-' (the last part of the App's public link)")
	}
	if g.PrivateKeyFile != "" {
		g.PrivateKey, g.keyExposed, g.keyErr = readGitHubKey(g.PrivateKeyFile, development)
	}
	return g, invalid
}

// readGitHubKey reads and parses the key file. A file that group or others
// can access is refused outside development and reported as exposed in it
// (CTO-7).
func readGitHubKey(path string, development bool) (key *rsa.PrivateKey, exposed bool, err error) {
	// The path stays out of the messages: it may be a PEM pasted by mistake.
	// Stat before Open, which would block on a pipe.
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, errors.New("GITHUB_APP_PRIVATE_KEY_FILE cannot be read (does the file exist, and may this user read it?)")
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("GITHUB_APP_PRIVATE_KEY_FILE must be a regular file")
	}
	f, err := os.Open(path) // #nosec G304 -- the operator's own path
	if err != nil {
		return nil, false, errors.New("GITHUB_APP_PRIVATE_KEY_FILE cannot be read (does the file exist, and may this user read it?)")
	}
	defer func() { _ = f.Close() }()
	if info, err = f.Stat(); err != nil { // the opened file is the one checked
		return nil, false, errors.New("GITHUB_APP_PRIVATE_KEY_FILE cannot be read")
	}
	exposed = info.Mode().Perm()&0o077 != 0
	if exposed && !development {
		return nil, true, errors.New("GITHUB_APP_PRIVATE_KEY_FILE must not be accessible to group or others (chmod 600)")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxGitHubKeyFileBytes+1))
	if err != nil {
		return nil, exposed, errors.New("GITHUB_APP_PRIVATE_KEY_FILE cannot be read")
	}
	if len(data) > maxGitHubKeyFileBytes {
		return nil, exposed, errors.New("GITHUB_APP_PRIVATE_KEY_FILE is too large to be a private key")
	}
	if key, err = github.ParsePrivateKey(data); err != nil {
		return nil, exposed, fmt.Errorf("GITHUB_APP_PRIVATE_KEY_FILE: %w", err)
	}
	return key, exposed, nil
}

// requireGitHub checks that a switched-on integration is complete. The client
// and webhook secrets are the API's only.
func (c Config) requireGitHub(api bool) error {
	if len(c.githubInvalid) > 0 {
		return fmt.Errorf("config: %s", strings.Join(c.githubInvalid, "; "))
	}
	g := c.GitHub
	if g == nil {
		return nil
	}
	vars := []struct{ name, value string }{
		{"GITHUB_APP_SLUG", g.AppSlug},
		{"GITHUB_APP_PRIVATE_KEY_FILE", g.PrivateKeyFile},
		{"GITHUB_APP_CLIENT_ID", g.ClientID},
	}
	if api {
		vars = append(vars, []struct{ name, value string }{
			{"GITHUB_APP_CLIENT_SECRET", g.ClientSecret},
			{"GITHUB_WEBHOOK_SECRET", g.WebhookSecret},
		}...)
	}
	var missing []string
	for _, v := range vars {
		if v.value == "" {
			missing = append(missing, v.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("config: GITHUB_APP_ID is set, so these are required too: %s", strings.Join(missing, ", "))
	}
	if g.keyErr != nil {
		return fmt.Errorf("config: %w", g.keyErr)
	}
	if api && !c.IsDevelopment() && len(g.WebhookSecret) < minWebhookSecretBytes {
		return fmt.Errorf("config: GITHUB_WEBHOOK_SECRET must be at least %d bytes outside development (openssl rand -hex 32)", minWebhookSecretBytes)
	}
	return nil
}

// WarnIfGitHubKeyExposed logs a WARN in development when group or others can
// access the App's private key file; elsewhere such a file is refused.
func (c Config) WarnIfGitHubKeyExposed(logger *slog.Logger) {
	if c.GitHub != nil && c.GitHub.keyExposed {
		logger.Warn("GITHUB_APP_PRIVATE_KEY_FILE is accessible to group or others; run chmod 600 on it. Outside development it is refused")
	}
}
