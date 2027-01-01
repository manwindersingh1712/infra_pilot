package tickets_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"infrapilot/internal/tickets"
)

func TestIssueAndRedeemOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ctr, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	url, _ := ctr.ConnectionString(ctx)
	s, err := tickets.New(url, 60*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ticket, err := s.Issue(ctx, "user1:dep1")
	if err != nil || len(ticket) < 40 {
		t.Fatalf("ticket %q err %v", ticket, err)
	}
	other, _ := s.Issue(ctx, "user1:dep1")
	if other == ticket {
		t.Fatal("tickets must be unique")
	}
	if v, err := s.Redeem(ctx, ticket); err != nil || v != "user1:dep1" {
		t.Fatalf("redeem %q %v", v, err)
	}
	if _, err := s.Redeem(ctx, ticket); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("second redeem err = %v", err)
	}
	if _, err := s.Redeem(ctx, "made-up"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("unknown ticket err = %v", err)
	}

	short, _ := tickets.New(url, 50*time.Millisecond)
	defer short.Close()
	expiring, _ := short.Issue(ctx, "v")
	time.Sleep(150 * time.Millisecond)
	if _, err := short.Redeem(ctx, expiring); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("expired ticket err = %v", err)
	}
}

func TestConcurrentRedeemExactlyOneWins(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ctr, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	url, _ := ctr.ConnectionString(ctx)
	s, err := tickets.New(url, 60*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ticket, err := s.Issue(ctx, "user1:dep1")
	if err != nil {
		t.Fatal(err)
	}
	const n = 32
	var wins, invalid, other atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			switch _, err := s.Redeem(ctx, ticket); {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, tickets.ErrInvalid):
				invalid.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || invalid.Load() != n-1 || other.Load() != 0 {
		t.Fatalf("wins=%d invalid=%d other=%d, want 1/%d/0", wins.Load(), invalid.Load(), other.Load(), n-1)
	}
}

// Plan 5 Q2: stores with different prefixes never see each other's tickets,
// and New keeps the "tickets:" prefix.
func TestNewWithPrefixIsolatesStores(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ctr, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })
	url, _ := ctr.ConnectionString(ctx)
	stream, err := tickets.New(url, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	state, err := tickets.NewWithPrefix(url, 10*time.Minute, "github-state:")
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	opt, _ := redis.ParseURL(url)
	c := redis.NewClient(opt)
	defer c.Close()

	for _, tc := range []struct {
		own, other *tickets.Store
		prefix     string
		ttl        time.Duration
	}{{stream, state, "tickets:", time.Minute}, {state, stream, "github-state:", 10 * time.Minute}} {
		tk, err := tc.own.Issue(ctx, "user1")
		if err != nil {
			t.Fatal(err)
		}
		if ttl := c.TTL(ctx, tc.prefix+tk).Val(); ttl <= tc.ttl-30*time.Second || ttl > tc.ttl {
			t.Errorf("%s ttl = %v, want about %v", tc.prefix, ttl, tc.ttl)
		}
		if _, err := tc.other.Redeem(ctx, tk); !errors.Is(err, tickets.ErrInvalid) {
			t.Errorf("%s ticket redeemed by the other store: %v", tc.prefix, err)
		}
		if v, err := tc.own.Redeem(ctx, tk); err != nil || v != "user1" {
			t.Errorf("%s: redeem after the other store's attempt = %q %v", tc.prefix, v, err)
		}
	}
}
