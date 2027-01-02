// Command worker runs the Temporal deploy worker, the outbox starter, the log
// flush loop and the metrics endpoint.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"

	"infrapilot/internal/config"
	"infrapilot/internal/db"
	"infrapilot/internal/github"
	"infrapilot/internal/logging"
	"infrapilot/internal/logs"
	"infrapilot/internal/metrics"
	"infrapilot/internal/runtime"
	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
	"infrapilot/internal/worker/observe"
	"infrapilot/internal/worker/outbox"
	"infrapilot/internal/workflows"
)

const (
	flushInterval        = 5 * time.Minute
	outboxMetricInterval = 15 * time.Second
	probePullTimeout     = 2 * time.Minute
	deliveryPurgeEvery   = time.Hour
	deliveryRetention    = 7 * 24 * time.Hour
	// nginx network reconcile at startup (STAFF-1).
	reconcileAttachTimeout = 15 * time.Second
	reconcileBudget        = 2 * time.Minute
)

func main() {
	_ = godotenv.Load()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		slog.Error("worker exited", "err", err)
		os.Exit(1)
	}
	logger := logging.New(cfg.LogFormat, os.Stdout)
	if err := run(cfg, logger); err != nil {
		logger.Error("worker exited", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config, logger *slog.Logger) error {
	cfg.WarnIfLegacyEnv(logger)
	cfg.WarnIfGitHubKeyExposed(logger)
	if err := cfg.RequireWorker(); err != nil {
		return err
	}
	if err := prepareEnv(); err != nil {
		return err
	}
	if err := checkLegacyVolumeRoot(cfg.LegacyVolumeRoot); err != nil {
		return err
	}
	// P2-7 fix round (SEC-1): outside development the internal registry
	// requires a login.
	if err := cfg.RequireRegistryCredentials(); err != nil {
		return err
	}
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(sigCtx)

	gitOut, err := exec.CommandContext(ctx, "git", "--version").Output()
	if err != nil {
		cancel()
		return err
	}
	gitVersion, err := checkGitVersion(string(gitOut))
	if err != nil {
		cancel()
		return err
	}
	logger.Info("git found", "version", gitVersion)
	if err := checkRailpackVerbose(os.LookupEnv); err != nil {
		cancel()
		return err
	}
	if err := build.CheckRailpack(ctx, runtime.ExecRunner{}, cfg.RailpackBin, cfg.RailpackVersion); err != nil {
		cancel()
		return err
	}
	logger.Info("railpack found", "version", cfg.RailpackVersion, "frontend", cfg.RailpackFrontend())
	if err := linkRailpackMise(railpackMiseDir, cfg.RailpackMiseBin, build.RailpackMiseVersion); err != nil {
		cancel()
		return err
	}
	logRailpackMise(logger, cfg)
	logEncryptionKey(logger, cfg.EnvEncryptionKey)
	logGitHubApp(logger, cfg.GitHub)

	limits, err := runtime.NewLimits(cfg.ContainerMemory, cfg.ContainerCPUs, cfg.ContainerPids)
	if err != nil {
		cancel()
		return err
	}

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		cancel()
		return err
	}
	defer pool.Close()
	st := store.New(pool)

	// cfg.EnvEncryptionKey was base64-decoded and length-checked by config.Load.
	box, err := secrets.New(cfg.EnvEncryptionKey)
	if err != nil {
		cancel()
		return err
	}

	rdb, err := logs.NewRedis(cfg.RedisURL)
	if err != nil {
		cancel()
		return err
	}
	defer rdb.Close()
	ch, err := logs.NewClickHouse(cfg.ClickHouseURL, cfg.ClickHouseUser, cfg.ClickHousePassword)
	if err != nil {
		cancel()
		return err
	}
	defer ch.Close()
	if err := ch.Init(ctx); err != nil {
		cancel()
		return err
	}
	agg := &logs.Aggregator{Hot: rdb, Warm: ch, Now: time.Now, Logger: logger} // Logger: Task 14 STAFF-1 fix round (per-stream flush errors)

	tc, err := client.Dial(client.Options{
		HostPort: cfg.TemporalHostPort, Namespace: cfg.TemporalNamespace,
		Logger: tlog.NewStructuredLogger(logger),
	})
	if err != nil {
		cancel()
		return err
	}
	// Defers run last-in first-out: cancel the root context first so the
	// loops stop issuing Temporal calls, then close the client (T25 note).
	defer func() {
		cancel()
		tc.Close()
	}()

	m := metrics.NewWorker()
	runner := runtime.ExecRunner{}
	// The docker client contexts (Plan 4 P2-7 fix round, SEC-1/SEC-2).
	clients, err := runtime.NewClients(ctx, runner, runtime.ClientsOptions{RegistryHost: cfg.RegistryHost,
		User: cfg.RegistryUser, Password: cfg.RegistryPassword, Getenv: os.Getenv})
	if err != nil {
		cancel()
		return err
	}
	defer func() { _ = clients.Close() }()
	docker := runtime.Docker{R: runner, Limits: limits, Nginx: cfg.NginxContainer, ProbeImage: cfg.ProbeImage, Clients: clients}
	if err := checkRegistry(ctx, logger, cfg, docker); err != nil {
		cancel()
		return err
	}
	// The installation's label on one-shot containers, so the startup sweep
	// removes only this stack's leftovers on a shared Docker host (R2-2).
	if docker.Stack, err = stackID(cfg.DatabaseURL); err != nil {
		logger.Warn("startup sweep: cannot derive the stack label; one-shot containers are not swept", "err", err)
	}

	// The probe image runs health checks; pull it now so the first deployment
	// does not wait on (or fail because of) a registry. A failure is not fatal.
	pullCtx, pullCancel := context.WithTimeout(ctx, probePullTimeout)
	if err := docker.Pull(pullCtx, cfg.ProbeImage); err != nil {
		logger.Warn("probe image pull failed; health probes need it locally", "image", cfg.ProbeImage, "err", err)
	}
	pullCancel()

	routesDir := resolveRoutesDir(cfg.NginxRoutesDir, logger)

	imageBuilder, err := newImageBuilder(cfg, runner, logger)
	if err != nil {
		cancel()
		return err
	}
	imageBuilder.PushEnv = clients.RegistryEnv()
	builders, err := newBuilderPool(cfg, runner, docker.Stack, logger, m.SetBuilders)
	if err != nil {
		cancel()
		return err
	}
	imageBuilder.Pool = builders
	streamer := runtime.NewStreamer(ctx, rdb, logger)
	acts, err := newActivities(activityDeps{
		Store:   st,
		Secrets: box,
		Docker:  docker,
		Router: runtime.Nginx{R: runner, RoutesDir: routesDir, Container: cfg.NginxContainer,
			BaseDomain: cfg.ServiceBaseDomain, Port: cfg.NginxPort},
		Builder:       imageBuilder,
		Detector:      imageBuilder,
		Logs:          streamer,
		BuildLogs:     rdb,
		BuildLogsFull: buildLogMode(cfg, logger),
		Temporal:      tc,
		Metrics:       m,
		Log:           logger,
		Cfg: workflows.ActivityConfig{
			RegistryHost: cfg.RegistryHost, BuildWorkdir: cfg.BuildWorkdir,
			DefaultContainerPort: cfg.DefaultContainerPort,
			PortStart:            cfg.PortRangeStart, PortEnd: cfg.PortRangeEnd,
			ExposeManagedPorts: cfg.ExposeManagedPorts, LegacyVolumeRoot: cfg.LegacyVolumeRoot,
			HealthTimeout: cfg.HealthTimeout,
		},
	})
	if err != nil {
		return err
	}

	// Before taking tasks: remove one-shot containers and env files a dead
	// worker left (Plan 4 Task 10 fix round 1, STAFF-2/SEC-3).
	sweepCtx, sweepCancel := context.WithTimeout(ctx, sweepTimeout)
	sweepLeftovers(sweepCtx, logger, docker.SweepOneShots, os.TempDir(), runtime.SweepEnvFiles)
	sweepCancel()
	sweepDetectDirs(logger, cfg.BuildWorkdir)
	// The builders of this stack that buildx knows are taken over with their
	// caches (they idle out and make room as usual, so BUILDER_IDLE and
	// BUILDER_MAX hold from the start); BuildKit containers and volumes of
	// this stack that no builder owns are removed. Never the old global
	// BUILDER_NAME builder and never another stack's.
	bsCtx, bsCancel := context.WithTimeout(ctx, builderSweepTimeout)
	if err := builders.Adopt(bsCtx); err != nil {
		logger.Warn("reading the buildx builders failed; leftover builders may remain", "err", err)
	}
	bsCancel()

	// Heartbeats reach the server at least every 5 s, whatever the
	// activity's HeartbeatTimeout (default: 0.8 x the timeout), so a
	// teardown's cancel reaches PreDeploy within seconds (R2-3).
	w := worker.New(tc, workflows.TaskQueue, worker.Options{MaxHeartbeatThrottleInterval: maxHeartbeatThrottle})
	registerWorkflowsAndActivities(w, acts)
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()

	publisher := outbox.New(st, workflows.Starter{Client: tc, Log: logger}, logger)
	sup := newSupervisor(logger, cancel)
	// Resume runs under the supervisor: a hung Docker daemon must not delay the
	// outbox starter or "worker up" (T26 STAFF-1).
	if running, err := st.ListRunningDeployments(ctx); err != nil {
		logger.Warn("resume: cannot list running deployments", "err", err)
	} else {
		list := resumeList(running)
		sup.Start(ctx, "resume", resumeLoop(ctx, logger, func() int { return streamer.Resume(ctx, list, docker.IsRunning) }))
	}
	// Reattach nginx to running projects' networks (lost when cp_nginx is
	// recreated). Supervised like resume so a slow Docker daemon delays nothing.
	if projectIDs, err := st.ListRunningProjectIDs(ctx); err != nil {
		logger.Warn("nginx network reconcile: cannot list running projects", "err", err)
	} else {
		sup.Start(ctx, "nginx network reconcile", func() error {
			reconcileNginxNetworks(ctx, logger, projectIDs, docker.AttachNginx, reconcileAttachTimeout, reconcileBudget)
			<-ctx.Done()
			return nil
		})
	}
	if g := cfg.GitHub; g != nil {
		sup.Start(ctx, "github app check", githubCheckLoop(ctx, &github.App{ID: g.AppID, Key: g.PrivateKey}, logger))
	}
	sup.Start(ctx, "outbox starter", func() error { publisher.Run(ctx); return nil })
	sup.Start(ctx, "log flush", func() error { every(ctx, flushInterval, func() { flush(ctx, agg, logger) }); return nil })
	sup.Start(ctx, "builder sweep", func() error {
		every(ctx, builderSweepInterval, func() { builders.SweepIdle(ctx) })
		return nil
	})
	sup.Start(ctx, "container status", func() error {
		o := &observe.Observer{Store: st, Docker: docker, Metrics: m, Log: logger}
		o.Round(ctx)
		every(ctx, observe.Interval, func() { o.Round(ctx) })
		return nil
	})
	sup.Start(ctx, "github delivery purge", func() error {
		purge := func() { purgeDeliveries(ctx, st.PurgeDeliveries, logger) }
		purge() // a worker restarted within the hour purges too
		every(ctx, deliveryPurgeEvery, purge)
		return nil
	})
	sup.Start(ctx, "outbox metrics", func() error {
		every(ctx, outboxMetricInterval, func() {
			if counts, err := st.CountOutboxByStatus(ctx); err != nil {
				logger.Warn("outbox metrics: count failed", "err", err)
			} else {
				m.SetOutbox(counts)
			}
			if age, err := st.OldestUnpublishedOutboxAge(ctx); err != nil {
				logger.Warn("outbox metrics: lag failed", "err", err)
			} else {
				m.SetOutboxLag(age)
			}
		})
		return nil
	})
	sup.Start(ctx, "metrics server", func() error { return metrics.Serve(ctx, cfg.WorkerMetricsAddr, m.Handler(), logger) })

	logger.Info("worker up", "taskQueue", workflows.TaskQueue, "temporal", cfg.TemporalHostPort, "routesDir", routesDir, "config", cfg)
	<-ctx.Done()
	logger.Info("worker shutting down")
	sup.Wait()
	return nil
}

func flush(ctx context.Context, agg *logs.Aggregator, logger *slog.Logger) {
	processed, errs := agg.Flush(ctx)
	logger.Info("flushed logs", "processed", processed, "errors", errs)
}

// purgeDeliveries deletes the webhook deliveries older than deliveryRetention
// (Plan 5 Task 6). A failure waits for the next run.
func purgeDeliveries(ctx context.Context, purge func(context.Context, time.Duration) (int64, error), logger *slog.Logger) {
	n, err := purge(ctx, deliveryRetention)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("github delivery purge failed", "err", err)
		}
		return
	}
	if n > 0 {
		logger.Info("github deliveries purged", "count", n)
	}
}

// every runs fn on each tick until ctx ends.
func every(ctx context.Context, d time.Duration, fn func()) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}
