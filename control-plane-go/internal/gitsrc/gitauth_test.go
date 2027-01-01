package gitsrc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestGitAuthNeverPrinted(t *testing.T) {
	const secret = "Authorization: Basic ZmFrZS1oZWFkZXI=" // gitleaks:allow
	a := *NewGitAuth(secret)
	if a.Header() != secret || (GitAuth{}).Header() != "" {
		t.Fatal("Header does not return the value")
	}
	holder := struct {
		hidden  *GitAuth
		hidden2 GitAuth
	}{&a, a}
	var logs bytes.Buffer
	for _, h := range []slog.Handler{slog.NewTextHandler(&logs, nil), slog.NewJSONHandler(&logs, nil)} {
		slog.New(h).Info("x", "auth", a, "ptr", &a)
	}
	j, err := json.Marshal(map[string]any{"a": a, "p": &a})
	if err != nil {
		t.Fatal(err)
	}
	out := logs.String() + string(j) + a.String()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		out += fmt.Sprintf(verb, a) + fmt.Sprintf(verb, &a) + fmt.Sprintf(verb, holder)
	}
	if strings.Contains(out, "Basic") || strings.Contains(out, "ZmFrZS1o") || strings.Contains(out, fmt.Sprintf("%x", "Basic")) {
		t.Fatalf("header printed: %s", out)
	}
}
