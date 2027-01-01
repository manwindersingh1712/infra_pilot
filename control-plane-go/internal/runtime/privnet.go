package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// The reconnect after a disconnect in ReleaseAlias (P2-3 STAFF-1/SEC-2):
// tried reconnectAttempts times, reconnectBackoff apart, within
// reconnectTimeout, on a context the activity's cancel cannot end.
var reconnectBackoff = 2 * time.Second

const (
	reconnectAttempts = 3
	reconnectTimeout  = 30 * time.Second
)

// dnsLabelRE is one DNS label: letters, digits and inner hyphens, 1 to 63
// characters. A leading digit is allowed (a slug such as "2fa", Plan 4 P2-3).
var dnsLabelRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// checkAlias guards a network alias: a DNS name of one or more labels (svc-<id>,
// <slug>.internal), at most 253 characters, so docker can never read it as a
// flag and the embedded DNS can answer for it.
func checkAlias(a string) error {
	if len(a) == 0 || len(a) > 253 {
		return fmt.Errorf("invalid alias name %q", a)
	}
	for _, l := range strings.Split(a, ".") {
		if !dnsLabelRE.MatchString(l) {
			return fmt.Errorf("invalid alias name %q", a)
		}
	}
	return nil
}

// ReleaseAlias makes sure no container on network that belongs to another
// service than keepServiceID answers for alias (Plan 4 P2-3, P2-1 ruling 5
// SEC-2). Such a container (a renamed service not redeployed since, a
// deleted service whose teardown has not removed it yet) is disconnected and
// reconnected with its other aliases, so it keeps svc-<id> and loses only
// alias. Containers of keepServiceID keep it (the previous deployment serves
// until it is retired, as with svc-<id>). Aliases compare without case, as
// DNS does. It returns the ids of the containers it changed. A container
// removed meanwhile is skipped.
func (d Docker) ReleaseAlias(ctx context.Context, network, alias, keepServiceID string) ([]string, error) {
	if err := checkName("network", network); err != nil {
		return nil, err
	}
	if err := checkAlias(alias); err != nil {
		return nil, err
	}
	if !ValidServiceID(keepServiceID) {
		return nil, fmt.Errorf("invalid service id %q", keepServiceID)
	}
	out, err := d.R.Run(ctx, "", "docker", "ps", "-a", "-q", "--no-trunc", "--filter", "network="+network)
	if err != nil {
		return nil, err
	}
	var released []string
	for _, id := range strings.Fields(out) {
		if !containerIDRE.MatchString(id) {
			return nil, fmt.Errorf("docker ps returned an unexpected container id %q", id)
		}
		info, err := d.R.Run(ctx, "", "docker", "inspect", "--format",
			"{{index .Config.Labels \"cp.serviceId\"}}\t{{json .NetworkSettings.Networks}}", id)
		if err != nil {
			if errContains(err, "no such") {
				continue
			}
			return nil, err
		}
		owner, aliases, held, err := parseAliasHolder(info, network, alias)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", id, err)
		}
		if !held || owner == keepServiceID {
			continue
		}
		args := []string{"network", "connect"}
		for _, a := range aliases {
			if err := checkAlias(a); err != nil {
				return nil, fmt.Errorf("container %s: %w", id, err)
			}
			args = append(args, "--alias", a)
		}
		args = append(args, network, id)
		if err := d.disconnect(ctx, network, id); err != nil {
			if errContains(err, "no such") || errContains(err, "is not connected") {
				continue
			}
			// The CLI failed in an unexpected way (killed, timed out): the
			// daemon may have applied the disconnect anyway, so reconnect
			// before failing the attempt (P2-3 RR-2). A container that is
			// still connected answers "already exists", which reconnect
			// counts as done.
			if rerr := d.reconnect(ctx, owner, id, args); rerr != nil {
				return nil, errors.Join(err, rerr)
			}
			return nil, err
		}
		if err := d.reconnect(ctx, owner, id, args); err != nil {
			return nil, err
		}
		released = append(released, id)
	}
	return released, nil
}

// disconnect runs `docker network disconnect` detached from ctx's cancel,
// with its own timeout (P2-3 RR-2): a teardown cancel or the activity
// deadline landing while it is in flight would kill the CLI after the daemon
// may already have disconnected the container, and nothing would reconnect it.
func (d Docker) disconnect(ctx context.Context, network, id string) error {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reconnectTimeout)
	defer cancel()
	_, err := d.R.Run(dctx, "", "docker", "network", "disconnect", network, id)
	return err
}

// reconnect runs `docker <args>` (network connect) after the container was
// disconnected. A cancel or a timeout of the activity between the two calls
// must not strand the container off its project network (the next attempt's
// `ps --filter network=` would no longer find it), so it runs detached from
// ctx's cancel with its own timeout, and is retried. When it still fails the
// ERROR line and the error carry the command an operator runs by hand.
func (d Docker) reconnect(ctx context.Context, owner, id string, args []string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reconnectTimeout)
	defer cancel()
	var err error
	for i := 0; i < reconnectAttempts; i++ {
		if i > 0 {
			select {
			case <-rctx.Done():
			case <-time.After(reconnectBackoff):
			}
		}
		// "no such": the container or network is gone, nothing to restore;
		// "already exists": it is still connected (RR-2).
		if _, err = d.R.Run(rctx, "", "docker", args...); err == nil || errContains(err, "no such") || errContains(err, "already exists") {
			return nil
		}
	}
	cmd := "docker " + strings.Join(args, " ")
	slog.Error("container left off its project network: reconnect it by hand",
		"serviceId", owner, "container", id, "command", cmd, "err", err)
	return fmt.Errorf("reconnect %s (run %q to restore it): %w", id, cmd, err)
}

// parseAliasHolder reads one "<cp.serviceId>\t<networks json>" line: the
// container's service, its other aliases on network, and whether it holds
// alias there.
func parseAliasHolder(line, network, alias string) (owner string, others []string, held bool, err error) {
	owner, nets, ok := strings.Cut(strings.TrimRight(line, "\r\n "), "\t")
	if !ok {
		return "", nil, false, fmt.Errorf("unexpected inspect output")
	}
	var m map[string]struct{ Aliases []string }
	if err := json.Unmarshal([]byte(nets), &m); err != nil {
		return "", nil, false, err
	}
	for _, a := range m[network].Aliases {
		if strings.EqualFold(a, alias) {
			held = true
		} else {
			others = append(others, a)
		}
	}
	return owner, others, held, nil
}
