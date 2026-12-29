package svcconfig

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fill repeats unit until the file is close to size bytes, then appends tail.
func fill(unit, tail string, size int) string {
	return strings.Repeat(unit, (size-len(tail))/len(unit)) + tail
}

// tomlKey returns a distinct lowercase key for i (no '.', '=' or brackets).
func tomlKey(i int) string {
	k := []byte{}
	for {
		k = append(k, byte('a'+i%26))
		i /= 26
		if i == 0 {
			return string(k)
		}
	}
}

// deepHeaderManyKeys is a 64 KiB railway.toml: one table header 511 dots deep
// (within the '.' bound) followed by distinct short keys until the file is
// full (SEC-4).
func deepHeaderManyKeys() string {
	var b strings.Builder
	b.WriteString("[" + strings.Repeat("a.", maxTOMLStructure-1) + "b]\n")
	for i := 0; ; i++ {
		line := tomlKey(i) + "=1\n"
		if b.Len()+len(line) > maxConfigBytes {
			return b.String()
		}
		b.WriteString(line)
	}
}

// SEC-1: BurntSushi/toml is quadratic in nesting depth (a 64 KiB dotted key
// took ~17 GB of heap and ~20 s). A file with too much structure is refused
// before it reaches the decoder, quickly and with bounded allocation.
func TestLoadRepoConfigTooComplex(t *testing.T) {
	const kib = 1 << 10
	cases := []struct {
		name, file, body string
		wantErr          string
	}{
		{"toml dotted key 8 KiB", FileRailwayTOML, fill("a.", "b=1\n", 8*kib), "railway.toml: config file too complex"},
		{"toml dotted key 64 KiB", FileRailwayTOML, fill("a.", "b=1\n", maxConfigBytes), "railway.toml: config file too complex"},
		{"toml inline tables 64 KiB", FileRailwayTOML,
			"x = " + strings.Repeat("{a=", (maxConfigBytes-16)/4) + "1" + strings.Repeat("}", (maxConfigBytes-16)/4) + "\n",
			"railway.toml: config file too complex"},
		{"toml unclosed inline tables 64 KiB", FileRailwayTOML, "x = " + fill("{a=", "", maxConfigBytes-8), "railway.toml: config file too complex"},
		{"toml table header 64 KiB", FileRailwayTOML, "[" + fill("a.", "b]\n", maxConfigBytes-8), "railway.toml: config file too complex"},
		{"toml nested arrays 64 KiB", FileRailwayTOML, "x = " + fill("[", "", maxConfigBytes-8), "railway.toml: config file too complex"},
		// encoding/json has its own depth limit (10000); these fail fast as
		// invalid JSON without a structure count.
		{"json nested arrays 64 KiB", FileRailwayJSON, fill("[", "", maxConfigBytes), "railway.json: invalid JSON"},
		{"json nested objects 64 KiB", FileRailwayJSON, fill(`{"a":`, "", maxConfigBytes), "railway.json: invalid JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if len(c.body) > maxConfigBytes {
				t.Fatalf("fixture is %d bytes", len(c.body))
			}
			root := repoWith(t, map[string]string{c.file: c.body})
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			_, err := LoadRepoConfig(root)
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			alloc := after.TotalAlloc - before.TotalAlloc
			t.Logf("%s: %v, %d KiB allocated", c.name, elapsed, alloc>>10)
			if !errors.Is(err, ErrInvalid) || err.Error() != c.wantErr {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if alloc > 50<<20 {
				t.Fatalf("allocated %d MiB, want < 50 MiB", alloc>>20)
			}
			if elapsed > time.Second {
				t.Fatalf("took %v, want < 1s", elapsed)
			}
		})
	}
}

