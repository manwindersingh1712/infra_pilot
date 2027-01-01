package runtime

import (
	"encoding/binary"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// maxListeningPorts bounds each list ParseListening returns. The table comes
// from a tenant's network namespace, so its size is the tenant's choice.
const maxListeningPorts = 64

// tcpListen is the LISTEN state in /proc/net/tcp and /proc/net/tcp6.
const tcpListen = "0A"

// dockerDNS is the address of Docker's embedded DNS resolver. It listens on
// a random TCP port in every container on a user-defined network.
var dockerDNS = netip.AddrFrom4([4]byte{127, 0, 0, 11})

// Listening is what a container listens on (Plan 4 Task 9).
type Listening struct {
	// Ports are the reachable LISTEN ports (any address but loopback),
	// sorted, without duplicates: the only discovery candidates.
	Ports []int
	// Loopback are the sockets bound to a loopback address (Docker's DNS
	// left out), sorted, without duplicates. Nothing outside the container
	// can reach them: they are never routed to and serve only to explain a
	// failed health check ("listens only on 127.0.0.1:8000").
	Loopback []netip.AddrPort
}

// ParseListening reads the content of /proc/net/tcp and /proc/net/tcp6
// (either or both, concatenated). Each list holds at most maxListeningPorts
// entries (the lowest). Header lines and anything that is not a well-formed
// socket line are ignored: the content describes tenant sockets and is data
// only.
func ParseListening(content string) Listening {
	seen := map[int]bool{}
	loop := map[netip.AddrPort]bool{}
	for line := range strings.Lines(content) {
		f := strings.Fields(line)
		// "sl:" local_address rem_address st ...
		if len(f) < 4 || !strings.HasSuffix(f[0], ":") || f[3] != tcpListen {
			continue
		}
		addr, port, ok := localAddrPort(f[1])
		switch a := addr.Unmap(); {
		case !ok || a == dockerDNS:
		case a.IsLoopback():
			loop[netip.AddrPortFrom(a, uint16(port))] = true // #nosec G115 -- localAddrPort parses a 4-hex-digit field, 0..65535
		default:
			seen[port] = true
		}
	}
	ports := slices.Sorted(maps.Keys(seen))
	lb := slices.SortedFunc(maps.Keys(loop), func(x, y netip.AddrPort) int { return x.Compare(y) })
	return Listening{Ports: ports[:min(len(ports), maxListeningPorts)], Loopback: lb[:min(len(lb), maxListeningPorts)]}
}

// ParseProcNetTCP returns ParseListening's reachable ports: loopback-bound
// sockets are left out (nothing outside the container can reach them).
func ParseProcNetTCP(content string) []int { return ParseListening(content).Ports }

// localAddrPort reads "<hex address>:<hex port>". The kernel prints an IPv4
// address as one 32-bit word (8 hex digits) and an IPv6 address as four (32),
// each in the Docker host's byte order; the port is 4 hex digits from 1 to
// 65535. Every supported Docker host (linux/amd64, linux/arm64, Docker
// Desktop's VM) is little endian, hence binary.LittleEndian.
func localAddrPort(s string) (netip.Addr, int, bool) {
	hexAddr, hexPort, ok := strings.Cut(s, ":")
	if !ok || (len(hexAddr) != 8 && len(hexAddr) != 32) || len(hexPort) != 4 {
		return netip.Addr{}, 0, false
	}
	p, err := strconv.ParseUint(hexPort, 16, 16)
	if err != nil || p == 0 {
		return netip.Addr{}, 0, false
	}
	var b [16]byte
	for i := 0; i < len(hexAddr); i += 8 {
		w, err := strconv.ParseUint(hexAddr[i:i+8], 16, 32)
		if err != nil {
			return netip.Addr{}, 0, false
		}
		binary.LittleEndian.PutUint32(b[i/2:], uint32(w))
	}
	if len(hexAddr) == 8 {
		return netip.AddrFrom4([4]byte(b[:4])), int(p), true
	}
	return netip.AddrFrom16(b), int(p), true
}
