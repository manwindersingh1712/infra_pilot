package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/logs"
)

// fakeLogWriter is a runtime.LogSink that records entries. block, when set,
// stalls every Write until it is closed; err fails every Write.
type fakeLogWriter struct {
	mu      sync.Mutex
	entries []logs.Entry
	block   chan struct{}
	err     error
}

func (f *fakeLogWriter) Write(ctx context.Context, e logs.Entry) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	f.entries = append(f.entries, e)
	f.mu.Unlock()
	return nil
}

func (f *fakeLogWriter) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.entries))
	for i, e := range f.entries {
		out[i] = e.Message
	}
	return out
}

// 12,000 lines: 10,000 kept, then one truncation line.
func TestRedisSinkCapsLines(t *testing.T) {
	w := &fakeLogWriter{}
	s := newRedisSink(w, "dep1", nil, 20_000, false)
	for i := range 12_000 {
		s.Line(SourceBuild, fmt.Sprintf("[build] line %d", i))
	}
	s.Close()
	got := w.messages()
	if len(got) != 10_001 || got[9_999] != "[build] line 9999" || got[10_000] != truncatedLine {
		t.Fatalf("%d lines, last %q", len(got), got[len(got)-1])
	}
	w.mu.Lock()
	e := w.entries[0]
	w.mu.Unlock()
	if e.DeploymentID != "dep1" || e.Source != "build" || e.Timestamp == "" {
		t.Fatalf("entry = %+v", e)
	}
}

// Review Focus 4: a value of 8+ bytes is masked; "true" (4 bytes) is not, and
// the word survives. A line is cut at 8 KiB after scrubbing.
func TestRedisSinkScrubsAndCuts(t *testing.T) {
	w := &fakeLogWriter{}
	s := NewRedisSink(w, "dep1", []string{"s3cret-value-42", "true"})
	s.Line(SourceBuild, "[build] token=s3cret-value-42 enabled=true")
	s.Line(SourceBuild, strings.Repeat("é", 5000))
	s.Close()
	got := w.messages()
	if got[0] != "[build] token=[redacted] enabled=true" {
		t.Fatalf("line = %q", got[0])
	}
	if len(got[1]) > maxBuildLogLine || !strings.HasSuffix(got[1], "é") {
		t.Fatalf("cut line of %d bytes", len(got[1]))
	}
}

// A repo token in a git error line is masked (URL credentials go in as
// scrub values through urlSecrets / gitsrc.URLSecrets).
func TestRedisSinkMasksRepoToken(t *testing.T) {
	w := &fakeLogWriter{}
	s := NewRedisSink(w, "dep1", urlSecrets("https://x-access-token:ghp_abcdefgh12345@github.com/o/r"))
	s.Line(SourceBuild, "[clone] fatal: unable to access 'https://x-access-token:ghp_abcdefgh12345@github.com/o/r/': ghp_abcdefgh12345")
	s.Close()
	if got := w.messages()[0]; strings.Contains(got, "ghp_abcdefgh12345") {
		t.Fatalf("token survived: %q", got)
	}
}

// A stalled Redis: Line never blocks, lines past the buffer are dropped and
// counted, and a "dropped" line follows.
func TestRedisSinkDropsWhenFullAndNeverBlocks(t *testing.T) {
	w := &fakeLogWriter{block: make(chan struct{})}
	s := newRedisSink(w, "dep1", nil, 4, false)
	done := make(chan struct{})
	go func() {
		for i := range 100 {
			s.Line(SourceBuild, fmt.Sprintf("line %d", i))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Line blocked on a stalled sink")
	}
	close(w.block)
	s.Close()
	got := w.messages()
	last := got[len(got)-1]
	if !strings.HasPrefix(last, "[info] ") || !strings.HasSuffix(last, "build log lines dropped") || len(got) > 7 {
		t.Fatalf("got %q", got)
	}
	var n int
	if _, err := fmt.Sscanf(last, "[info] %d build log lines dropped", &n); err != nil || n+len(got)-1 != 100 {
		t.Fatalf("dropped %d + kept %d != 100 (%v)", n, len(got)-1, err)
	}
}

// A Redis error never surfaces: Line and Close return normally.
func TestRedisSinkRedisErrorIsIgnored(t *testing.T) {
	w := &fakeLogWriter{err: errors.New("redis down")}
	s := NewRedisSink(w, "dep1", nil)
	s.Line(SourceBuild, "x")
	s.Close()
	s.Close()
	s.Line(SourceBuild, "after close") // no panic
}

// recordSink is a LogSink that keeps lines, for builder tests.
type recordSink struct {
	mu    sync.Mutex
	lines []string
	raw   []string
}

func (r *recordSink) Line(source, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, source+": "+msg)
}