// SEC-4: the decode cost is depth × number of keys. A 511-dot table header
// passes the '.' bound, and ~10k short keys under it cost 0.45-1.3 GB of
// allocation to decode, so the '=' count is bounded too.
func TestLoadRepoConfigTooManyKeys(t *testing.T) {
	body := deepHeaderManyKeys()
	if len(body) > maxConfigBytes || len(body) < maxConfigBytes-8 {
		t.Fatalf("fixture is %d bytes", len(body))
	}
	root := repoWith(t, map[string]string{FileRailwayTOML: body})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	_, err := LoadRepoConfig(root)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("deep header + %d keys: %v, %d KiB allocated", strings.Count(body, "="), elapsed, alloc>>10)
	if !errors.Is(err, ErrInvalid) || err.Error() != "railway.toml: config file too complex" {
		t.Fatalf("err = %v", err)
	}
	if alloc > 5<<20 {
		t.Fatalf("allocated %d KiB, want < 5 MiB", alloc>>10)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("took %v, want < 100ms", elapsed)
	}
}

// A real railway.toml, and one with structure right at the bounds, still load.
func TestLoadRepoConfigTOMLWithinBounds(t *testing.T) {
	var b strings.Builder
	b.WriteString(fullRailwayTOML)
	// fullRailwayTOML has 3 dots ("railway.com", "railway.schema.json") and
	// 2 headers; fill up to exactly maxTOMLStructure of each kind.
	dots := strings.Count(fullRailwayTOML, ".")
	brackets := strings.Count(fullRailwayTOML, "[") + strings.Count(fullRailwayTOML, "{")
	b.WriteString("[x]\n")
	brackets++
	b.WriteString("k = \"" + strings.Repeat(".", maxTOMLStructure-dots) + "\"\n")
	b.WriteString("l = \"" + strings.Repeat("[", maxTOMLStructure-brackets) + "\"\n")
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{FileRailwayTOML: b.String()}))
	if err != nil {
		t.Fatalf("a file at the structure bounds must load: %v", err)
	}
	if want := wantFull(FileRailwayTOML); cfg.StartCommand == nil || *cfg.StartCommand != *want.StartCommand {
		t.Fatalf("got %+v", cfg)
	}

	// The deepest dotted key still accepted decodes cheaply.
	deep := repoWith(t, map[string]string{FileRailwayTOML: strings.Repeat("a.", maxTOMLStructure) + "b=1\n"})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	cfg, err = LoadRepoConfig(deep)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	t.Logf("%d-deep dotted key: %v, %d KiB allocated", maxTOMLStructure, elapsed, (after.TotalAlloc-before.TotalAlloc)>>10)
	if err != nil || !reflect.DeepEqual(cfg.Ignored, []string{"a"}) {
		t.Fatalf("cfg = %+v, err = %v", cfg, err)
	}
	if after.TotalAlloc-before.TotalAlloc > 50<<20 || elapsed > time.Second {
		t.Fatalf("too costly: %v, %d MiB", elapsed, (after.TotalAlloc-before.TotalAlloc)>>20)
	}

	// SEC-4: a file with exactly maxTOMLStructure '=' loads; one more is
	// refused.
	var eq strings.Builder
	eq.WriteString(fullRailwayTOML)
	eq.WriteString("[x]\n")
	for i := strings.Count(fullRailwayTOML, "="); i < maxTOMLStructure; i++ {
		eq.WriteString(tomlKey(i) + " = 1\n")
	}
	if n := strings.Count(eq.String(), "="); n != maxTOMLStructure {
		t.Fatalf("fixture has %d '=', want %d", n, maxTOMLStructure)
	}
	cfg, err = LoadRepoConfig(repoWith(t, map[string]string{FileRailwayTOML: eq.String()}))
	if err != nil || cfg.StartCommand == nil {
		t.Fatalf("a file with %d '=' must load: cfg = %+v, err = %v", maxTOMLStructure, cfg, err)
	}
	_, err = LoadRepoConfig(repoWith(t, map[string]string{FileRailwayTOML: eq.String() + "zzzzz = 1\n"}))
	if !errors.Is(err, ErrInvalid) || err.Error() != "railway.toml: config file too complex" {
		t.Fatalf("%d '=': err = %v", maxTOMLStructure+1, err)
	}

	// One more dot, or one more bracket, is refused.
	for _, extra := range []string{"m = \".\"\n", "m = \"{\"\n"} {
		_, err := LoadRepoConfig(repoWith(t, map[string]string{FileRailwayTOML: b.String() + extra}))
		if !errors.Is(err, ErrInvalid) || err.Error() != "railway.toml: config file too complex" {
			t.Fatalf("extra %q: err = %v", extra, err)
		}
	}
}
