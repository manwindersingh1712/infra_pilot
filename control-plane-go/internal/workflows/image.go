package workflows

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/imageref"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/worker/build"
)

// Image services (Plan 4 P2-7): a public image, pulled instead of built.

// imageServiceVersion is the "image-service" change: an image service runs
// PullImage (and MarkBuilt with the pinned image) where other services run
// BuildImage. Before it, an image service went through BuildImage and failed
// (no repo).
const imageServiceVersion workflow.Version = 1

// imagePullTimeout caps one docker pull of an image service's image.
const imagePullTimeout = 5 * time.Minute

// registryProtectedTimeout caps one open-registry check inside an activity,
// as the worker's startup check is capped (RR-7): a hung registry fails the
// attempt as retryable instead of waiting for the heartbeat or StartToClose
// limit. A variable so a test can shorten it.
var registryProtectedTimeout = 30 * time.Second

// pullMaxAttempts: a registry blip is retried; refusals and a missing image
// are non-retryable.
const pullMaxAttempts = 3

// pullOptions: one pull (imagePullTimeout) plus the digest inspect per
// attempt; heartbeats through keepAlive.
func pullOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: imagePullTimeout + time.Minute, HeartbeatTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: 10 * time.Second, BackoffCoefficient: 2, MaximumAttempts: pullMaxAttempts},
	}
}

// PullInput names the deployment and the image setting the deploy loaded at
// its start (an image reference is not a secret).
type PullInput struct {
	DeploymentID string
	ServiceID    string
	Image        string
}

// PullOutput is the image the deployment runs: "<name>@sha256:<hex>" when
// the pulled image has a digest of its repository, else the reference as
// written.
type PullOutput struct {
	Image string
}

// pullStep runs PullImage and records its image with MarkBuilt (no builder,
// no build info), like buildStep for a built service.
func pullStep(ctx workflow.Context, job store.Job) (store.Job, error) {
	var a *Activities
	in := PullInput{DeploymentID: job.DeploymentID, ServiceID: job.ServiceID}
	if job.SourceImage != nil {
		in.Image = *job.SourceImage
	}
	var out PullOutput
	if err := workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, pullOptions()), a.PullImage, in).Get(ctx, &out); err != nil {
		return job, err
	}
	if out.Image == "" {
		return job, temporal.NewNonRetryableApplicationError("pull result has no image", "BadPullResult", nil)
	}
	short := workflow.WithActivityOptions(ctx, shortOptions())
	if err := workflow.ExecuteActivity(short, a.MarkBuilt, MarkBuiltInput{DeploymentID: job.DeploymentID, Image: out.Image}).Get(ctx, nil); err != nil {
		return job, err
	}
	job.Image = &out.Image
	return job, nil
}

// Tenant-visible [error] sentences of an image service (fixed text only,
// never docker's output). cp-ui lib/errors.ts uses the same codes.
const (
	msgInvalidImage       = "The image name is not valid. Use a public image such as nginx:alpine or ghcr.io/owner/app:tag, and fix it in Settings. [invalid_image]"
	msgImageHostForbidden = "The image's registry host was not found or is not allowed. Use a public registry such as Docker Hub or ghcr.io. [image_host_forbidden]"
	msgImageNotFound      = "The image was not found, or it is private. Check the name and tag in Settings; private registries are not supported yet. [image_not_found]"
	msgImagePlatform      = "The image has no version for this server's platform. Use a multi-platform tag. [image_platform]"
	msgImagePullFailed    = "Pulling the image failed; this may be a temporary registry problem. [image_pull_failed]"
	// msgImageServicesUnavailable: the internal registry serves anonymous
	// requests, so a redirected tenant pull could read another tenant's
	// built image (Plan 4 P2-7 fix round, SEC-1); image services are refused.
	msgImageServicesUnavailable = "Image services are turned off on this server until its internal registry requires authentication. [image_services_unavailable]"
)

// imageFailureLine is the [error] sentence of an image error type, "" for
// any other.
func imageFailureLine(err error) string {
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		return ""
	}
	switch appErr.Type() {
	case "InvalidImage":
		return msgInvalidImage
	case "ImageHostForbidden", "ImageRegistryNotFound":
		return msgImageHostForbidden
	case "ImageNotFound":
		return msgImageNotFound
	case "ImagePlatform":
		return msgImagePlatform
	case "ImageServicesUnavailable":
		return msgImageServicesUnavailable
	}
	return ""
}

func (a *Activities) resolver() gitsrc.Resolver {
	if a.Resolver != nil {
		return a.Resolver
	}
	return net.DefaultResolver
}

