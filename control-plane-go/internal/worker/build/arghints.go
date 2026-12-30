package build

import (
	"bufio"
	"io"
	"os"
	"slices"
	"strings"
)

// maxDockerfileScan bounds how much of a Dockerfile argHints reads.
const maxDockerfileScan = 1 << 20

// argHints is the Task 6 PROD-1 hint: for each `ARG K` in the Dockerfile
// whose K is one of the service's variable names (keys, valid names only),
// one hint naming the key, never the value. Builds get variables as BuildKit
// secrets, not build args, so such an ARG is empty. The Dockerfile is read
// through the os.Root (a regular file was checked by the caller; Lstat again
// here), at most 1 MiB; any read problem gives no hints.
func argHints(root *os.Root, dockerfile string, keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	fi, err := root.Lstat(dockerfile)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	f, err := root.Open(dockerfile)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var hints []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(io.LimitReader(f, maxDockerfileScan))
	sc.Buffer(make([]byte, 0, 64<<10), maxDockerfileScan)
	for sc.Scan() {
		for _, name := range argNames(sc.Text()) {
			if seen[name] || !slices.Contains(keys, name) {
				continue
			}
			seen[name] = true
			hints = append(hints, "`"+name+"` is a service variable, but builds get variables as secrets, not build args, so `ARG "+name+
				"` is empty. Use `RUN --mount=type=secret,id="+name+",env="+name+" <cmd>` (with `# syntax=docker/dockerfile:1`).")
		}
	}
	return hints
}

// argNames are the names an ARG instruction line declares ("ARG A B=1" →
// A, B); nil for any other line. The keyword is case-insensitive.
func argNames(line string) []string {
	f := strings.Fields(line)
	if len(f) < 2 || !strings.EqualFold(f[0], "ARG") {
		return nil
	}
	var names []string
	for _, tok := range f[1:] {
		name, _, _ := strings.Cut(tok, "=")
		if name == "" || strings.HasPrefix(name, "#") || name == "\\" {
			break
		}
		names = append(names, name)
	}
	return names
}
