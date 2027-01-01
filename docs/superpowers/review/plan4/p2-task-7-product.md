# Plan 4 P2-7 (image services, Empty service, GET /services/:id): Product walk

Commit `59ed08d` (squashed; pre-squash `5661bcf`). Walked in project `test` at http://localhost:5173 with the API and worker rebuilt at HEAD (details in `p2-task-7-verifier.md`).

## UI contract
- `api.getService` now calls `GET /services/:id`; the response has the same shape as a list entry (`settings.image` carries the image). `errors.ts` maps `image_required`, `invalid_image`, `image_host_forbidden`, `repo_url_required`. No other endpoint shape changed.

## Flows walked
- New menu: all four entries enabled, real dialog (`role=dialog`, Back/Close, focus in the first field). Docker image: example text, derived name placeholder (`nginx`), PORT explanation, inline refusal of `localhost:5001/x` / `10.0.0.1/x` with a clear sentence. Create and deploy → node appears, Deploying → Online in about 25 s, reachable URL.
- Image service panel: subtitle "Image", Settings shows Image (mono) with a clear "pulls it again and pins to the digest" note; Detection/Build/Start command hidden. Change image → Save → Deploy works.
- Empty service: short dialog, Enter submits, Settings opens with the info note. Deploy gives a clear banner.
- ConfirmDialog and the Replace/Keep card work by keyboard (safe default focus on Cancel / Keep; Escape closes only the confirm).

Look and feel: the New menu and Settings now sit on the shared tokens and read close to Railway/Supabase (dark surface, clear hierarchy, mono for image refs). Remaining rough edges are listed below.

## Findings

[PROD-1] severity: medium
where: Deployments tab, image services (`ServiceDetailsPanel.tsx` deployment card title; `api.ts:219` sends `commitSha: "HEAD"`)
problem: Each image deployment is titled "HEAD", which means nothing for an image. The useful identity (image and digest, e.g. `nginx@sha256:25a0…`) is stored on the deployment but not shown. Managed DBs show the same "HEAD" (pre-existing).
evidence: verify-img deployments both read "HEAD", 01/01/2027, 08:40:34 / 08:42:38, though one was nginx and the other traefik/whoami.
fix: For image (and managed) services show the deployment's `image` (name + short digest) as the title; optionally stop sending `commitSha: "HEAD"` for non-repo services.

[PROD-2] severity: low
where: Deployments tab, image without a target port
problem: Two warnings stack on one deployment that say nearly the same thing ("Image declares port 80 (EXPOSE)… set Target port to 80" and "App listens on port 80, not on PORT=8080; traffic was routed to 80…" with a button). The first reads like a possible problem although the deploy is fine.
evidence: deployment `cmycf0rvt…` warnings array (both lines).
fix: When discovery routed to the EXPOSEd port, drop the EXPOSE warning (keep the routed one with its "Set Target port to 80" button). Also consider setting Target port from the image's single EXPOSE at create time.

[PROD-3] severity: low
where: Settings, Image field after a refused save
problem: The refused value shows two messages under the field saying the same thing in different words (red "Image must come from a public registry (not an IP address, localhost or an internal host)" and grey "The registry must be a public host name such as ghcr.io or docker.io, …"), plus "Image: see the message under the field." at the bottom.
evidence: Settings → Image `169.254.169.254/x` → Save.
fix: Show one message: keep the live client-side line, and suppress the server error line when it duplicates it.

[PROD-4] severity: low
where: Empty service, Deployments tab
problem: "Deploy Latest" stays enabled and the empty state says "Click "Deploy Latest" to create your first deployment." although it can only fail; the error banner appears only after clicking.
evidence: verify-empty → Deployments.
fix: For an app without a repo, replace the empty state with "Connect a repository in Settings to deploy" and a button that opens Settings (or disable Deploy with that hint).

[PROD-5] severity: low (pre-existing)
where: Canvas, new services
problem: New services are placed at fixed positions, so a new node can land exactly on an existing one (verify-empty was stored at (0,0), on top of `cutover-broken-repo`, which disappeared from view until a reload re-laid the canvas).
evidence: `Service` rows: cutover-broken-repo (0,0), verify-empty (0,0).
fix: Place a new node at the first free grid slot (or run the layout for new nodes only).

[PROD-6] severity: low
where: Shared variables dialog
problem: After a delete there is no confirmation notice (adding shows "Saved VERIFY_P27…"); the row just disappears.
fix: Show "Deleted VERIFY_P27. Services that reference it will fail to deploy until the reference is removed."

Observation (pre-existing, not P2-7): `port`, `redis` and `mongo` show Online although none of their containers run on the host (no reconciler, backlog).

Still open from the Engineer record: image services ignore `startCommand` (UI hides it, API stores it). Fine for this task; Railway honours it, so it is a reasonable follow-up.

## Release notes
- You can now deploy a public Docker image (Docker Hub, ghcr.io or another public registry). Each deploy pulls the image and runs it pinned to its digest. Private registries, IP addresses and localhost registries are not supported.
- New "Empty service": create it now and connect a repository later in Settings.

RESULT: APPROVE (PROD-1 to PROD-6 are polish; none blocks the Part 2 gate)
