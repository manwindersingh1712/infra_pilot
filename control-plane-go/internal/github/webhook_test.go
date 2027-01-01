package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The vector is GitHub's own ("Validating webhook deliveries", Testing the
// webhook payload validation).
func TestVerifySignature(t *testing.T) {
	const (
		secret = "It's a Secret to Everybody" // gitleaks:allow
		body   = "Hello, World!"
		sig    = "757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17" // gitleaks:allow
	)
	if !VerifySignature([]byte(secret), []byte(body), "sha256="+sig) {
		t.Fatal("GitHub's test vector does not verify")
	}
	empty := hmac.New(sha256.New, nil)
	empty.Write([]byte(body))
	cases := []struct{ name, secret, body, header string }{
		{"wrong secret", "other", body, "sha256=" + sig},
		{"wrong body", secret, body + "\n", "sha256=" + sig},
		{"missing", secret, body, ""},
		{"prefix only", secret, body, "sha256="},
		{"no prefix", secret, body, sig},
		{"sha1 prefix", secret, body, "sha1=" + sig},
		{"truncated", secret, body, "sha256=" + sig[:62]},
		{"odd length", secret, body, "sha256=" + sig[:63]},
		{"longer", secret, body, "sha256=" + sig + "00"},
		{"trailing space", secret, body, "sha256=" + sig + " "},
		{"not hex", secret, body, "sha256=" + strings.Repeat("z", 64)},
		{"empty secret", "", body, "sha256=" + hex.EncodeToString(empty.Sum(nil))},
	}
	for _, tc := range cases {
		if VerifySignature([]byte(tc.secret), []byte(tc.body), tc.header) {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}

func load(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestPushPayloads(t *testing.T) {
	var p PushEvent
	load(t, "push.json", &p)
	if p.Ref != "refs/heads/main" || p.Before != strings.Repeat("1", 40) || p.After != "6113728f27ae82c7b1a177c8d03f9e96e0adf246" || p.Deleted ||
		p.Repository != (PushRepository{ID: 4242, FullName: "octo-dev/hello-world", CloneURL: "https://github.com/octo-dev/hello-world.git"}) ||
		p.Installation.ID != 77 || p.Pusher.Name != "octo-dev" {
		t.Errorf("push.json: %+v", p)
	}
	if p.HeadCommit == nil || *p.HeadCommit != (PushCommit{ID: p.After, Message: "Initial commit", Author: CommitAuthor{Username: "octo-dev", Name: "octo-dev"}}) {
		t.Errorf("head commit: %+v", p.HeadCommit)
	}
	if b, ok := p.Branch(); !ok || b != "main" {
		t.Errorf("branch %q %v", b, ok)
	}

	var tag PushEvent
	load(t, "push_tag.json", &tag)
	if _, ok := tag.Branch(); ok || tag.Ref != "refs/tags/simple-tag" {
		t.Errorf("push_tag.json: %+v", tag)
	}

	var del PushEvent
	load(t, "push_delete.json", &del)
	if !del.Deleted || del.After != strings.Repeat("0", 40) || del.HeadCommit != nil {
		t.Errorf("push_delete.json: %+v", del)
	}
}

func TestInstallationPayloads(t *testing.T) {
	var i InstallationEvent
	load(t, "installation_deleted.json", &i)
	if i.Action != "deleted" || i.Installation.ID != 77 || i.Installation.Account.Login != "octo-dev" || i.Installation.Account.Type != "User" {
		t.Errorf("installation_deleted.json: %+v", i)
	}
	var r InstallationReposEvent
	load(t, "installation_repositories_removed.json", &r)
	if r.Action != "removed" || r.Installation.ID != 77 || len(r.RepositoriesRemoved) != 1 || r.RepositoriesRemoved[0].ID != 4242 {
		t.Errorf("installation_repositories_removed.json: %+v", r)
	}
	var ping struct {
		Zen    string `json:"zen"`
		HookID int64  `json:"hook_id"`
	}
	load(t, "ping.json", &ping)
	if ping.Zen == "" || ping.HookID == 0 {
		t.Errorf("ping.json: %+v", ping)
	}
}

func TestPushBranch(t *testing.T) {
	for ref, want := range map[string]string{
		"refs/heads/main":            "main",
		"refs/heads/feat/x":          "feat/x",
		"refs/heads/refs/heads/x":    "refs/heads/x",
		"refs/tags/v1":               "",
		"refs/heads/":                "",
		"refs/heads":                 "",
		"main":                       "",
		"":                           "",
		"refs/heads/-x":              "",
		"refs/heads/a..b":            "",
		"refs/heads/a b":             "",
		"refs/heads/a\nb":            "",
		"REFS/HEADS/main":            "",
		"refs/pull/1/head":           "",
		"refs/heads/../../etc":       "",
		"refs/heads/--upload-pack=x": "",
	} {
		got, ok := PushEvent{Ref: ref}.Branch()
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", ref, got, ok, want)
		}
	}
}
