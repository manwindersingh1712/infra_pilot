package build

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"infrapilot/internal/logs"
	"infrapilot/internal/runtime"
)

// LogSink receives the lines of a build's tenant-visible log (Plan 4 Task 7).
// It is distinct from runtime.LogSink, the Write(ctx, logs.Entry) side that
// RedisSink writes through. Neither method fails the build.
//
//   - Line is tool output (the [clone], [detect], [build], [push] lines). It
//     never blocks; it counts towards the line cap; summary mode drops it.
//   - Notice is a line Infra Pilot wrote: [info], [hint], [error]. It
//     bypasses the line cap (at most maxNotices per sink) and waits at most
//     2 s for room. raw marks text that is not Infra Pilot's own (a Railpack
//     message passed through, prepare's stderr): summary mode drops it
//     (Task 7 ruling 2).
type LogSink interface {
	Line(source, msg string)
	Notice(source, msg string, raw bool)
}

// SourceBuild is the logs.Entry source of every build log line.
const SourceBuild = "build"

// Bounds of a build log (Task 7).
const (
	maxBuildLogLines = 10_000
	maxBuildLogLine  = 8 << 10
	buildLogBuffer   = 1024
	// maxNotices bounds the Notice lines of one sink (ruling 5: at most 32
	// [info]/[error] lines per attempt; [hint] lines are at most maxHints).
	maxNotices = 32 + maxHints
	// buildSinkTimeout bounds one Redis write, like runtime's sinkTimeout,
	// and one Notice's wait for room in the queue.
	buildSinkTimeout = 2 * time.Second
	// buildSinkBackoff: after a failed write, lines are skipped (and
	// counted) for this long instead of each waiting buildSinkTimeout.
	buildSinkBackoff = 5 * time.Second
	// buildSinkCloseWait bounds how long Close waits for queued lines.
	buildSinkCloseWait = 10 * time.Second

	// The sink's own notes carry "[info] " so summary mode and the API's
	// prefix filter show them (STAFF-R2-4); they hold counts only, never
	// tenant text.
	truncatedLine = "[info] build log truncated: more than 10000 lines"
)

// NopSink drops every line (no build log writer).
type NopSink struct{}

func (NopSink) Line(string, string)         {}
func (NopSink) Notice(string, string, bool) {}

// RedisSink writes build log lines as logs.Entry{Source: "build"} through a
// runtime.LogSink (*logs.Redis in the worker). Every line is scrubbed of the
// scrub values (8+ bytes, every escaped form; the repo URL credentials when
// the caller passes them through gitsrc.URLSecrets) and cut at 8 KiB.
//
// Full mode (BUILD_LOGS on): at most 10,000 Line lines per sink (one build
// attempt), then one truncation line (written at Close when the queue was
// full). Summary mode (BUILD_LOGS off, Task 7 ruling 2): Line and raw
// Notice lines are dropped; only Infra Pilot's own lines are written.
//
// Writes are async through a buffered channel (1,024 slots). A full channel
// drops Line lines and counts them; a "N lines dropped" line follows once
// there is room, or at Close. Each write is bounded by 2 s; after a failed
// write lines are skipped for 5 s and counted, and a "lost" note is written
// on recovery. A Redis failure never fails the build. Close flushes (at most
// 10 s, then the writer's context is cancelled).
type RedisSink struct {
	w            runtime.LogSink
	deploymentID string
	sc           scrubber
	now          func() time.Time
	summary      bool
	// noteSource and kind name the sink's own notes: SourceBuild and "build"
	// for a build; NewOutputSink sets them (Task 10: "predeploy", "pre-deploy").
	noteSource string
	kind       string
	backoff    time.Duration // buildSinkBackoff; tests shorten it
	closeWait  time.Duration // buildSinkCloseWait; tests shorten it

	ch     chan logs.Entry
	stop   chan struct{} // closed by Close: drain writes what is queued, then ends
	done   chan struct{} // closed when drain ends
	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.Mutex
	closed     bool
	lines      int // Line lines accepted towards maxBuildLogLines (dropped ones count)
	notices    int
	truncated  bool
	truncNoted bool // the truncation line is queued
	dropped    int  // lines dropped since the last "dropped" note
}

// NewRedisSink starts a full-mode sink for one build attempt. Call Close
// when the attempt ends.
func NewRedisSink(w runtime.LogSink, deploymentID string, scrub []string) *RedisSink {
	return newRedisSink(w, deploymentID, scrub, buildLogBuffer, false)
}

