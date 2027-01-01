package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"infrapilot/internal/config"
	"infrapilot/internal/convert"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
)

const convertUsage = "usage: migrate convert-services [--dry-run] | --apply --ids <id,id,...> | --apply --all-clean"

// convertOptions are the convert-services flags.
type convertOptions struct {
	Apply    bool
	IDs      []string // --ids: only these services (with --apply)
	AllClean bool     // --all-clean: every service whose run has no problem (with --apply)
	Wait     time.Duration
	Poll     time.Duration
}

// Defaults: each detect run is waited for as long as the UI waits
// (store.DetectRunStale + 15 s = 5m15s: the worker gives up at 4m30s and a
// run older than DetectRunStale is stored as detect_timeout; Plan 4 Part 1
// gate STAFF-6), polled every 2 s like the UI.
const (
	convertWait = store.DetectRunStale + 15*time.Second
	convertPoll = 2 * time.Second
)

func parseConvertArgs(args []string) (convertOptions, error) {
	fs := flag.NewFlagSet("convert-services", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dry := fs.Bool("dry-run", false, "detect and print the proposals; convert nothing (the default)")
	apply := fs.Bool("apply", false, "convert the services named by --ids, or every clean one with --all-clean")
	ids := fs.String("ids", "", "comma-separated service ids (with --apply)")
	all := fs.Bool("all-clean", false, "every service whose detect has no problem (with --apply)")
	if err := fs.Parse(args); err != nil {
		return convertOptions{}, fmt.Errorf("%s: %w", convertUsage, err)
	}
	opt := convertOptions{Apply: *apply, AllClean: *all, Wait: convertWait, Poll: convertPoll}
	for _, id := range strings.Split(*ids, ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(opt.IDs, id) {
			opt.IDs = append(opt.IDs, id)
		}
	}
	switch {
	case fs.NArg() != 0:
		return opt, errors.New(convertUsage)
	case *dry && *apply:
		return opt, errors.New(convertUsage + " (--dry-run and --apply exclude each other)")
	case *apply && (len(opt.IDs) > 0) == *all:
		return opt, errors.New(convertUsage + " (--apply needs exactly one of --ids and --all-clean)")
	case !*apply && (len(opt.IDs) > 0 || *all):
		return opt, errors.New(convertUsage + " (--ids and --all-clean need --apply)")
	}
	return opt, nil
}

// runConvertServices is `migrate convert-services` (Plan 4 Task 13): for
// every live legacy service (docker, nodejs, nextjs, react), one at a time,
// it creates a detect run and its detect.requested outbox event (the API's
// store calls; migrate has no Temporal client, CTO-3), waits for a running
// Go worker to finish the run, and prints the proposal. --apply converts the
// selected services whose run has no problem, one transaction each. No
// redeploy happens. The dry run writes only detect runs and their events.
func runConvertServices(ctx context.Context, args []string, getenv func(string) string,
	connect func(context.Context, string) (*pgxpool.Pool, func(), error), out io.Writer) error {
	opt, err := parseConvertArgs(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if err := cfg.RequireEncryptionKey(); err != nil {
		return err
	}
	// The key decrypts an existing PORT variable, which is validated before
	// a service becomes app.
	box, err := secrets.New(cfg.EnvEncryptionKey)
	if err != nil {
		return err
	}
	target := targetOf(cfg.DatabaseURL)
	fmt.Fprintf(out, "target: %s\n", target)
	if target == unknownTarget && opt.Apply {
		return errUnknownTarget
	}
	pool, closePool, err := connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return connectFailure(target, err)
	}
	defer closePool()
	return convertServices(ctx, store.New(pool), box, opt, out)
}

// convertRow is one service's line of the table.
type convertRow struct {
	svc       store.Service
	runID     string
	detected  *convert.Detected
	proposal  *convert.Proposal
	problems  []string
	converted bool
	timedOut  bool // the worker did not finish the detect run in time
}

// errNotConverted: --apply left some selected services unconverted.
func errNotConverted(n int) error {
	return &exitCodeError{code: 3, msg: fmt.Sprintf("%d selected service(s) not converted: see the problems column", n)}
}

func convertServices(ctx context.Context, st *store.Store, dec convert.Decrypter, opt convertOptions, out io.Writer) error {
	svcs, err := st.ListLegacyServices(ctx)
	if err != nil {
		return err
	}
	var rows []convertRow
	if len(opt.IDs) > 0 {
		byID := map[string]store.Service{}
		for _, s := range svcs {
			byID[s.ID] = s
		}
		svcs = svcs[:0]
		for _, id := range opt.IDs {
			s, ok := byID[id]
			if !ok {
				rows = append(rows, convertRow{svc: store.Service{ID: id}, problems: []string{"not a live docker/nodejs/nextjs/react service"}})
				continue
			}
			svcs = append(svcs, s)
		}
	}
	fmt.Fprintf(out, "%d legacy service(s) to detect (each waits up to %s for the worker)\n", len(svcs), opt.Wait)
	for i, svc := range svcs {
		fmt.Fprintf(out, "[%d/%d] %s %s ... ", i+1, len(svcs), svc.ID, printable(svc.Name))
		row, err := convertOne(ctx, st, dec, svc, opt)
		if err != nil {
			fmt.Fprintln(out, "error")
			// STAFF-5: what was already decided (and converted) is reported.
			writeConvertTable(out, rows)
			return err
		}
		fmt.Fprintln(out, rowOutcome(row))
		rows = append(rows, row)
		if row.timedOut {
			// STAFF-7: without a worker every run would wait the full time.
			fmt.Fprintf(out, "stopping: the detect run was not finished in %s. Is a Go worker running?\n", opt.Wait)
			for _, rest := range svcs[i+1:] {
				rows = append(rows, convertRow{svc: rest, problems: []string{"not detected: stopped after a detect_timeout (is a Go worker running?)"}})
			}
			break
		}
	}
	writeConvertTable(out, rows)
	var problemIDs []string
	converted := 0
	for _, r := range rows {
		if len(r.problems) > 0 {
			problemIDs = append(problemIDs, printable(r.svc.ID))
		}
		if r.converted {
			converted++
		}
	}
	withProblems := fmt.Sprintf("%d with problems", len(problemIDs))
	if len(problemIDs) > 0 {
		withProblems += ": " + strings.Join(problemIDs, ",")
	}
	if !opt.Apply {
		fmt.Fprintf(out, "dry run: %d clean, %s; nothing converted. Convert with --apply --ids <ids> or --apply --all-clean.\n",
			len(rows)-len(problemIDs), withProblems)
		return nil
	}
	// STAFF-6: the apply summary counts what was left too.
	fmt.Fprintf(out, "converted %d service(s), %d left unconverted (%s); none was redeployed: deploy each converted one to build it with the new builder.\n",
		converted, len(problemIDs), withProblems)
	if opt.IDs != nil && len(problemIDs) > 0 {
		return errNotConverted(len(problemIDs))
	}
	return nil
}

// rowOutcome is the progress line's end: converted, clean or the first
// problem (STAFF-5: each outcome is printed as soon as it is decided).
func rowOutcome(r convertRow) string {
	switch {
	case r.converted:
		return "converted"
	case len(r.problems) > 0:
		return "problem: " + printable(r.problems[0])
	}
	return "clean"
}

// convertOne runs one service's detect and, with --apply, its conversion.
// Only database and context errors are returned; everything else is a
// problem on the row.
func convertOne(ctx context.Context, st *store.Store, dec convert.Decrypter, svc store.Service, opt convertOptions) (convertRow, error) {
	row := convertRow{svc: svc}
	if svc.RepoURL == nil || *svc.RepoURL == "" {
		row.problems = []string{"no repository URL: set one in Settings"}
		return row, nil
	}
	runID, err := startDetectRun(ctx, st, svc.ID)
	if errors.Is(err, store.ErrNotFound) {
		row.problems = []string{"deleted while converting"}
		return row, nil
	}
	if err != nil {
		return row, err
	}
	row.runID = runID
	run, err := waitDetectRun(ctx, st, runID, opt)
	if errors.Is(err, store.ErrNotFound) {
		row.problems = []string{"detect run replaced (another detect of this service started): run again"}
		return row, nil
	}
	if err != nil {
		return row, err
	}
	switch {
	case run.Status == store.DetectFailed:
		var f store.DetectFailure
		if json.Unmarshal(run.Result, &f) != nil || f.Code == "" {
			f.Code = "detect_failed"
		}
		row.problems = append([]string{"detect failed: " + f.Code}, f.Hints...)
		return row, nil
	case run.Status != store.DetectDone:
		row.problems = []string{"detect_timeout: the worker did not finish the run in " + opt.Wait.String() + " (is a Go worker running?)"}
		row.timedOut = true
		return row, nil
	}
	var res convert.Result
	err = st.InTx(ctx, func(tx *store.Store) error {
		var err error
		res, err = convert.Run(ctx, tx, dec, svc.ID, runID, opt.Apply)
		return err
	})
	if d := res.Detected; d.Builder != "" {
		row.detected = &d
	}
	var prob *convert.Problem
	switch {
	case errors.As(err, &prob):
		row.problems = []string{prob.Code + ": " + prob.Text}
		return row, nil
	case errors.Is(err, store.ErrNotFound):
		row.problems = []string{"deleted while converting"}
		return row, nil
	case err != nil:
		return row, err
	}
	row.proposal, row.converted = &res.Proposal, res.Applied
	return row, nil
}

// startDetectRun is the API's POST /services/{id}/detect: in one
// transaction get or create the service's unfinished run and, only when it
// was created, write the detect.requested outbox event.
func startDetectRun(ctx context.Context, st *store.Store, serviceID string) (string, error) {
	var id string
	err := st.InTx(ctx, func(tx *store.Store) error {
		var created bool
		var err error
		if id, created, err = tx.CreateDetectRun(ctx, serviceID); err != nil || !created {
			return err
		}
		_, err = tx.CreateOutboxEvent(ctx, store.EventDetectRequested, map[string]string{"detectRunId": id})
		return err
	})
	return id, err
}

// waitDetectRun polls the run until it is done or failed, or opt.Wait has
// passed (the unfinished run is returned), or it is stale.
func waitDetectRun(ctx context.Context, st *store.Store, runID string, opt convertOptions) (store.DetectRun, error) {
	deadline := time.Now().Add(opt.Wait)
	for {
		run, err := st.GetDetectRun(ctx, runID)
		if err != nil || run.Status == store.DetectDone || run.Status == store.DetectFailed || run.Stale || !time.Now().Before(deadline) {
			return run, err
		}
		t := time.NewTimer(opt.Poll)
		select {
		case <-ctx.Done():
			t.Stop()
			return run, ctx.Err()
		case <-t.C:
		}
	}
}

// writeConvertTable prints the table and, under it, each service's changes.
// Every tenant-controlled text (name, start command, hints) is printed
// through printable, so a newline or a terminal escape cannot forge a row.
func writeConvertTable(out io.Writer, rows []convertRow) {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tNAME\tTYPE\tBUILDER\tPROVIDERS\tSTART COMMAND\tPROPOSED\tPROBLEMS")
	for _, r := range rows {
		builder, providers, start, proposed := "-", "-", "-", "-"
		if d := r.detected; d != nil {
			builder = printable(d.Builder)
			if len(d.Providers) > 0 {
				providers = printable(strings.Join(d.Providers, ","))
			}
			if d.StartCommand != "" {
				start = strconv.Quote(d.StartCommand)
			}
		}
		if r.proposal != nil {
			proposed = proposedLine(r.svc.Settings, r.proposal.Settings)
			if r.converted {
				proposed = "CONVERTED " + proposed
			}
		}
		problems := "-"
		if len(r.problems) > 0 {
			ps := make([]string, len(r.problems))
			for i, p := range r.problems {
				ps[i] = printable(p)
			}
			problems = strings.Join(ps, "; ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", printable(r.svc.ID), printable(r.svc.Name), printable(r.svc.ServiceType),
			builder, providers, start, proposed, problems)
	}
	_ = tw.Flush()
	for _, r := range rows {
		if r.proposal == nil || len(r.proposal.Changes) == 0 {
			continue
		}
		fmt.Fprintf(out, "changes for %s (%s):\n", printable(r.svc.ID), printable(r.svc.Name))
		for _, c := range r.proposal.Changes {
			fmt.Fprintf(out, "  - %s\n", printable(c.Text))
		}
	}
}

// proposedLine is serviceType=app, the builder and the target port when the
// proposal sets it.
func proposedLine(before, after store.ServiceSettings) string {
	parts := []string{"serviceType=app"}
	str := func(p *string) string {
		if p == nil {
			return "auto"
		}
		return *p
	}
	// PROD-5: the builder is always shown, auto included.
	parts = append(parts, "builder="+printable(str(after.Builder)))
	if after.TargetPort != nil && (before.TargetPort == nil || *before.TargetPort != *after.TargetPort) {
		parts = append(parts, "targetPort="+strconv.Itoa(*after.TargetPort))
	}
	return strings.Join(parts, " ")
}

// printable replaces tabs, newlines, other control and invisible characters
// with a quoted form of the whole string, so a value never spans or forges a
// table row.
func printable(s string) string {
	for _, r := range s {
		// utf8.RuneError: an invalid byte (e.g. 0x9b, the 8-bit CSI) is quoted too (SEC-3).
		if !unicode.IsPrint(r) || r == '\t' || r == utf8.RuneError {
			return strconv.Quote(s)
		}
	}
	return s
}