// Notice records like Line; raw ones are also listed in r.raw.
func (r *recordSink) Notice(source, msg string, raw bool) {
	r.Line(source, msg)
	if raw {
		r.mu.Lock()
		r.raw = append(r.raw, msg)
		r.mu.Unlock()
	}
}

func (r *recordSink) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

func TestStepWriterSplitsPrefixesScrubs(t *testing.T) {
	r := &recordSink{}
	sc := newScrubber([]string{"value-of-secret"}, []scrubPath{{Path: "/w/dep/repo", Label: "<repo>"}})
	w := newStepWriter(r, "[build]", &sc)
	_, _ = w.Write([]byte("#1 load /w/dep/repo/Dockerfile\n#2 echo value-of-"))
	_, _ = w.Write([]byte("secret\r\n\n   \n#3 partial"))
	_, _ = w.Write([]byte(strings.Repeat("x", maxRawBuildLine+1) + "\nok"))
	_ = w.Close()
	want := []string{
		"build: [build] #1 load <repo>/Dockerfile",
		"build: [build] #2 echo [redacted]",
	}
	// "#3 partial" runs on into the over-long line: the whole line is omitted.
	got := r.all()
	if len(got) != 4 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %q", got)
	}
	if got[2] != "build: [build] "+omittedLine || got[3] != "build: [build] ok" {
		t.Fatalf("got %q", got[2:])
	}
}

// flakyWriter fails its first n writes, then records.
type flakyWriter struct {
	fakeLogWriter
	mu    sync.Mutex
	fails int
}

func (f *flakyWriter) Write(ctx context.Context, e logs.Entry) error {
	f.mu.Lock()
	if f.fails > 0 {
		f.fails--
		f.mu.Unlock()
		return errors.New("redis down")
	}
	f.mu.Unlock()
	return f.fakeLogWriter.Write(ctx, e)
}

func fast(s *RedisSink) { s.backoff, s.closeWait = 50*time.Millisecond, 200*time.Millisecond }

// Ruling 5 / STAFF-6: after the line cap, Notice lines ([error], [info])
// still land, and the truncation line is there.
func TestRedisSinkNoticeBypassesCap(t *testing.T) {
	w := &fakeLogWriter{}
	s := newRedisSink(w, "dep1", nil, 20_000, false)
	for i := range 10_005 {
		s.Line(SourceBuild, fmt.Sprintf("[build] %d", i))
	}
	s.Notice(SourceBuild, "[error] The build failed.", false)
	s.Close()
	got := w.messages()
	if got[len(got)-1] != "[error] The build failed." || !slices.Contains(got, truncatedLine) {
		t.Fatalf("tail %q", got[len(got)-3:])
	}
}

// STAFF-6: the truncation line is written at Close when the queue was full
// when the cap was reached; Notice waits (bounded) for room.
func TestRedisSinkTruncationNoteAtClose(t *testing.T) {
	w := &fakeLogWriter{block: make(chan struct{})}
	s := newRedisSink(w, "dep1", nil, 2, false, fast)
	for i := range maxBuildLogLines + 1 {
		s.Line(SourceBuild, fmt.Sprintf("l%d", i))
	}
	go func() { time.Sleep(100 * time.Millisecond); close(w.block) }()
	s.Notice(SourceBuild, "[error] x", false) // waits for room, then lands
	s.Close()
	got := w.messages()
	if !slices.Contains(got, "[error] x") || !slices.Contains(got, truncatedLine) {
		t.Fatalf("got %q", got)
	}
}

// STAFF-4: lines skipped while the store fails are counted and noted on
// recovery.
func TestRedisSinkLostNoteOnRecovery(t *testing.T) {
	w := &flakyWriter{fails: 1}
	s := newRedisSink(w, "dep1", nil, 100, false, fast)
	s.Line(SourceBuild, "a") // fails
	s.Line(SourceBuild, "b") // skipped during the backoff
	time.Sleep(150 * time.Millisecond)
	s.Line(SourceBuild, "c")
	s.Close()
	got := w.messages()
	if len(got) != 2 || got[0] != lostNote(2) || got[1] != "c" {
		t.Fatalf("got %q", got)
	}
}

