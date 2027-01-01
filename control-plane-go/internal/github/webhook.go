package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"infrapilot/internal/gitsrc"
)

// VerifySignature checks an X-Hub-Signature-256 header ("sha256=<hex>") over
// the raw body. An empty secret verifies nothing.
func VerifySignature(secret []byte, body []byte, header string) bool {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(secret) == 0 {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

// The payload types hold only the fields Infra Pilot uses.

// PushEvent is a push webhook. HeadCommit is nil when a ref was deleted.
type PushEvent struct {
	Ref          string          `json:"ref"`
	Before       string          `json:"before"`
	After        string          `json:"after"`
	Deleted      bool            `json:"deleted"`
	Repository   PushRepository  `json:"repository"`
	Installation InstallationRef `json:"installation"`
	HeadCommit   *PushCommit     `json:"head_commit"`
	Pusher       Pusher          `json:"pusher"`
}

type PushRepository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	CloneURL string `json:"clone_url"`
}

type InstallationRef struct {
	ID int64 `json:"id"`
}

type PushCommit struct {
	ID      string       `json:"id"`
	Message string       `json:"message"`
	Author  CommitAuthor `json:"author"`
}

// CommitAuthor: Username is empty when the e-mail has no GitHub account.
type CommitAuthor struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

type Pusher struct {
	Name string `json:"name"`
}

// Account owns an installation; Type is "User" or "Organization".
type Account struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// InstallationEvent is an installation webhook (created, deleted, suspend, …).
type InstallationEvent struct {
	Action       string `json:"action"`
	Installation struct {
		ID      int64   `json:"id"`
		Account Account `json:"account"`
	} `json:"installation"`
}

// InstallationReposEvent is an installation_repositories webhook.
type InstallationReposEvent struct {
	Action              string          `json:"action"`
	Installation        InstallationRef `json:"installation"`
	RepositoriesRemoved []struct {
		ID int64 `json:"id"`
	} `json:"repositories_removed"`
}

// Branch is the pushed branch; false for a tag, any other ref, or a name
// Infra Pilot does not build (gitsrc.ValidBranch).
func (p PushEvent) Branch() (string, bool) {
	b, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok || gitsrc.ValidBranch(b) != nil {
		return "", false
	}
	return b, true
}
