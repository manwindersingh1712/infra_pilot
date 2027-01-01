package config

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var githubTestKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

const (
	ghClientSecret  = "fake-github-client-secret-0001"        // gitleaks:allow
	ghWebhookSecret = "fake-github-webhook-secret-0123456789" // gitleaks:allow
)

func githubKeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(githubTestKey())})
}

// keyFile writes content with exactly this mode (chmod: the umask may narrow it).
func keyFile(t *testing.T, content []byte, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app.key")
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// githubEnv is a complete production environment with the integration on;
// changes override it ("" unsets).
func githubEnv(t *testing.T, changes map[string]string) map[string]string {
	t.Helper()
	m := map[string]string{
		"DATABASE_URL": "x", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strings.Repeat("k", 32), "CORS_ORIGINS": "https://ui.test",
		"GITHUB_APP_ID": "1001", "GITHUB_APP_SLUG": "infra-pilot-test", "GITHUB_APP_CLIENT_ID": "Iv1.fake",
		"GITHUB_APP_CLIENT_SECRET": ghClientSecret, "GITHUB_WEBHOOK_SECRET": ghWebhookSecret,
	}
	if _, ok := changes["GITHUB_APP_PRIVATE_KEY_FILE"]; !ok {
		m["GITHUB_APP_PRIVATE_KEY_FILE"] = keyFile(t, githubKeyPEM(), 0o600)
	}
	maps.Copy(m, changes)
	return m
}

func TestGitHubOffByDefault(t *testing.T) {
	m := githubEnv(t, map[string]string{"GITHUB_APP_ID": "", "GITHUB_APP_PRIVATE_KEY_FILE": "/does/not/exist", "GITHUB_APP_CLIENT_SECRET": ""})
	c := mustLoad(t, m)
	if c.GitHub != nil {
		t.Fatal("integration on without GITHUB_APP_ID")
	}
	if err := c.RequireAPI(); err != nil {
		t.Error(err)
	}
	if out := c.String(); !strings.Contains(out, "githubApp=off") {
		t.Errorf("LogValue: %s", out)
	}
}

func TestGitHubComplete(t *testing.T) {
	c := mustLoad(t, githubEnv(t, nil))
	if err := c.RequireAPI(); err != nil {
		t.Fatal(err)
	}
	if err := c.RequireWorker(); err != nil {
		t.Fatal(err)
	}
	g := c.GitHub
	if g.AppID != 1001 || g.AppSlug != "infra-pilot-test" || g.ClientID != "Iv1.fake" || g.ClientSecret != ghClientSecret ||
		g.WebhookSecret != ghWebhookSecret || !g.PrivateKey.Equal(githubTestKey()) {
		t.Error("wrong GitHub config")
	}
}

func TestGitHubMissingVariablesNamed(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "x", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strings.Repeat("k", 32),
		"CORS_ORIGINS": "https://ui.test", "GITHUB_APP_ID": "1001"})
	worker := []string{"GITHUB_APP_SLUG", "GITHUB_APP_PRIVATE_KEY_FILE", "GITHUB_APP_CLIENT_ID"}
	apiOnly := []string{"GITHUB_APP_CLIENT_SECRET", "GITHUB_WEBHOOK_SECRET"}
	apiErr, workerErr := c.RequireAPI(), c.RequireWorker()
	if apiErr == nil || workerErr == nil {
		t.Fatalf("api %v, worker %v", apiErr, workerErr)
	}
	for _, v := range append(worker, apiOnly...) {
		if !strings.Contains(apiErr.Error(), v) {
			t.Errorf("API error lacks %s: %v", v, apiErr)
		}
	}
	for _, v := range worker {
		if !strings.Contains(workerErr.Error(), v) {
			t.Errorf("worker error lacks %s: %v", v, workerErr)
		}
	}
	for _, v := range apiOnly {
		if strings.Contains(workerErr.Error(), v) {
			t.Errorf("the worker does not need %s: %v", v, workerErr)
		}
	}
}

