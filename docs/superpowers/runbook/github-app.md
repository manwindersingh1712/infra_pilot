# Runbook: the Infra Pilot GitHub App

Plan 5 (`docs/superpowers/plans/2027-01-01-go-plan5-github.md`) uses one **GitHub App** per environment: one for development (sections 1 to 7) and, at the first VM deploy, one for production ("Production App" below). The settings here follow the CTO rulings of 2027-01-01 (`docs/superpowers/review/decisions.md`, "2027-01-01 Plan 5 rulings (CTO)"). Changing a permission or an event subscription is a CTO item (CTO-1).

**Every Infra Pilot App stays "Only on this account"** (GATE-SEC-2 (5)). Infra Pilot accepts an organisation's installation from any GitHub user who can see it, and then lists every repository of that installation. That is safe only while nobody outside the App's own account can install it. Before an App is made public, or a second person uses this Infra Pilot, two things must exist first: a proof that the linking user is an admin of the organisation, and a repository list limited to what that user can read. Until then do not press "Make public" on the App's **Advanced** page.

**When:** before the Plan 5 gate (Task 8), not earlier. Tasks 1-7 test against a fake GitHub and need no App.

**Who:** you (the user). The orchestrator and its agents never read or write `control-plane-go/.env` and never see the key, the client secret or the webhook secret. Do not paste any of them into a chat.

## Short version: the dev App in eight steps

Details for each step are in the sections named.

1. GitHub > your avatar > **Settings** > **Developer settings** > **GitHub Apps** > **New GitHub App** (section 2).
2. Name `infrapilot-dev-<your-login>`, Homepage URL `http://localhost:5173`, Callback URL `http://localhost:5173/github/callback`. Tick **Request user authorization (OAuth) during installation** and keep **Expire user authorization tokens** ticked. Untick **Webhook > Active**.
3. Repository permissions: **Contents: Read-only** (Metadata follows). Nothing else. Event: **Push**. Installable **Only on this account**. **Create GitHub App**. Do not install it yet.
4. In the App's settings, **Generate a new client secret** (on the **General** page, or under **Credentials**) and create a private key: **Credentials** > **New key** (on older pages **General** > **Generate a private key**).
5. In a terminal run `openssl rand -hex 32` for the webhook secret.
6. Move the downloaded `.pem` to `~/.config/infrapilot/github-app-dev.pem` and `chmod 600` it (section 3).
7. Put these six lines into `control-plane-go/.env` yourself (section 4):

   | Variable | Where to find it |
   |---|---|
   | `GITHUB_APP_ID` | General page, "About", **App ID** (a number) |
   | `GITHUB_APP_SLUG` | General page, last part of **Public link** `https://github.com/apps/<slug>` |
   | `GITHUB_APP_CLIENT_ID` | General page, "About", **Client ID** (starts with `Iv`; not the App ID) |
   | `GITHUB_APP_CLIENT_SECRET` | the client secret of step 4, shown once |
   | `GITHUB_WEBHOOK_SECRET` | the value of step 5; the same value goes into the App's **Webhook secret** field |
   | `GITHUB_APP_PRIVATE_KEY_FILE` | the absolute path of the file of step 6, e.g. `/Users/<you>/.config/infrapilot/github-app-dev.pem` |

8. Tell the orchestrator it is done, without any of the values. The API and worker are restarted at the gate; both then log `github app authenticated`.

## 1. Before you start

- Use the GitHub account (or an organisation you own) that owns the test repositories: one **private** and one **public** repo, each a small app with a Dockerfile. The App is set to "Only on this account", so it can be installed only on the account that owns it.
- Have a directory outside the repository for the key, for example `~/.config/infrapilot/` (the commands below create it).

## 2. Create the dev App