// STAFF-5: Close does not wait forever for a hung store, and Line during
// Close does not block.
func TestRedisSinkCloseBounded(t *testing.T) {
	w := &fakeLogWriter{block: make(chan struct{})}
	defer close(w.block)
	s := newRedisSink(w, "dep1", nil, 10, false, fast)
	for range 20 {
		s.Line(SourceBuild, "x")
	}
	start := time.Now()
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	go func() {
		for range 100 {
			s.Line(SourceBuild, "y")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("Close took %s", time.Since(start))
	}
}

// Ruling 2: summary mode keeps only Infra Pilot's own lines.
func TestSummarySinkDropsToolOutputAndRawHints(t *testing.T) {
	w := &fakeLogWriter{}
	s := NewSummarySink(w, "dep1", nil)
	s.Line(SourceBuild, "[build] #7 http://169.254.169.254 says SECRET")
	s.Notice(SourceBuild, "[hint] warn: http://169.254.169.254 says SECRET", true)
	s.Notice(SourceBuild, "[hint] No lockfile found.", false)
	s.Notice(SourceBuild, "[error] The build failed. [build_failed]", false)
	s.Close()
	if got := w.messages(); !slices.Equal(got, []string{"[hint] No lockfile found.", "[error] The build failed. [build_failed]"}) {
		t.Fatalf("got %q", got)
	}
	d := &fakeLogWriter{}
	full := NewRedisSink(d, "dep1", nil)
	full.Notice(SourceBuild, "[hint] warn: raw", true)
	full.Close()
	if got := d.messages(); len(got) != 1 {
		t.Fatalf("full mode dropped a raw hint: %q", got)
	}
}

// STAFF-R2-4: a summary sink writes its own notes (they are Infra Pilot's
// text, "[info] "-prefixed), so production explains a gap.
func TestSummarySinkWritesItsNotes(t *testing.T) {
	w := &flakyWriter{fails: 1}
	s := newRedisSink(w, "dep1", nil, 100, true, fast)
	s.Notice(SourceBuild, "[info] a", false) // fails
	s.Notice(SourceBuild, "[info] b", false) // skipped during the backoff
	time.Sleep(150 * time.Millisecond)
	s.Notice(SourceBuild, "[error] c", false)
	s.Close()
	got := w.messages()
	if len(got) != 2 || got[0] != lostNote(2) || !strings.HasPrefix(got[0], "[info] ") || got[1] != "[error] c" {
		t.Fatalf("got %q", got)
	}
	for _, n := range []string{truncatedLine, droppedNote(3), lostNote(3)} {
		if !strings.HasPrefix(n, "[info] ") {
			t.Fatalf("note without prefix: %q", n)
		}
	}
}

// Plan 4 Task 10: the pre-deploy output sink. Lines and the sink's own notes
// go under its source; values are scrubbed; no prefix; summary mode does not
// apply.
func TestOutputSinkAndWriter(t *testing.T) {
	w := &fakeLogWriter{}
	s := NewOutputSink(w, "dep1", "predeploy", "pre-deploy", []string{"db-password-123"})
	if s.Summary() {
		t.Fatal("an output sink is never in summary mode")
	}
	out := NewOutputWriter(s, "predeploy", []string{"db-password-123"})
	_, _ = out.Write([]byte("connecting with db-password-123\n\nmigrated 3\rpartial"))
	_ = out.Close()
	s.Notice("predeploy", "[error] The pre-deploy command failed. [predeploy_failed]", false)
	s.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	var got []string
	for _, e := range w.entries {
		if e.Source != "predeploy" || e.DeploymentID != "dep1" {
			t.Fatalf("entry %+v", e)
		}
		got = append(got, e.Message)
	}
	want := []string{"connecting with [redacted]", "migrated 3", "partial", "[error] The pre-deploy command failed. [predeploy_failed]"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}

	// Notes name the kind of log and use the sink's source.
	w2 := &fakeLogWriter{}
	s2 := newRedisSink(w2, "dep1", nil, 20_000, false, func(s *RedisSink) { s.noteSource, s.kind = "predeploy", "pre-deploy" })
	for i := range maxBuildLogLines + 5 {
		s2.Line("predeploy", fmt.Sprintf("l%d", i))
	}
	s2.Close()
	w2.mu.Lock()
	defer w2.mu.Unlock()
	last := w2.entries[len(w2.entries)-1]
	if last.Source != "predeploy" || last.Message != "[info] pre-deploy log truncated: more than 10000 lines" {
		t.Fatalf("last %+v", last)
	}
}