func TestGitHubBadValues(t *testing.T) {
	pemText := string(githubKeyPEM())
	pkcs8, err := x509.MarshalPKCS8PrivateKey(githubTestKey())
	if err != nil {
		t.Fatal(err)
	}
	dev := func(m map[string]string) map[string]string { m["APP_ENV"] = "development"; return m }
	cases := []struct {
		name string
		env  map[string]string
		want string // "" = accepted by the API
	}{
		{"id not a number", map[string]string{"GITHUB_APP_ID": "Iv1.abc"}, "GITHUB_APP_ID must be"},
		{"id zero", map[string]string{"GITHUB_APP_ID": "0"}, "GITHUB_APP_ID must be"},
		{"bad slug", map[string]string{"GITHUB_APP_SLUG": "Infra/Pilot"}, "GITHUB_APP_SLUG must be"},
		{"long slug", map[string]string{"GITHUB_APP_SLUG": strings.Repeat("a", 65)}, "GITHUB_APP_SLUG must be"},
		{"PEM in the environment", map[string]string{"GITHUB_APP_PRIVATE_KEY": pemText}, "use GITHUB_APP_PRIVATE_KEY_FILE"},
		{"PEM in the environment, integration off", map[string]string{"GITHUB_APP_ID": "", "GITHUB_APP_PRIVATE_KEY": pemText}, "use GITHUB_APP_PRIVATE_KEY_FILE"},
		{"PEM as the file name", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": pemText}, "GITHUB_APP_PRIVATE_KEY_FILE cannot be read"},
		{"missing file", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": "/does/not/exist"}, "GITHUB_APP_PRIVATE_KEY_FILE cannot be read"},
		{"directory", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": t.TempDir()}, "must be a regular file"},
		{"not a key", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, []byte("pasted-file-content"), 0o600)}, "GITHUB_APP_PRIVATE_KEY_FILE: not a PEM"},
		{"not a key, in PEM", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, pem.EncodeToMemory(&pem.Block{Type: "pasted-file-content", Bytes: []byte("pasted-file-content")}), 0o600)}, "GITHUB_APP_PRIVATE_KEY_FILE: not an"},
		{"bad DER", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("pasted-file-content")}), 0o600)}, "GITHUB_APP_PRIVATE_KEY_FILE: not a valid"},
		{"huge file", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, append(githubKeyPEM(), make([]byte, 1<<17)...), 0o600)}, "too large"},
		{"PKCS#8, mode 0400", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o400)}, ""},
		{"mode 0644", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o644)}, "chmod 600"},
		{"mode 0640", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o640)}, "chmod 600"},
		{"mode 0601", map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o601)}, "chmod 600"},
		{"mode 0644 in development", dev(map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o644)}), ""},
		{"short webhook secret", map[string]string{"GITHUB_WEBHOOK_SECRET": "short-secret-xyz"}, "GITHUB_WEBHOOK_SECRET must be at least 32 bytes"},
		{"short webhook secret in development", dev(map[string]string{"GITHUB_WEBHOOK_SECRET": "short-secret-xyz"}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(env(githubEnv(t, tc.env)))
			if err == nil {
				err = c.RequireAPI()
			}
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error lacks %q", tc.want)
			}
			for _, s := range []string{"PRIVATE KEY-", strings.Split(pemText, "\n")[1], ghClientSecret, ghWebhookSecret, "short-secret-xyz", "pasted-file-content", "cGFzdGVk"} {
				if strings.Contains(err.Error(), s) {
					t.Error("the error holds a secret")
				}
			}
		})
	}
}

