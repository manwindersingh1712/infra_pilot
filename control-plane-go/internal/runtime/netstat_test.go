package runtime

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Shaped like a busybox:1.36 capture: a LISTEN socket on 0.0.0.0:3000, a
// TIME_WAIT client socket to 3000 and an ESTABLISHED socket on 3000.
const procNetTCP = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 4306434 1 00000000047d3925 100 0 0 10 0
   1: 0100007F:A6E3 0100007F:0BB8 06 00000000:00000000 03:0000176F 00000000     0        0 0 3 000000008a57b1b7
   2: 0A000005:0BB8 0A000009:D431 01 00000000:00000000 00:00000000 00000000     0        0 4306499 1 0000000000000000 20 4 30 10 -1
`

const procNetTCP6 = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 4310212 1 00000000cb03cb56 100 0 0 10 0
`

func TestParseProcNetTCP(t *testing.T) {
	for _, c := range []struct {
		name, in string
		want     []int
	}{
		{"v4 listen, established ignored", procNetTCP, []int{3000}},
		{"v6 :::8080", procNetTCP6, []int{8080}},
		{"both, sorted", procNetTCP6 + procNetTCP, []int{3000, 8080}},
		{"duplicate across v4 and v6", procNetTCP + strings.ReplaceAll(procNetTCP6, ":1F90", ":0BB8"), []int{3000}},
		{"empty", "", []int{}},
		{"garbage", "hello\n0: zz:0BB8 00000000:0000 0A\n0: 00000000:0BB8\n\x00\x01:\n", []int{}},
		{"bad address length", "0: 0000000:0BB8 00000000:0000 0A\n", []int{}},
		{"bad port length", "0: 00000000:BB8 00000000:0000 0A\n0: 00000000:00BB8 00000000:0000 0A\n", []int{}},
		{"port 0", "0: 00000000:0000 00000000:0000 0A\n", []int{}},
		{"port 65535", "0: 00000000:FFFF 00000000:0000 0A\n", []int{65535}},
		{"lower-case hex", "0: 0500000a:1f90 00000000:0000 0A\n", []int{8080}},
		// Docker's embedded DNS on every user-defined network (real capture).
		{"docker DNS 127.0.0.11 skipped", "0: 0B00007F:9F0B 00000000:0000 0A\n", []int{}},
		{"127.0.0.1 skipped", "0: 0100007F:0BB8 00000000:0000 0A\n", []int{}},
		{"::1 skipped", "0: 00000000000000000000000001000000:0BB8 00000000000000000000000000000000:0000 0A\n", []int{}},
		{"::ffff:127.0.0.1 skipped", "0: 0000000000000000FFFF00000100007F:0BB8 00000000000000000000000000000000:0000 0A\n", []int{}},
		{"::ffff:10.0.0.5 kept", "0: 0000000000000000FFFF00000500000A:0BB8 00000000000000000000000000000000:0000 0A\n", []int{3000}},
		{"10.0.0.5 kept", "0: 0500000A:0BB8 00000000:0000 0A\n", []int{3000}},
		{"sign in hex", "0: +500000A:0BB8 00000000:0000 0A\n0: 0500000A:+BB8 00000000:0000 0A\n", []int{}},
		{"state is not LISTEN", "0: 00000000:0BB8 00000000:0000 0a\n0: 00000000:0BB9 00000000:0000 07\n", []int{}},
		{"no sl colon", "0 00000000:0BB8 00000000:0000 0A\n", []int{}},
		{"CRLF and no trailing newline", "0: 00000000:0050 00000000:0000 0A\r\n1: 00000000:01BB 00000000:0000 0A", []int{80, 443}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ParseProcNetTCP(c.in); !slices.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestParseProcNetTCPCapsThePortCount(t *testing.T) {
	var b strings.Builder
	for p := 1000 + maxListeningPorts*2; p > 1000; p-- { // descending: the result is still sorted
		fmt.Fprintf(&b, "%d: 00000000:%04X 00000000:0000 0A\n", p, p)
	}
	got := ParseProcNetTCP(b.String())
	if len(got) != maxListeningPorts || got[0] != 1001 || !slices.IsSorted(got) {
		t.Fatalf("got %d ports starting %v", len(got), got[:min(3, len(got))])
	}
}

// Task 9 fix round (PROD-2): loopback sockets come back apart, for the
// failure text only; Docker's DNS (127.0.0.11, also as ::ffff:127.0.0.11)
// is in neither list.
func TestParseListeningLoopback(t *testing.T) {
	in := "0: 0B00007F:9F0B 00000000:0000 0A\n" + // 127.0.0.11:40715 (Docker DNS)
		"1: 0000000000000000FFFF00000B00007F:0050 00000000000000000000000000000000:0000 0A\n" + // ::ffff:127.0.0.11:80
		"2: 0100007F:1F40 00000000:0000 0A\n" + // 127.0.0.1:8000
		"3: 0100007F:1F40 00000000:0000 0A\n" + // duplicate
		"4: 00000000000000000000000001000000:0BB8 00000000000000000000000000000000:0000 0A\n" + // [::1]:3000
		"5: 0000000000000000FFFF00000100007F:2382 00000000000000000000000000000000:0000 0A\n" + // ::ffff:127.0.0.1:9090 → 127.0.0.1:9090
		"6: 0200007F:0050 00000000:0000 0A\n" + // 127.0.0.2:80
		"7: 0100007F:1F41 0100007F:0000 01\n" + // not LISTEN
		"8: 00000000:1F90 00000000:0000 0A\n" // 0.0.0.0:8080 (reachable)
	l := ParseListening(in)
	if !slices.Equal(l.Ports, []int{8080}) {
		t.Fatalf("ports %v", l.Ports)
	}
	if got := fmt.Sprint(l.Loopback); got != "[127.0.0.1:8000 127.0.0.1:9090 127.0.0.2:80 [::1]:3000]" {
		t.Fatalf("loopback %s", got)
	}
	if !slices.Equal(ParseProcNetTCP(in), l.Ports) {
		t.Fatal("ParseProcNetTCP must equal ParseListening(...).Ports")
	}
	var b strings.Builder
	for p := 1; p <= maxListeningPorts+10; p++ {
		fmt.Fprintf(&b, "%d: 0100007F:%04X 00000000:0000 0A\n", p, p)
	}
	if l := ParseListening(b.String()); len(l.Loopback) != maxListeningPorts || l.Loopback[0].Port() != 1 {
		t.Fatalf("loopback cap: %d", len(l.Loopback))
	}
}
