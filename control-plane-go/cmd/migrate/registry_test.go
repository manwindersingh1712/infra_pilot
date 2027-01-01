package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestRegistryHTPasswd(t *testing.T) {
	const pass = "cp-htpasswd-sentinel-77d2e9" // gitleaks:allow
	out := filepath.Join(t.TempDir(), "htpasswd")
	getenv := func(k string) string {
		return map[string]string{"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": pass}[k]
	}
	var stdout bytes.Buffer
	if err := runRegistryHTPasswd([]string{"--out", out}, getenv, &stdout); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	user, hash, _ := strings.Cut(strings.TrimSpace(string(b)), ":")
	if user != "cp" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(pass)) != nil {
		t.Fatalf("file %q", b)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if strings.Contains(stdout.String(), pass) || strings.Contains(string(b), pass) {
		t.Fatal("password printed or stored in plain text")
	}
	// Rewritten in place; no temp file left.
	if err := runRegistryHTPasswd([]string{"--out", out}, getenv, &stdout); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(out)); len(ents) != 1 {
		t.Fatalf("dir %v", ents)
	}
	// Refusals: missing values, a password as an argument, a bad password.
	if err := runRegistryHTPasswd([]string{"--out", out}, func(string) string { return "" }, &stdout); err == nil {
		t.Fatal("no credentials accepted")
	}
	if err := runRegistryHTPasswd([]string{"--out", out, pass}, getenv, &stdout); err == nil || strings.Contains(err.Error(), pass) {
		t.Fatalf("positional argument: %v", err)
	}
	bad := func(k string) string {
		return map[string]string{"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": "short"}[k]
	}
	if err := runRegistryHTPasswd([]string{"--out", out}, bad, &stdout); err == nil {
		t.Fatal("short password accepted")
	}
}
