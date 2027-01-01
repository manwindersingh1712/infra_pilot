package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"infrapilot/internal/runtime"
)

// defaultHTPasswdPath is where the dev compose file mounts the registry's
// auth directory from (control-plane-go/infra/registry/auth, gitignored).
const defaultHTPasswdPath = "infra/registry/auth/htpasswd"

// runRegistryHTPasswd writes the internal registry's htpasswd file from
// REGISTRY_USER and REGISTRY_PASSWORD (Plan 4 P2-7 fix round, SEC-1): one
// bcrypt entry, mode 0600, written to a temp file in the same directory and
// renamed over the old one. The password comes only from the environment
// (never an argument) and is never printed; the output names the path and
// the user.
//
//	migrate registry-htpasswd [--out <path>]
func runRegistryHTPasswd(args []string, getenv func(string) string, stdout io.Writer) error {
	fs := flag.NewFlagSet("registry-htpasswd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	out := fs.String("out", defaultHTPasswdPath, "htpasswd file to write")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("usage: migrate registry-htpasswd [--out <path>]: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("usage: migrate registry-htpasswd [--out <path>] (the password comes from REGISTRY_PASSWORD, never an argument)")
	}
	user, password := getenv("REGISTRY_USER"), getenv("REGISTRY_PASSWORD")
	if user == "" || password == "" {
		return errors.New("REGISTRY_USER and REGISTRY_PASSWORD are required")
	}
	line, err := runtime.HTPasswdLine(user, password)
	if err != nil {
		return err
	}
	dir := filepath.Dir(*out)
	tmp, err := os.CreateTemp(dir, ".htpasswd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close() // the Chmod error is the one to report
		return err
	}
	if _, err := tmp.Write(line); err != nil {
		_ = tmp.Close() // the Write error is the one to report
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), *out); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "wrote %s for registry user %s (password not shown)\n", *out, user)
	return err
}