// NewSummarySink starts a summary-mode sink (BUILD_LOGS off): only Infra
// Pilot's own [info]/[hint]/[error] lines (Task 7 ruling 2).
func NewSummarySink(w runtime.LogSink, deploymentID string, scrub []string) *RedisSink {
	return newRedisSink(w, deploymentID, scrub, buildLogBuffer, true)
}

func newRedisSink(w runtime.LogSink, deploymentID string, scrub []string, buffer int, summary bool, opts ...func(*RedisSink)) *RedisSink {
	ctx, cancel := context.WithCancel(context.Background())
	s := &RedisSink{
		w: w, deploymentID: deploymentID, sc: newScrubber(scrub, nil), now: time.Now, summary: summary,
		noteSource: SourceBuild, kind: "build",
		ch: make(chan logs.Entry, buffer), stop: make(chan struct{}), done: make(chan struct{}),
		ctx: ctx, cancel: cancel, backoff: buildSinkBackoff, closeWait: buildSinkCloseWait,
	}
	for _, o := range opts { // tests: before drain starts
		o(s)
	}
	go s.drain()
	return s
}

// Summary reports whether the sink is in summary mode.
func (s *RedisSink) Summary() bool { return s.summary }

func (s *RedisSink) entry(source, msg string) logs.Entry {
	return logs.Entry{DeploymentID: s.deploymentID, Source: source, Message: msg, Timestamp: logs.FormatTime(s.now())}
}

// note is one of the sink's own notes (counts only), under noteSource and
// naming the sink's kind of log.
func (s *RedisSink) note(msg string) logs.Entry {
	if s.kind != "build" {
		msg = strings.Replace(msg, "build log", s.kind+" log", 1)
	}
	return s.entry(s.noteSource, msg)
}

// NewOutputSink starts a full-mode sink whose lines and notes go under
// source (Plan 4 Task 10: the pre-deploy command's output, source
// "predeploy", kind "pre-deploy"). Same scrubbing, caps and queue as a build
// sink.
func NewOutputSink(w runtime.LogSink, deploymentID, source, kind string, scrub []string) *RedisSink {
	return newRedisSink(w, deploymentID, scrub, buildLogBuffer, false, func(s *RedisSink) { s.noteSource, s.kind = source, kind })
}

// Line queues one line of tool output. It never blocks: with the channel
// full the line is dropped and counted.
func (s *RedisSink) Line(source, msg string) {
	if s.summary {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.truncated {
		return
	}
	if s.lines >= maxBuildLogLines {
		s.truncated = true
		s.truncNoted = s.tryLocked(s.note(truncatedLine))
		return
	}
	s.lines++
	if s.dropped > 0 && len(s.ch) < cap(s.ch)-1 {
		n := s.dropped
		s.dropped = 0
		s.tryLocked(s.note(droppedNote(n)))
	}
	s.tryLocked(s.entry(source, truncateBytes(s.sc.text(msg), maxBuildLogLine)))
}

// Notice queues one of Infra Pilot's own lines. It bypasses the line cap
// (at most maxNotices per sink) and waits at most 2 s for room, outside the
// lock. Summary mode drops raw ones.
func (s *RedisSink) Notice(source, msg string, raw bool) {
	if raw && s.summary {
		return
	}
	s.mu.Lock()
	if s.closed || s.notices >= maxNotices {
		s.mu.Unlock()
		return
	}
	s.notices++
	e := s.entry(source, truncateBytes(s.sc.text(msg), maxBuildLogLine))
	s.mu.Unlock()
	if !s.send(e) {
		s.mu.Lock()
		s.dropped++
		s.mu.Unlock()
	}
}

// send waits at most buildSinkTimeout for room. ch is never closed, so a
// send racing Close cannot panic; such a line may be lost.
func (s *RedisSink) send(e logs.Entry) bool {
	t := time.NewTimer(buildSinkTimeout)
	defer t.Stop()
	select {
	case s.ch <- e:
		return true
	case <-t.C:
		return false
	}
}

func droppedNote(n int) string { return fmt.Sprintf("[info] %d build log lines dropped", n) }

func lostNote(n int) string {
	return fmt.Sprintf("[info] %d build log lines lost (log store unavailable)", n)
}

// tryLocked queues e without blocking; a full channel counts it as dropped.
func (s *RedisSink) tryLocked(e logs.Entry) bool {
	select {
	case s.ch <- e:
		return true
	default:
		s.dropped++
		return false
	}
}

func (s *RedisSink) drain() {
	defer close(s.done)
	var failedUntil time.Time
	skipped := 0 // lines skipped while the store was failing (STAFF-4)
	write := func(e logs.Entry) bool {
		ctx, cancel := context.WithTimeout(s.ctx, buildSinkTimeout)
		defer cancel()
		return s.w.Write(ctx, e) == nil
	}
	handle := func(e logs.Entry) {
		if s.ctx.Err() != nil || time.Now().Before(failedUntil) {
			skipped++
			return
		}
		if skipped > 0 {
			if !write(s.note(lostNote(skipped))) {
				failedUntil = time.Now().Add(s.backoff)
				skipped++
				return
			}
			skipped = 0
		}
		if !write(e) {
			failedUntil = time.Now().Add(s.backoff)
			skipped++
		}
	}
	for {
		select {
		case e := <-s.ch:
			handle(e)
		case <-s.stop:
			for {
				select {
				case e := <-s.ch:
					handle(e)
				default:
					return
				}
			}
		}
	}
}

// Close queues the pending truncation and "dropped" notes, stops accepting
// lines and waits at most 10 s for the queue; then it cancels the writes
// still running, so nothing outlives the attempt for long (STAFF-5). The
// notes are sent outside the lock. Safe to call more than once.
func (s *RedisSink) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	var notes []logs.Entry
	if s.truncated && !s.truncNoted {
		notes = append(notes, s.note(truncatedLine))
	}
	if s.dropped > 0 {
		notes = append(notes, s.note(droppedNote(s.dropped)))
		s.dropped = 0
	}
	s.mu.Unlock()
	for _, e := range notes {
		s.send(e)
	}
	close(s.stop)
	t := time.NewTimer(s.closeWait)
	defer t.Stop()
	select {
	case <-s.done:
	case <-t.C:
		s.cancel()
		<-s.done
	}
	s.cancel()
}

