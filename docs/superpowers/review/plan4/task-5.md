# Plan 4 Task 5 record

## Railpack frontend digest (SEC-2, fix round 1, 2026-12-30)

`docker buildx imagetools inspect ghcr.io/railwayapp/railpack-frontend:v0.46.2` (the index digest matches `railpackFrontendDigest`):

```
Name:      ghcr.io/railwayapp/railpack-frontend:v0.46.2
MediaType: application/vnd.oci.image.index.v1+json
Digest:    sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a

Manifests:
  Name:      ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:36ebf2f1d72564c5eb36f493fb7f8c976005fe9c8d365c14e75b7884bb02a63b
  MediaType: application/vnd.oci.image.manifest.v1+json
  Platform:  linux/amd64

  Name:      ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:ff5e97679ff024056bb58bd83741975e52284b8f1b38272934b5d6202a799112
  MediaType: application/vnd.oci.image.manifest.v1+json
  Platform:  linux/arm64
```

## Real check of the fix-round argv (CTO ruling step 7, throwaway builder, 2026-12-30)

Throwaway builder `t5fixcheck` (docker-container, local `moby/buildkit:buildx-stable-1`, 2g); not `cp-builder`, no registry, nothing pushed. Fixture: a scratch copy of `internal/worker/build/testdata/repos/express`, planned with the real `railpack prepare` 0.46.2. Service ID `t5sanitysvc0000000000001`; cache-key = first 32 hex of HMAC-SHA256(random throwaway 32-byte secret, service ID) = `b9911c6ff9d9fd500a1801f8777496d0`.

```
docker buildx build --builder t5fixcheck --provenance=false --sbom=false \
  --build-arg BUILDKIT_SYNTAX=ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a \
  -f <work>/railpack-plan.json --build-arg cache-key=b9911c6ff9d9fd500a1801f8777496d0 \
  --load -t t5fixcheck-express:local <repo>
```

Result: exit 0. BuildKit accepted the tag@digest frontend:

```
#1 resolve image config for docker-image://ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a
#2 resolve ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a done
```

`docker buildx du --builder t5fixcheck --verbose`: 35 records; the three `exec.cachemount` records are all prefixed with the HMAC key, and the service ID appears nowhere in the output (`grep -c t5sanitysvc` = 0):

```
cached mount /var/cache/apt from exec sh -c apt-get update && apt-get install -y libatomic1 with id "b9911c6ff9d9fd500a1801f8777496d0-apt"
cached mount /root/.npm from exec mkdir -p /app/node_modules/.cache with id "b9911c6ff9d9fd500a1801f8777496d0-npm-install"
cached mount /var/lib/apt/lists from exec sh -c apt-get update && apt-get install -y libatomic1 with id "b9911c6ff9d9fd500a1801f8777496d0-apt-lists"
```

The image and the builder were removed afterwards (`docker rmi`, `docker buildx rm t5fixcheck`).

## Review log

- Engineer `c058e80` (squashed into `07e267b`) (Task 4 round-2 carry-forwards: earlier hints kept on Railpack failure, dangling `..` links refused, `effective` doc) and `0f507bf` (squashed into `07e267b`) (Railpack/Dockerfile buildx paths in `cp-builder`, `BuildResult`/`BuildOutput`, error mappings, `MarkBuilt` builder + buildInfo ≤ 64 KiB, `GetVersion("build-info")` carrying image/providers/settings, new replay history, 27-min prepare+build rule, frontend wiring).
- Round 1: Security `task-5-security.md` (SEC-1 high: `cache-key=<serviceId>` does not isolate tenants on the shared builder; SEC-2..4 low), Staff `task-5-staff.md` APPROVE (STAFF-1 medium: `docker` type now follows the repo config builder; 7 low), Product `task-5-product.md` APPROVE (STAFF-1 accepted as Railway parity, recorded in decisions.md; PROD-1..3 → Tasks 7/12), Verifier `task-5-verifier.md` PASS incl. **Step 5 real deploy** in a throwaway stack: https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi (public, created with user approval 2026-12-30) built by Railpack; deployed with `PORT=3080` (`{"ok":true}` through nginx; without it the health probe fails: Task 8 PORT gap); a `docker` service deployed too; sentinel absent everywhere; dev stack untouched.
- CTO ruling (decisions.md 2026-12-30 "build cache isolation"): HMAC cache-key now, per-owner builder before first VM deploy, frontend pinned by digest now.
- Fix round 1 (`47ba604` (squashed into `07e267b`)..`ed576ea` (squashed into `07e267b`)): `secrets.DeriveKey` (HKDF), `build.CacheKey` (HMAC, 32 hex) on the Railpack argv only, fail closed `worker_misconfigured`, `--provenance=false --sbom=false` on every argv, frontend tag@digest + `RAILPACK_VERSION` pinned, SEC-3 sentinel test, STAFF-3 comment, STAFF-4 `newImageBuilder` helper + test, STAFF-5 typed `InvalidRootError`. Real check above: every cache mount ID carries the HMAC prefix, the service ID appears 0 times in `buildx du`.
- Round 2: `task-5-round2.md` APPROVED (known-answer vectors recomputed independently; no key leak path; R2-1..5 plan text corrections applied by the orchestrator; R2-6 → Task 7 scrubber).
- Orchestrator: carry-forwards for Tasks 3, 6-13, backlog (builder isolation per owner, prepare sandbox and "multi-tenant" = before first VM deploy, key-rotation cold cache, StartToClose note) and runbook (stop old workers on a GetVersion release) written by a doc assistant from the review files.

**Result: Task 5 DONE** (one fix round).
