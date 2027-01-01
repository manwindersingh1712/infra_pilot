package api

import (
	"context"
	"sync"
	"time"
)

// bodySlots bounds how many request bodies an endpoint holds in memory at
// once, in the process and per client address, so that one address sending
// slowly cannot take them all.
type bodySlots struct {
	max, perAddr int
	wait         time.Duration // how long acquire waits for a slot
	read         time.Duration // how long a slot's holder may take to send its body

	mu    sync.Mutex
	used  int
	addrs map[string]int
	freed chan struct{} // closed and replaced at every release
}

func newBodySlots(limit, perAddr int, wait, read time.Duration) *bodySlots {
	return &bodySlots{max: limit, perAddr: perAddr, wait: wait, read: read, addrs: map[string]int{}, freed: make(chan struct{})}
}

// acquire takes a slot for the client address, waiting up to b.wait. The
// caller defers release, which may be called once.
func (b *bodySlots) acquire(ctx context.Context, addr string) (release func(), ok bool) {
	timeout := time.NewTimer(b.wait)
	defer timeout.Stop()
	for {
		b.mu.Lock()
		if b.used < b.max && b.addrs[addr] < b.perAddr {
			b.used++
			b.addrs[addr]++
			b.mu.Unlock()
			return func() { b.release(addr) }, true
		}
		freed := b.freed
		b.mu.Unlock()
		select {
		case <-freed:
		case <-timeout.C:
			return nil, false
		case <-ctx.Done():
			return nil, false
		}
	}
}

func (b *bodySlots) release(addr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used--
	if b.addrs[addr]--; b.addrs[addr] == 0 {
		delete(b.addrs, addr)
	}
	close(b.freed)
	b.freed = make(chan struct{})
}