// maxRawBuildLine caps one raw output line before scrubbing. A longer line
// is replaced by omittedLine as a whole: a cut could leave part of a secret
// that no scrubber form matches (like runtime's tail(), Task 6 SEC-R2-1).
// Lines up to the cap are scrubbed whole and then cut at 8 KiB by the sink.
const (
	maxRawBuildLine = 64 << 10
	omittedLine     = "(line longer than 64 KiB omitted)"
)

// stepWriter is the io.Writer a build step's output goes to: it splits the
// output into lines ("\n" or "\r"), scrubs each with the build's scrubber
// (variable values, token, repo URL credentials, cache-key, secrets-hash,
// worker paths) and sends "<prefix> <line>" to the sink. Empty lines are
// skipped. Not safe for concurrent writes (RunStream serialises them).
type stepWriter struct {
	sink   LogSink
	source string
	prefix string // "" writes the line alone
	sc     *scrubber
	buf    []byte
	over   bool // the current line passed maxRawBuildLine
}

func newStepWriter(sink LogSink, prefix string, sc *scrubber) *stepWriter {
	return &stepWriter{sink: sink, source: SourceBuild, prefix: prefix, sc: sc}
}

// NewOutputWriter is a build step's line writer for other output (Plan 4
// Task 10: the pre-deploy command): lines split on "\n" or "\r", each
// scrubbed of the scrub values (8+ bytes, every escaped form), empty lines
// skipped, a line over 64 KiB replaced by a note, sent to sink as Line(source,
// line) without a prefix. Close sends a last line without a newline.
func NewOutputWriter(sink LogSink, source string, scrub []string) io.WriteCloser {
	sc := newScrubber(scrub, nil)
	return &stepWriter{sink: sink, source: source, sc: &sc}
}

// line is prefix + " " + msg, or msg without a prefix.
func (w *stepWriter) line(msg string) string {
	if w.prefix == "" {
		return msg
	}
	return w.prefix + " " + msg
}

func (w *stepWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := indexEOL(p)
		if i < 0 {
			w.add(p)
			break
		}
		w.add(p[:i])
		w.flush()
		p = p[i+1:]
	}
	return n, nil
}

func indexEOL(p []byte) int {
	for i, c := range p {
		if c == '\n' || c == '\r' {
			return i
		}
	}
	return -1
}

func (w *stepWriter) add(p []byte) {
	if w.over {
		return
	}
	if len(w.buf)+len(p) > maxRawBuildLine {
		w.over, w.buf = true, w.buf[:0]
		return
	}
	w.buf = append(w.buf, p...)
}

// flush sends the pending line, if any.
func (w *stepWriter) flush() {
	switch {
	case w.over:
		w.sink.Line(w.source, w.line(omittedLine))
	case len(w.buf) > 0:
		if line := w.sc.text(string(w.buf)); strings.TrimSpace(line) != "" {
			w.sink.Line(w.source, w.line(line))
		}
	}
	w.over, w.buf = false, w.buf[:0]
}

// Close sends a last line without a newline.
func (w *stepWriter) Close() error {
	w.flush()
	return nil
}