GitHub: your avatar > **Settings** > **Developer settings** > **GitHub Apps** > **New GitHub App** (`https://github.com/settings/apps/new`; for an organisation: the organisation's **Settings** > **Developer settings** > **GitHub Apps**).

| Field | Value |
|---|---|
| GitHub App name | `infrapilot-dev-<your-github-login>` (must be unique on GitHub, at most 34 characters) |
| Description | optional, e.g. "Infra Pilot development" |
| Homepage URL | `http://localhost:5173` |
| **Identifying and authorizing users** | |
| Callback URL | `http://localhost:5173/github/callback` (exactly this: `localhost`, not `127.0.0.1`; only one callback URL) |
| Expire user authorization tokens | **on**, and leave it on: Infra Pilot never stores or revokes the user token and relies on GitHub expiring it after 8 hours. With it off, connecting GitHub fails and the error names this setting. On an existing App it is under **Optional features** > "User-to-server token expiration" |
| Request user authorization (OAuth) during installation | **on** |
| Enable Device Flow | off |
| **Post installation** | |
| Setup URL | leave **empty**. With "Request user authorization (OAuth) during installation" on, GitHub greys this field out and sends the user to the Callback URL after installing (with `code`, `installation_id`, `setup_action` and `state`). If your GitHub page still lets you type one, enter `http://localhost:5173/github/callback` |
| Redirect on update | **on** if GitHub offers it (it sits next to the Setup URL and may be greyed out with it) |
| **Webhook** | |
| Active | **off** (unticked). It is switched on only for the gate's one live push (section 6) |
| Webhook URL | empty (it is only required while Active is on) |
| Webhook secret | the value from section 3 if the field is shown; if GitHub hides it while Active is off, you enter it in section 6 |
| SSL verification | enabled (the default) |
| **Permissions** | |
| Repository permissions | **Contents: Read-only**. **Metadata: Read-only** (GitHub sets it automatically and it cannot be removed). Every other repository permission: **No access** |
| Organization permissions | all **No access** |
| Account permissions | all **No access** (Infra Pilot reads the user's id and login through `GET /user`, which needs none) |
| **Subscribe to events** | **Push** only (it appears once Contents is selected). `installation` and `installation_repositories` events are always sent to a GitHub App and need no box. If the event list is hidden while the webhook is inactive, tick Push in section 6 |
| Where can this GitHub App be installed? | **Only on this account** |

Click **Create GitHub App**.

Do **not** click "Install App" now. An installation that does not start from Infra Pilot's "Connect GitHub" button carries no `state`, and Infra Pilot refuses to link it (`github_state_invalid`). You install it at the gate through the UI (section 5). If you installed it already, uninstall it (your avatar > **Settings** > **Applications** > **Installed GitHub Apps** > the App > **Configure** > **Uninstall**) before the gate. ("Finish connecting GitHub" in the account menu should also link it; that is one of the live checks, not confirmed yet.)

## 3. Collect the six values

On the App's **General** page (Settings > Developer settings > GitHub Apps > the App > **Edit**); GitHub's newer pages have the keys, and possibly the client secret, under **Credentials** in the sidebar:

1. **App ID**: the number under "About". → `GITHUB_APP_ID`
2. **Slug**: the last part of the "Public link", `https://github.com/apps/<slug>`. It is the App name lower-cased with spaces as dashes. → `GITHUB_APP_SLUG`
3. **Client ID**: under "About" (starts with `Iv`). → `GITHUB_APP_CLIENT_ID`
4. **Client secret**: click **Generate a new client secret** and copy it at once (GitHub shows it only once). → `GITHUB_APP_CLIENT_SECRET`
5. **Webhook secret**: generate it yourself in a terminal:
   ```bash
   openssl rand -hex 32
   ```
   Put the same value in the App's webhook secret field (now, or in section 6) and in `.env`. → `GITHUB_WEBHOOK_SECRET`
6. **Private key**: **Credentials** > **New key** (on older pages **General** > **Generate a private key**). The browser downloads `<slug>.<date>.private-key.pem`. Move it out of Downloads, outside the repository, readable by you only:
   ```bash
   mkdir -p ~/.config/infrapilot
   chmod 700 ~/.config/infrapilot
   mv ~/Downloads/<slug>.*.private-key.pem ~/.config/infrapilot/github-app-dev.pem
   chmod 600 ~/.config/infrapilot/github-app-dev.pem
   ls -l ~/.config/infrapilot/github-app-dev.pem   # -rw-------
   ```
   Never put the `.pem` inside `infra-pilot/` (`*.pem` in `control-plane-go/.gitignore` is a backstop, not permission). With any group or other permission bit set, the API and worker refuse the file outside development and log a WARN in development (CTO-7). → `GITHUB_APP_PRIVATE_KEY_FILE` (the **absolute** path, e.g. `/Users/<you>/.config/infrapilot/github-app-dev.pem`; `~` is not expanded)

## 4. Put them in `control-plane-go/.env`

Add these six lines yourself (values unquoted, no spaces around `=`):

```
GITHUB_APP_ID=<app id>
GITHUB_APP_SLUG=<slug>
GITHUB_APP_PRIVATE_KEY_FILE=/Users/<you>/.config/infrapilot/github-app-dev.pem
GITHUB_APP_CLIENT_ID=<client id>
GITHUB_APP_CLIENT_SECRET=<client secret>
GITHUB_WEBHOOK_SECRET=<openssl rand -hex 32 value>
```

- Do **not** set `GITHUB_APP_PRIVATE_KEY` (the PEM in a variable): config refuses it with "use GITHUB_APP_PRIVATE_KEY_FILE" (CTO-7).
- `GITHUB_APP_ID` switches the integration on and the other five become required: the API or worker refuses to start and names the missing variable. Without `GITHUB_APP_ID` the integration is off and public repo URLs work as before.
- At startup both binaries log the key's fingerprint (first 12 hex of the SHA-256 of its DER public key) and `set`/`unset` for each secret, never a value.
- The gate's replay script reads the webhook secret and the App id from your shell, never from `.env`. Without the App id, or with another one than the API runs with, the API answers 404. Export the secret without echoing it or saving it in shell history:
  ```bash
  read -rs GITHUB_WEBHOOK_SECRET && export GITHUB_WEBHOOK_SECRET   # paste, then Enter
  export GITHUB_APP_ID=<app id>
  ```
- The API and worker pick the values up on their next restart (gate approval point 1).

## 5. Install it (at the gate, through Infra Pilot)

After approval point 1 (migration `00008`, API and worker restarted on the new build):

1. Open `http://localhost:5173` (as `localhost`), sign in, open the account menu (top right) > **Connect GitHub**.
2. On GitHub choose **Only select repositories**, pick the private and the public test repo, then **Install & Authorize**.
3. GitHub sends you back to `http://localhost:5173/github/callback`; Infra Pilot links the installation and shows "GitHub connected: @login".

To change which repos the App may read later: your avatar > **Settings** > **Applications** > **Installed GitHub Apps** > the App > **Configure** > **Repository access**. With the webhook inactive, GitHub's `installation_repositories` event does not reach Infra Pilot; the gate replays it with `scripts/github-webhook-replay.sh`.

## 6. Webhook on for one live push, then off (gate approval point 2, CTO-6)

Only with your approval at the gate, and only for the length of one push. The tunnel points at the **webhook-only proxy**, never at the API's port 8080 (the dev API has `/dev/login`). smee.io is not used.

Needs `cloudflared` (`brew install cloudflared`) and the API running on `127.0.0.1:8080`.

1. Start the proxy (terminal 1). It listens on `127.0.0.1:8787` and forwards only `POST /webhooks/github` to `http://127.0.0.1:8080`; everything else gets 404 without reaching the API:
   ```bash
   cd control-plane-go
   go run ./scripts/webhook-only-proxy.go
   ```
2. Start a quick tunnel to the proxy (terminal 2) and note the `https://<random>.trycloudflare.com` URL it prints:
   ```bash
   cloudflared tunnel --url http://127.0.0.1:8787
   ```
3. Check that the tunnel exposes nothing but the webhook (each must print the code shown):
   ```bash
   T=https://<random>.trycloudflare.com
   curl -s -o /dev/null -w '%{http_code}\n' -X POST "$T/dev/login"          # 404
   curl -s -o /dev/null -w '%{http_code}\n' "$T/healthz"                    # 404
   curl -s -o /dev/null -w '%{http_code}\n' -X POST "$T/webhooks/github"    # 401 (unsigned: reached the API, refused)
   ```
4. **Turn the webhook on:** the App's **General** page > **Webhook**: tick **Active**, Webhook URL `https://<random>.trycloudflare.com/webhooks/github`, Webhook secret = your `GITHUB_WEBHOOK_SECRET` (if not set yet), **Save changes**. On **Permissions & events** check that **Push** is ticked (tick it and save if not).
5. Push one commit to the private repo's deploy branch. On the App's **Advanced** page, **Recent Deliveries** shows the `push` delivery with response `202`; Infra Pilot shows a new deployment "Push by you".
6. **Turn the webhook off:** **General** > **Webhook**: untick **Active**, **Save changes**.
7. Stop the tunnel (Ctrl-C in terminal 2) and the proxy (Ctrl-C in terminal 1). `curl "$T/webhooks/github"` no longer reaches anything.

The dev App's webhook stays inactive at all other times. If you skip this step, the signed replays of the gate stand in for it.

## 7. If something leaks

Tell the orchestrator which one, never the value. The gate's gitleaks run covers `ghs_`, `ghu_` and `-----BEGIN` patterns.

- **Private key** (the `.pem` was committed, shared or copied somewhere it should not be): whoever has it can read every repository the App is installed on, and can change the App's webhook. Suspending the installation does not stop the second; only deleting the key does. GitHub does not delete an App's only key, so create the new one first:
  1. **Suspend** the installation (Settings > Applications > Installed GitHub Apps > the App > Configure). Tokens already made stop working.
  2. Create a new key: **Credentials** > **New key** (on older pages **General** > **Generate a private key**).
  3. **Delete** the old key at once, on the same page.
  4. Replace the file at the same path (`chmod 600`), restart the API and worker, and check that both log `github app authenticated`.
  5. **General** > **Webhook**: **Active** must be off as you left it, the URL empty or one of yours, SSL verification enabled. Set a new webhook secret there and in `.env` (`openssl rand -hex 32`), and restart the API.
  6. An hour after step 3 the old tokens have expired: **unsuspend** the installation. Pushes made meanwhile are not deployed by themselves: deploy those services by hand.
- **Client secret**: **Generate a new client secret**, put it in `.env`, restart the API, delete the old secret.
- **Webhook secret**: `openssl rand -hex 32`, set it in the App and in `.env`, restart the API.

## Production App

Created at the first VM deploy, not before, and only when the other GATE-SEC-2 prerequisites are met (per-owner builders, the host egress firewall, an auth-free `DOCKER_CONFIG` for buildx, quotas: backlog, "GATE-SEC-2") and SEC-Q1 is closed (`railpack prepare` runs as the worker's user and could read the App key; refuse `:` in package and version strings and sandbox `prepare`). It is a second App with its own key and secrets; never reuse the dev App's. `dcp` is the alias of `prod-compose.md`; run it from `control-plane-go/`.

### Create it

As in section 2, except:

| Field | Value |
|---|---|
| GitHub App name | e.g. `infrapilot-<your-github-login>` |
| Homepage URL | `https://APP_HOST` |
| Callback URL | `https://APP_HOST/github/callback` (only this one) |
| Setup URL | empty, or the Callback URL if GitHub lets you type one |
| Webhook > Active | **on** |
| Webhook URL | `https://API_HOST/webhooks/github` |
| Webhook secret | a new `openssl rand -hex 32` |
| SSL verification | enabled |
| Permissions, events, token expiry | as in section 2: Contents and Metadata read-only, **Push**, expiry on |
| Where can this GitHub App be installed? | **Only on this account** (see the top of this page) |

GitHub sends a `ping` when the webhook is saved. Before the stack has the values it fails; redeliver it later from **Advanced** > **Recent Deliveries**.

### Install the key on the host

The private key goes to the host as two files. The API runs as uid 65532 and the worker as root without capabilities, so neither can read a file that belongs to the other, and both refuse a key that group or others may read.

```bash
sudo install -d -o 0 -g 0 -m 0711 /etc/infrapilot
sudo install -o 65532 -g 65532 -m 0400 <downloaded>.pem /etc/infrapilot/github-app-api.pem
sudo install -o 0 -g 0 -m 0400 <downloaded>.pem /etc/infrapilot/github-app-worker.pem
rm <downloaded>.pem
sudo ls -ln /etc/infrapilot     # -r-------- 65532 65532 …-api.pem, -r-------- 0 0 …-worker.pem
```

The files are not in any backup on purpose: a lost key is replaced with a new one from GitHub.

### Switch it on

1. Fill in the `GITHUB_*` block of `.env.production`. The two key variables are host paths (`GITHUB_APP_API_KEY_FILE`, `GITHUB_APP_WORKER_KEY_FILE`). Do not set `GITHUB_APP_PRIVATE_KEY_FILE`: the compose file sets it to `/run/secrets/github-app.pem`, where each copy is mounted read-only.
2. `dcp up -d` (recreates the API and the worker). `dcp restart` does **not** read a changed `.env.production`.
3. Check:
   ```bash
   API_HOST=api.example.com   # your API_HOST; this shell does not read .env.production
   dcp logs api worker | grep -E '"msg":"github app (authenticated|authentication failed|check failed)"'   # authenticated, twice
   curl -s -o /dev/null -w '%{http_code}\n' -X POST "https://$API_HOST/webhooks/github"    # 401 (404: still off)
   ```
   Redeliver the `ping` on GitHub: response 200 (404: the webhook belongs to another App than `GITHUB_APP_ID`).
4. In the UI: account menu > **Connect GitHub**.

To switch it off, comment out `GITHUB_APP_ID` and run `dcp up -d`. Services linked to a repository then fail to deploy with `worker_misconfigured`; the running versions keep serving.

| The API or worker does not start and logs | Cause |
|---|---|
| `GITHUB_APP_ID is set, so these are required too: …` | the named values are missing; `GITHUB_APP_PRIVATE_KEY_FILE` means the `GITHUB_APP_API_KEY_FILE` or `GITHUB_APP_WORKER_KEY_FILE` line |
| `GITHUB_APP_PRIVATE_KEY_FILE cannot be read` | wrong owner: the two copies are swapped, or not installed with the commands above |
| `… must not be accessible to group or others` | wrong mode: `sudo chmod 0400` both files |
| compose: `bind source path does not exist` | no file at that path on the host |

If the API logs `github webhook refused: too many deliveries are being read`, GitHub got a 503 and does not send that delivery again by itself: redeliver it (**Advanced** > **Recent Deliveries**).

### Rotate the private key

GitHub accepts several keys at once, so nothing is interrupted. Yearly, and whenever someone who could read the host leaves.

1. In the App's settings: **Credentials** > **New key** (on older pages **General** > **Generate a private key**). The old key keeps working.
2. Install the new file over both copies with the two `sudo install … .pem` commands above (same paths), and remove the download.
3. `dcp restart api worker`. Keep the paths: compose does not recreate a container when only the path changes (`dcp up -d --force-recreate api worker` does).
4. Check that `keyFingerprint` in the `githubApp` log field changed on both and that both log `github app authenticated`.
5. **Delete** the old key on the page of step 1. Only now is the old file worthless.

### Rotate the webhook secret

An App has one webhook secret, so deliveries sent between steps 2 and 3 answer 401, or 429 after the first ten. GitHub does not send them again by itself.

1. `openssl rand -hex 32`, and put it into `GITHUB_WEBHOOK_SECRET` in `.env.production`.
2. Set the same value in the App (**General** > **Webhook secret** > **Save changes**).
3. At once: `dcp up -d api`.
4. App > **Advanced** > **Recent Deliveries**: **Redeliver** the `installation` and `installation_repositories` deliveries that answered 401 or 429, oldest first, and of the `push` deliveries only the newest per repository and branch (an older one would deploy the older commit). A delivery that was already handled answers `duplicate_delivery`.

The client secret works like the key: GitHub keeps two, so generate a new one, change `.env.production`, `dcp up -d api`, then delete the old one.

### A leaked production key or secret

- **Private key:** it can read every repository of the installation and change the App's webhook. Suspending stops the first, only deleting the key stops the second, and GitHub does not delete an App's only key. In this order:
  1. **Suspend** the installation (Installed GitHub Apps > the App > Configure). Every token stops, also those already made, and so does every deploy of a linked service.
  2. Create a new key: **Credentials** > **New key** (on older pages **General** > **Generate a private key**).
  3. **Delete** the old key at once, on the same page.
  4. Install the new file over both copies and `dcp restart api worker` (steps 2 to 4 of "Rotate the private key").
  5. **General** > **Webhook**: **Active** on, the URL exactly `https://API_HOST/webhooks/github`, SSL verification enabled. Then set a new webhook secret even if all three are right ("Rotate the webhook secret"): the holder of the key could have set one they know.
  6. An hour after step 3 the old tokens have expired: **unsuspend** the installation. Pushes made meanwhile are not deployed by themselves: deploy those services by hand.
  7. Look at the account's or organisation's security log for clones you do not know, and treat secrets committed to those repositories as leaked too. If the webhook had been changed, the pushes since then went elsewhere: deploy the affected services by hand.
- **Webhook secret:** rotate it. Whoever had it could make a linked service with auto-deploy on deploy any commit GitHub serves for its repository (for a public repository that can include a commit from someone's fork), at most 20 per 10 minutes and installation, or mark an installation suspended or removed. They could not read code with it. Check the commits of the deployments marked as pushes, and reconnect GitHub if services lost their link.
- **Client secret:** rotate it. Alone it gives no access; it needs a user's one-time code.