// guardImage is the SEC-5 check before every docker pull of an image
// service's image: the reference shape and registry-host rule
// (imageref.Check: no IP literal, localhost, single-label host or the
// internal REGISTRY_HOST), then resolve-and-refuse (every address public).
// The daemon resolves the host again (no pin exists for docker pull); the
// FS-6 egress firewall covers that rebinding residual.
func (a *Activities) guardImage(ctx context.Context, serviceID, image string) error {
	ref, err := imageref.Check(image, a.Cfg.RegistryHost)
	if errors.Is(err, imageref.ErrInvalid) {
		return temporal.NewNonRetryableApplicationError("invalid_image: the image reference is not valid", "InvalidImage", nil)
	}
	if err != nil {
		return temporal.NewNonRetryableApplicationError("image_host_forbidden: the image registry host is not allowed", "ImageHostForbidden", nil)
	}
	err = imageref.Resolve(ctx, a.resolver(), ref)
	var hf *gitsrc.HostForbiddenError
	var re *gitsrc.ResolveError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, imageref.ErrHostForbidden):
		if errors.As(err, &hf) {
			a.Log.Warn("image registry host resolves to a forbidden address", "serviceId", serviceID, "addr", hf.Addr)
		}
		return temporal.NewNonRetryableApplicationError("image_host_forbidden: the image registry host is not allowed", "ImageHostForbidden", nil)
	case errors.As(err, &re):
		a.Log.Warn("resolving the image registry host failed", "serviceId", serviceID, "notFound", re.NotFound, "err", re.Err)
		if re.NotFound {
			return temporal.NewNonRetryableApplicationError("image_host_forbidden: the image registry host was not found", "ImageRegistryNotFound", nil)
		}
		return errors.New("could not resolve the image registry host")
	}
	return err
}

// registryProtected is the open-registry check before every pull of an
// image service's image (CTO ruling 1): asked through the tenant client
// context, the internal registry must answer 401. A registry that serves the
// anonymous request fails the deploy non-retryable with
// image_services_unavailable (and an ERROR for the operator); an unknown
// answer (registry down) is retryable, and so is a check that did not
// answer within registryProtectedTimeout.
func (a *Activities) registryProtected(ctx context.Context, serviceID string) error {
	cctx, cancel := context.WithTimeout(ctx, registryProtectedTimeout)
	err := a.Docker.CheckRegistryProtected(cctx)
	cancel()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, runtime.ErrRegistryOpen):
		a.Log.Error("image services are refused: the internal registry answers anonymous requests; set REGISTRY_USER and REGISTRY_PASSWORD and recreate the registry with authentication (runbook prod-compose.md)",
			"serviceId", serviceID, "registryHost", a.Cfg.RegistryHost)
		return temporal.NewNonRetryableApplicationError("image_services_unavailable: the internal registry does not require authentication", "ImageServicesUnavailable", nil)
	case ctx.Err() != nil:
		return ctx.Err()
	}
	a.Log.Warn("internal registry check failed", "serviceId", serviceID, "err", err)
	return errors.New("could not check the internal registry")
}

// guardedTenantPull runs the checks every pull of an image service's image
// needs, then pulls in the tenant client context: the registry-host guard
// (SEC-5), the open-registry check (SEC-1), then PullTenant (no credentials,
// SEC-1/SEC-2).
func (a *Activities) guardedTenantPull(ctx context.Context, serviceID, image string) error {
	if err := a.guardImage(ctx, serviceID, image); err != nil {
		return err
	}
	if err := a.registryProtected(ctx, serviceID); err != nil {
		return err
	}
	return a.Docker.PullTenant(ctx, image)
}

// pullGuarded is RunContainer's pull of an image service's image.
func (a *Activities) pullGuarded(ctx context.Context, serviceID, image string) error {
	return a.guardedTenantPull(ctx, serviceID, image)
}

// PullImage pulls an image service's image (Plan 4 P2-7) and returns it
// pinned to its digest. The registry host is guarded first (guardImage);
// the pull is capped at imagePullTimeout. A missing or private image and a
// platform mismatch are non-retryable; other pull errors are retried. The
// deployment's build log gets "[info] Pulling image …", "[info] Pulled …"
// and, on failure, one fixed [error] sentence (never docker's text).
func (a *Activities) PullImage(ctx context.Context, in PullInput) (PullOutput, error) {
	out, err := a.pullImage(ctx, in)
	if err != nil && ctx.Err() == nil {
		line := imageFailureLine(err)
		if line == "" {
			line = msgImagePullFailed
			if activity.IsActivity(ctx) && activity.GetInfo(ctx).Attempt < pullMaxAttempts {
				line += " Retrying."
			}
		}
		a.deployNotice(ctx, in.DeploymentID, in.ServiceID, build.SourceBuild, "[error] "+line)
	}
	return out, err
}