// The worker refuses a bad key too; the API-only secrets do not concern it.
func TestGitHubWorkerChecksKeyOnly(t *testing.T) {
	bad := mustLoad(t, githubEnv(t, map[string]string{"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o644)}))
	if err := bad.RequireWorker(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("open key file: %v", err)
	}
	ok := mustLoad(t, githubEnv(t, map[string]string{"GITHUB_APP_CLIENT_SECRET": "", "GITHUB_WEBHOOK_SECRET": "short"}))
	if err := ok.RequireWorker(); err != nil {
		t.Errorf("worker without the API-only secrets: %v", err)
	}
}

func TestWarnIfGitHubKeyExposed(t *testing.T) {
	logOf := func(mode os.FileMode) string {
		var buf bytes.Buffer
		c := mustLoad(t, githubEnv(t, map[string]string{"APP_ENV": "development", "GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), mode)}))
		c.WarnIfGitHubKeyExposed(slog.New(slog.NewTextHandler(&buf, nil)))
		return buf.String()
	}
	if out := logOf(0o644); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "GITHUB_APP_PRIVATE_KEY_FILE") || !strings.Contains(out, "chmod 600") {
		t.Errorf("0644: %q", out)
	}
	if out := logOf(0o600); out != "" {
		t.Errorf("0600: %q", out)
	}
	var buf bytes.Buffer
	mustLoad(t, map[string]string{"DATABASE_URL": "x"}).WarnIfGitHubKeyExposed(slog.New(slog.NewTextHandler(&buf, nil)))
	if buf.Len() != 0 {
		t.Errorf("integration off: %q", buf.String())
	}
}

func TestGitHubSecretsNeverPrinted(t *testing.T) {
	c := mustLoad(t, githubEnv(t, nil))
	var buf bytes.Buffer
	for _, v := range []any{c, c.GitHub, *c.GitHub} {
		fmt.Fprintf(&buf, "%v %+v %s\n", v, v, v)
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "cfg", v)
		slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", v)
	}
	fmt.Fprintf(&buf, "%#v %d\n", c.GitHub, c.GitHub)
	b, err := json.Marshal(c.GitHub)
	if err != nil {
		t.Fatal(err)
	}
	buf.Write(b)
	out := buf.String()
	for i, s := range []string{ghClientSecret, ghWebhookSecret, githubTestKey().D.String(), githubTestKey().Primes[0].String(), "PRIVATE KEY"} {
		if strings.Contains(out, s) {
			t.Errorf("secret %d leaked", i)
		}
	}
	der, err := x509.MarshalPKIXPublicKey(&githubTestKey().PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	text := c.String()
	for _, want := range []string{"1001", "infra-pilot-test", "keyFingerprint=" + hex.EncodeToString(sum[:])[:12], "clientSecret=set", "webhookSecret=set"} {
		if !strings.Contains(text, want) {
			t.Errorf("config output lacks %q: %s", want, text)
		}
	}
	unset := mustLoad(t, githubEnv(t, map[string]string{"GITHUB_APP_CLIENT_SECRET": "", "GITHUB_WEBHOOK_SECRET": ""})).String()
	if !strings.Contains(unset, "clientSecret=unset") || !strings.Contains(unset, "webhookSecret=unset") {
		t.Errorf("unset secrets: %s", unset)
	}
}

// CTO T2-5: a broken GITHUB_* setup fails the API and the worker, not Load or
// RequireEncryptionKey, which is all the migrate commands use.
func TestBrokenGitHubDoesNotStopMigrate(t *testing.T) {
	for name, m := range brokenGitHub(t) {
		m["DATABASE_URL"], m["ENV_ENCRYPTION_KEY"], m["JWT_SECRET"], m["CORS_ORIGINS"] = "x", validKey, strings.Repeat("k", 32), "https://ui.test"
		c := mustLoad(t, m)
		if err := c.RequireEncryptionKey(); err != nil {
			t.Errorf("%s: RequireEncryptionKey: %v", name, err)
		}
		if c.RequireWorker() == nil || c.RequireAPI() == nil {
			t.Errorf("%s: accepted by the worker or the API", name)
		}
	}
	if err := mustLoad(t, map[string]string{"DATABASE_URL": "x"}).RequireEncryptionKey(); err == nil {
		t.Error("a missing encryption key is accepted")
	}
}

func brokenGitHub(t *testing.T) map[string]map[string]string {
	return map[string]map[string]string{
		"id only":            {"GITHUB_APP_ID": "1001"},
		"bad id":             {"GITHUB_APP_ID": "abc"},
		"bad slug":           {"GITHUB_APP_ID": "1001", "GITHUB_APP_SLUG": "A/B"},
		"key in environment": {"GITHUB_APP_PRIVATE_KEY": "x"},
		"open key file": {"GITHUB_APP_ID": "1001", "GITHUB_APP_SLUG": "a", "GITHUB_APP_CLIENT_ID": "c",
			"GITHUB_APP_PRIVATE_KEY_FILE": keyFile(t, githubKeyPEM(), 0o644)},
	}
}
