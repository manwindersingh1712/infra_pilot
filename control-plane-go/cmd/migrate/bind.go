package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/config"
	"infrapilot/internal/refs"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
)

// `migrate bind-references [--dry-run]` binds the references of the variables
// written before references were bound ("refTargets" NULL, live services
// only): each ${{<slug>.VAR}} to the live service of the project that has the
// slug now, so it follows that service through a rename and never goes to
// another one that takes the name later. A reference to a name no service has
// stays with the name. It prints counts only, never a key or a value, and a
// second run finds nothing left.

// bindPage is how many variables one read returns.
const bindPage = 200

type bindCounts struct {
	rows, withRefs, bound, byName, unreadable, written int
}

func runBindReferences(ctx context.Context, args []string, getenv func(string) string,
	connect func(context.Context, string) (*pgxpool.Pool, func(), error), out io.Writer) error {
	dryRun := false
	switch {
	case len(args) == 1 && args[0] == "--dry-run":
		dryRun = true
	case len(args) != 0:
		return errors.New("usage: migrate bind-references [--dry-run]")
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if err := cfg.RequireEncryptionKey(); err != nil {
		return err
	}
	box, err := secrets.New(cfg.EnvEncryptionKey) // reads the references out of the stored values
	if err != nil {
		return err
	}
	target := targetOf(cfg.DatabaseURL)
	fmt.Fprintf(out, "target: %s\n", target)
	pool, closePool, err := connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return connectFailure(target, err)
	}
	defer closePool()
	return bindReferences(ctx, store.New(pool), box, dryRun, out)
}

func bindReferences(ctx context.Context, st *store.Store, box *secrets.Box, dryRun bool, out io.Writer) error {
	var c bindCounts
	after := ""
	for {
		vars, projects, err := st.ListUnboundEnvVars(ctx, after, bindPage)
		if err != nil {
			return err
		}
		if len(vars) == 0 {
			break
		}
		for i, v := range vars {
			after = v.ID
			if err := bindOne(ctx, st, box, v, projects[i], dryRun, &c); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(out, "variables without targets: %d\n", c.rows)
	fmt.Fprintf(out, "  with references to services: %d\n", c.withRefs)
	fmt.Fprintf(out, "  references bound to a service: %d\n", c.bound)
	fmt.Fprintf(out, "  references left to the name (no service has it): %d\n", c.byName)
	fmt.Fprintf(out, "  unreadable, skipped (wrong key?): %d\n", c.unreadable)
	if dryRun {
		fmt.Fprintln(out, "dry run: nothing was written")
		return nil
	}
	fmt.Fprintf(out, "variables written: %d\n", c.written)
	return nil
}

// bindOne binds one variable, with the services it names locked like a write
// through the API, and only while it still has the value that was read and no
// targets.
func bindOne(ctx context.Context, st *store.Store, box *secrets.Box, v store.EnvVar, projectID string, dryRun bool, c *bindCounts) error {
	c.rows++
	plain, err := box.Decrypt(v.Value)
	if err != nil {
		c.unreadable++
		return nil
	}
	var slugs []string
	for _, r := range refs.Find(plain) {
		if !r.IsShared() && !slices.Contains(slugs, r.Namespace) {
			slugs = append(slugs, r.Namespace)
		}
	}
	if len(slugs) > 0 {
		c.withRefs++
	}
	count := func(live map[string]string) {
		c.bound += len(live)
		c.byName += len(slugs) - len(live)
	}
	if dryRun {
		live, err := st.ServiceIDsBySlug(ctx, projectID, slugs)
		count(live)
		return err
	}
	return st.InTx(ctx, func(tx *store.Store) error {
		live := map[string]string{}
		if len(slugs) > 0 {
			var err error
			if live, err = tx.LockReferenceTargets(ctx, v.ServiceID, projectID, slugs); err != nil {
				return err
			}
		}
		done, err := tx.BindEnvVarIfUnbound(ctx, v.ID, v.Value, live)
		if done {
			c.written++
			count(live)
		}
		return err
	})
}
