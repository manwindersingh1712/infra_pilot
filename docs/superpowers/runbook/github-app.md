# Runbook: the Infra Pilot GitHub App

Plan 5 (`docs/superpowers/plans/2027-01-01-go-plan5-github.md`) uses one **GitHub App** per environment: one for development (this page) and, at the first VM deploy, one for production (Plan 5 Task 8 adds that section). The settings here follow the CTO rulings of 2027-01-01 (`docs/superpowers/review/decisions.md`, "2027-01-01 Plan 5 rulings (CTO)"). Changing a permission or an event subscription is a CTO item (CTO-1).

**When:** before the Plan 5 gate (Task 8), not earlier. Tasks 1-7 test against a fake GitHub and need no App.

**Who:** you (the user). The orchestrator and its agents never read or write `control-plane-go/.env` and never see the key, the client secret or the webhook secret. Do not paste any of them into a chat.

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

Do **not** click "Install App" now. An installation that does not start from Infra Pilot's "Connect GitHub" button carries no `state`, and Infra Pilot refuses to link it (`github_state_invalid`). You install it at the gate through the UI (section 5). If you installed it already, uninstall it (your avatar > **Settings** > **Applications** > **Installed GitHub Apps** > the App > **Configure** > **Uninstall**) before the gate.

## 3. Collect the six values

On the App's **General** page (Settings > Developer settings > GitHub Apps > the App > **Edit**):

1. **App ID**: the number under "About". → `GITHUB_APP_ID`
2. **Slug**: the last part of the "Public link", `https://github.com/apps/<slug>`. It is the App name lower-cased with spaces as dashes. → `GITHUB_APP_SLUG`
3. **Client ID**: under "About" (starts with `Iv`). → `GITHUB_APP_CLIENT_ID`
4. **Client secret**: click **Generate a new client secret** and copy it at once (GitHub shows it only once). → `GITHUB_APP_CLIENT_SECRET`
5. **Webhook secret**: generate it yourself in a terminal:
   ```bash
   openssl rand -hex 32
   ```
   Put the same value in the App's webhook secret field (now, or in section 6) and in `.env`. → `GITHUB_WEBHOOK_SECRET`
6. **Private key**: under "Private keys" click **Generate a private key**. The browser downloads `<slug>.<date>.private-key.pem`. Move it out of Downloads, outside the repository, readable by you only:
   ```bash
   mkdir -p ~/.config/infrapilot
   chmod 700 ~/.config/infrapilot
   mv ~/Downloads/<slug>.*.private-key.pem ~/.config/infrapilot/github-app-dev.pem
   chmod 600 ~/.config/infrapilot/github-app-dev.pem
   ls -l ~/.config/infrapilot/github-app-dev.pem   # -rw-------
   ```
   Never put the `.pem` inside `infra-pilot/` (Task 2 adds `*.pem` to `control-plane-go/.gitignore` as a backstop, not as permission). With any group or other permission bit set, the API and worker refuse the file outside development and log a WARN in development (CTO-7). → `GITHUB_APP_PRIVATE_KEY_FILE` (the **absolute** path, e.g. `/Users/<you>/.config/infrapilot/github-app-dev.pem`; `~` is not expanded)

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
- Once Task 2 is in, `GITHUB_APP_ID` switches the integration on and the other five become required: the API or worker refuses to start and names the missing variable. Without `GITHUB_APP_ID` the integration is off and public repo URLs work as before.
- At startup both binaries log the key's fingerprint (first 12 hex of the SHA-256 of its DER public key) and `set`/`unset` for each secret, never a value.
- The gate's replay script reads the webhook secret from your shell, never from `.env`. Export it without echoing it or saving it in shell history:
  ```bash
  read -rs GITHUB_WEBHOOK_SECRET && export GITHUB_WEBHOOK_SECRET   # paste, then Enter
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
5. Push one commit to the private repo's deploy branch. On the App's **Advanced** page, **Recent Deliveries** shows the `push` delivery with response `202`; Infra Pilot shows a new deployment "Push by @you".
6. **Turn the webhook off:** **General** > **Webhook**: untick **Active**, **Save changes**.
7. Stop the tunnel (Ctrl-C in terminal 2) and the proxy (Ctrl-C in terminal 1). `curl "$T/webhooks/github"` no longer reaches anything.

The dev App's webhook stays inactive at all other times. If you skip this step, the signed replays of the gate stand in for it.

## 7. If something leaks

- **Private key** (the `.pem` was committed, shared or copied somewhere it should not be): on the App's General page, **Generate a private key** (a new one), replace the file at the same path (`chmod 600`), restart the API and worker, then **Delete** the old key on the same page. Installation tokens made with the old key expire within an hour.
- **Client secret**: **Generate a new client secret**, put it in `.env`, restart the API, delete the old secret.
- **Webhook secret**: `openssl rand -hex 32`, set it in the App and in `.env`, restart the API.
- Tell the orchestrator which one (never the value); the gate's gitleaks run covers `ghs_`, `ghu_` and `-----BEGIN` patterns.

## Production App

Created at the first VM deploy, not before (Plan 5 Task 8 adds it here): Callback URL `https://APP_HOST/github/callback`, webhook `https://API_HOST/webhooks/github` (active), key as a read-only compose file secret in `api` and `worker`, key and secret rotation.