func (a *Activities) pullImage(ctx context.Context, in PullInput) (PullOutput, error) {
	if err := a.guardImage(ctx, in.ServiceID, in.Image); err != nil {
		return PullOutput{}, err
	}
	if err := a.registryProtected(ctx, in.ServiceID); err != nil {
		return PullOutput{}, err
	}
	stop := keepAlive(ctx, 20*time.Second, "pulling")
	defer stop()
	a.deployNotice(ctx, in.DeploymentID, in.ServiceID, build.SourceBuild, "[info] Pulling image "+in.Image+".")
	pctx, cancel := context.WithTimeout(ctx, imagePullTimeout)
	err := a.Docker.PullTenant(pctx, in.Image)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return PullOutput{}, ctx.Err()
		}
		a.Log.Warn("image pull failed", "serviceId", in.ServiceID, "deploymentId", in.DeploymentID, "err", err)
		if typ, msg := classifyPullError(err.Error()); typ != "" {
			return PullOutput{}, temporal.NewNonRetryableApplicationError(msg, typ, nil)
		}
		if pctx.Err() != nil {
			return PullOutput{}, fmt.Errorf("image pull timed out after %s", imagePullTimeout)
		}
		return PullOutput{}, errors.New("image pull failed")
	}
	image := in.Image
	ref, _ := imageref.Parse(in.Image) // guardImage parsed it
	digests, err := a.Docker.RepoDigests(ctx, in.Image)
	if err != nil {
		// STAFF-2: never fall back to the tag because the inspect failed (the
		// tag may move before RunContainer pulls it again). A retry re-pulls
		// from the local cache.
		if ctx.Err() != nil {
			return PullOutput{}, ctx.Err()
		}
		a.Log.Warn("reading the pulled image's digests failed", "serviceId", in.ServiceID, "deploymentId", in.DeploymentID, "err", err)
		return PullOutput{}, errors.New("reading the pulled image's digest failed")
	}
	if pinned := ref.Pin(digests); pinned != "" {
		image = pinned
	} else {
		a.Log.Warn("pulled image has no digest of its repository; running it by tag", "serviceId", in.ServiceID,
			"deploymentId", in.DeploymentID, "digests", len(digests))
	}
	a.deployNotice(ctx, in.DeploymentID, in.ServiceID, build.SourceBuild, "[info] Pulled "+image+".")
	return PullOutput{Image: image}, nil
}

// classifyPullError maps docker pull's error text to a non-retryable type
// (and its message, which holds no docker text), or "" (retry).
func classifyPullError(msg string) (typ, text string) {
	m := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case strings.Contains(m, "toomanyrequests"):
		return "", "" // a rate limit passes: retry
	case strings.Contains(m, "no matching manifest"):
		return "ImagePlatform", "image_platform: the image has no version for this platform"
	case strings.Contains(m, "manifest unknown"), strings.Contains(m, "pull access denied"),
		strings.Contains(m, "repository does not exist"), strings.Contains(m, "unauthorized:"),
		strings.Contains(m, "requested access to the resource is denied"),
		strings.Contains(m, "no basic auth credentials"), refusedOrMissing(m):
		return "ImageNotFound", "image_not_found: the image was not found or is private"
	}
	return "", ""
}

// refusedOrMissing matches the registry refusals and misses whose text is
// only a trailing status (Plan 4 P2-7 fix round, STAFF-4; captured from
// Docker 29.8 with no credentials): ghcr.io answers "error from registry:
// denied" then a bare "denied" line, quay.io "…/manifests/<tag>: 401
// Unauthorized", the containerd image store "failed to resolve reference
// "<ref>": <ref>: not found" for a missing tag, and a redirected pull that
// lands on the internal registry a 401 as well (SEC-1). Each line is checked
// on its own; m is lower case.
func refusedOrMissing(m string) bool {
	for _, line := range strings.Split(m, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "denied", line == "unauthorized",
			strings.HasSuffix(line, ": denied"), strings.HasSuffix(line, ": unauthorized"),
			strings.HasSuffix(line, ": 401 unauthorized"), strings.HasSuffix(line, ": 403 forbidden"),
			strings.Contains(line, "failed to resolve reference") && strings.HasSuffix(line, ": not found"):
			return true
		}
	}
	return false
}
