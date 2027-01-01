package gitsrc

import (
	"fmt"
	"io"
	"log/slog"
)

// GitAuth is the credential of one git network step (Plan 5): the full HTTP
// header line, "Authorization: Basic ...". runtime.ExecRunner.RunGit hands it
// to git through the environment only. It lives here, not in runtime, so
// testutil can name it; runtime.GitAuth is an alias.
//
// The header sits behind an unexported pointer, like github.Token's value:
// fmt prints a nested pointer as an address, so no verb or nesting shows it.
type GitAuth struct{ header *string }

// NewGitAuth wraps a full header line.
func NewGitAuth(header string) *GitAuth { return &GitAuth{header: &header} }

// Header is the secret header line, "" for the zero GitAuth.
func (a GitAuth) Header() string {
	if a.header == nil {
		return ""
	}
	return *a.header
}

const gitAuthRedacted = "[REDACTED]"

func (GitAuth) String() string             { return gitAuthRedacted }
func (GitAuth) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, gitAuthRedacted) }
func (GitAuth) LogValue() slog.Value       { return slog.StringValue(gitAuthRedacted) }
