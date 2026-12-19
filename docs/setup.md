# Running mail-mcp

`mail-mcp` is the **Mail server**. It reaches one Proton mailbox through Proton Mail Bridge's IMAP service on
loopback ([ADR 0001](adr/0001-access-proton-mail-through-bridge-imap.md): Bridge handles Proton sign-in, session state and
decryption; the Mail server holds only Bridge's IMAP credentials). Agents reach it over MCP (streamable HTTP) with a
bearer token.

It serves seven tools and nothing else: `mailbox_status`, `list_threads`, `read_thread`, `label_thread`
(the four fixed Triage labels, add-only), `create_draft`, `save_reply_draft` and `update_draft`. No tool sends, deletes,
moves or unlabels mail; the only route to Trash is `update_draft` replacing an older version of a Server draft. A test
(`TestAuthenticatedClientDiscoversExactlyTheSevenReleaseTools`) pins the registry to exactly these seven.

## Prerequisites

- **Proton Mail Bridge**, signed in to the mailbox, running on the same host or network namespace as `mail-mcp`.
  Keep Bridge's vault, keychain and cache on persistent storage, so a restart does not sign it out or resync the
  mailbox.
- **Bridge IMAP credentials**: the username (an address of the account) and the Bridge-generated password,
  shown by `bridge --cli` → `info` or in the Bridge app. This is not the Proton password. Treat it as a secret.
- **Address mode**: use combined mode (Bridge's default) so one IMAP login sees the whole mailbox. In split mode
  each address is a separate IMAP account and the Mail server sees only the login address's mail.
- **The trusted sender set**: Bridge IMAP has no command that lists the account's addresses, so the operator
  supplies the primary address (`MAIL_MCP_PRIMARY_ADDRESS`) and the other addresses drafts may be sent from
  (`MAIL_MCP_ALLOWED_ADDRESSES`). Together they are the owner's identities: `create_draft` accepts only these as
  `from`, a Reply draft is sent from whichever of them the incoming message was addressed to, and reply-all never
  copies them. List every address of the account that should be usable; leave out any that should not.
- **A bearer token** of at least 32 characters, for example `openssl rand -hex 32`. Agents get this token and
  nothing else.
- Go 1.27 to build (`mise install` reads `mise.toml`).

## Build and package

The release targets are linux/amd64 and linux/arm64, as static binaries with no cgo:

```sh
mise run build   # dist/mail-mcp-linux-amd64 and dist/mail-mcp-linux-arm64
```

which is, per architecture,
`CGO_ENABLED=0 GOOS=linux GOARCH=<arch> go build -trimpath -ldflags='-s -w' -o dist/mail-mcp-linux-<arch> ./cmd/mail-mcp`.

The `Dockerfile` builds the same binary onto `gcr.io/distroless/static-debian12:nonroot` (no shell, user
`nonroot`), for both platforms:

```sh
docker buildx build --platform linux/amd64,linux/arm64 -t mail-mcp .
```

The binary needs no writable filesystem, no state directory and no outbound network beyond Bridge on loopback.

## Container images

CI (`.github/workflows/main.yml`) builds two images on every push and pull request, and publishes them to GHCR
only on pushes to `main` and `v*` tags:

| Image | Built from | Platforms | User |
|---|---|---|---|
| `ghcr.io/italolelis/proton-mail-mcp` | `Dockerfile` | linux/amd64, linux/arm64 | distroless `nonroot` (65532) |
| `ghcr.io/italolelis/proton-mail-mcp-bridge` | `docker/bridge/Dockerfile` | linux/amd64 only | `bridge`, uid/gid 10001 |

Tags: the branch name (`main`), `pr-<n>` (built, not pushed), `sha-<short>` for every published commit, and for a
`vX.Y.Z` tag `X.Y.Z`, `X.Y` and `X` plus `latest`. Pin a deployment to a semver or `sha-` tag. The GHCR packages
do not exist until the first publish from `main` creates them; they start private, so make them public or give the
cluster a pull secret.

### Bridge image

Proton's official Bridge `.deb` (pinned to 3.27.2) on `debian:13-slim`. The build checks the `.deb` against a
pinned sha256 and against Proton's detached signature from the Bridge signing key
(`D51E 64D3 E63E DC3E EF78 64CE E2C7 5D68 E623 4B07`). Proton ships Linux Bridge for amd64 only, so the Bridge
image, and therefore the pod running both containers, needs an amd64 node. To bump Bridge, change
`BRIDGE_VERSION` and `BRIDGE_SHA256` together, from
`https://proton.me/download/current_version_linux.json`.

All state lives under **`/data`**, meant for a persistent volume owned by uid/gid 10001 (in Kubernetes,
`fsGroup: 10001`): Bridge's config and vault (`/data/config`), message cache (`/data/data`, which also holds
Bridge's own rotated log files), cache (`/data/cache`), and its keychain. Headless Bridge has no desktop keychain,
so the entrypoint uses `pass`: on first start it creates a passphrase-less GPG key in `/data/gnupg` and a `pass`
store in `/data/password-store`, and on later starts finds them and leaves them alone. The vault key is only as
safe as the volume; treat the volume as a secret.

The entrypoint takes one optional argument:

- **No arguments**: serves Bridge non-interactively. IMAP listens on `127.0.0.1:1143` (STARTTLS), SMTP on
  `127.0.0.1:1025` (unused by `mail-mcp`). Both bind loopback only, so `mail-mcp` must share the pod's network
  namespace. Warnings and errors go to stderr. On `SIGTERM` it stops Bridge and exits 0.
- **`init`**: the interactive Bridge CLI (`bridge --cli`) against the same `/data`, for one-off sign-in.

Sign-in, once, and again whenever Bridge is signed out:

1. Scale the Deployment to 0: Bridge holds a lock on its state, so two Bridges cannot share `/data`.
2. Run a one-off pod with the same volume, an interactive TTY and the argument `init`, for example
   `kubectl run bridge-init -it --rm --restart=Never --image=ghcr.io/italolelis/proton-mail-mcp-bridge:<tag>
   --overrides=<pod spec mounting the PVC at /data, fsGroup 10001> -- init`.
3. At the `>>>` prompt: `login` (Proton username, password, then 2FA), then `info` to show the Bridge IMAP
   username and password. Store that password as the `mail-mcp` Bridge password secret. Also run
   `updates autoupdates disable`: the image runs Bridge without Proton's launcher, so a downloaded update would
   never be applied; upgrade by moving to a newer image instead.
4. `exit`, then scale the Deployment back to 1.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `MAIL_MCP_TOKEN` or `MAIL_MCP_TOKEN_FILE` | required | Bearer token MCP clients must present. |
| `MAIL_MCP_LISTEN` | `127.0.0.1:8080` | HTTP listen address for `/mcp` and `/healthz`. |
| `MAIL_MCP_BACKEND` | `bridge` | How the server reaches the mailbox: `bridge` (Bridge IMAP) or `proton` (the Proton API, ADR-0002). `proton` is under construction: it needs a session stored by the sign-in command. The `MAIL_MCP_BRIDGE_*` and `MAIL_MCP_DRAFT_REPLACEMENT` settings apply to `bridge` only; on `proton`, `update_draft` changes a draft in place and nothing moves to Trash. |
| `MAIL_MCP_SESSION_KEY_FILE` | required for `proton` | File with 32 random bytes, raw or base64 (`openssl rand -base64 32`), that seals the stored Proton session. Mount it from a secret: it must not be inside `MAIL_MCP_DATA_DIR`, so the data volume alone cannot open the session. |
| `MAIL_MCP_DATA_DIR` | required for `proton` | Existing directory on the data volume. The sealed Proton session is stored there as `proton-session` and rewritten on every refresh. Without a usable session the server runs and reports `sign_in_needed`; it never logs in by itself. |
| `MAIL_MCP_BRIDGE_ADDR` | `127.0.0.1:1143` | Bridge IMAP address. Must be a loopback IP. |
| `MAIL_MCP_BRIDGE_USERNAME` | required | Username of the Bridge IMAP credentials. |
| `MAIL_MCP_BRIDGE_PASSWORD` or `MAIL_MCP_BRIDGE_PASSWORD_FILE` | required | Password of the Bridge IMAP credentials. |
| `MAIL_MCP_BRIDGE_CA_FILE` | unset | PEM of Bridge's self-signed certificate, to pin it. Unset: the loopback STARTTLS connection is not verified. |
| `MAIL_MCP_BRIDGE_TIMEOUT` | `10s` | Bound on connecting plus one IMAP operation. |
| `MAIL_MCP_PRIMARY_ADDRESS` | required | Owner's default sender address. |
| `MAIL_MCP_ALLOWED_ADDRESSES` | primary only | Comma-separated other owner addresses drafts may use. |
| `MAIL_MCP_DRAFT_WRITES_PER_HOUR` | `10` | Hourly budget of draft creations and replacements. |
| `MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR` | `100` | Hourly budget of Thread label applications. |
| `MAIL_MCP_DRAFT_REPLACEMENT` | `disabled` | `enabled` turns on `update_draft`. Leave it disabled until the integration suite has shown, against your Bridge, that Server drafts keep their marker through a save and a restart (see "Replacing Server drafts"). While disabled, `update_draft` stays listed but refuses every call. Bridge backend only. |
| `MAIL_MCP_DRAFT_SECRET` or `MAIL_MCP_DRAFT_SECRET_FILE` | required | At least 32 characters. Signs the Message-ID of every Server draft so the server can prove, after a restart, which drafts it made. Keep it stable: a new secret orphans earlier Server drafts. |

`mail-mcp` writes one JSON audit record per tool call to stdout (tool, Thread ID when there is one, outcome,
duration). The Thread ID is recorded as a keyed hash (HMAC with `MAIL_MCP_DRAFT_SECRET`), because a Thread ID
encodes its root Message-ID, which can carry an address: records about the same Thread share one value, but the
value cannot be turned back into the ID or the address and a `request_rejected` record for each request without a valid token. Records never contain message
content, addresses, tokens or credentials. Operational logs go to stderr.

Every secret (`MAIL_MCP_TOKEN`, `MAIL_MCP_BRIDGE_PASSWORD`, `MAIL_MCP_DRAFT_SECRET`) can come from a file named by
the `_FILE` variant instead of the environment. Prefer the files: mount them read-only, readable only by the
server's user, and keep them out of images, shell history and process listings.

The hourly quotas count per mailbox, across every MCP session, in memory: a restart resets them. Lower
`MAIL_MCP_DRAFT_WRITES_PER_HOUR` and `MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR` for a new or untrusted agent; a call over
budget fails with a limit error and changes nothing.

## Starting it

```sh
MAIL_MCP_TOKEN_FILE=/run/secrets/mail-mcp-token \
MAIL_MCP_BRIDGE_USERNAME=owner@example.com \
MAIL_MCP_BRIDGE_PASSWORD_FILE=/run/secrets/bridge-imap-password \
MAIL_MCP_PRIMARY_ADDRESS=owner@example.com \
MAIL_MCP_ALLOWED_ADDRESSES=alias@example.com \
MAIL_MCP_DRAFT_SECRET_FILE=/run/secrets/mail-mcp-draft-secret \
./mail-mcp
```

On start the server:

1. Validates the whole configuration and exits with status 1, naming every bad variable (never its value), if any
   is missing or invalid, including a Bridge address that is not a loopback IP.
2. Ensures the four Triage labels exist under `Labels/` in Bridge. If Bridge is not up yet it logs a warning to
   stderr and carries on; `label_thread` creates a missing label when first used.
3. Listens on `MAIL_MCP_LISTEN` and logs `mail-mcp listening`. It does not wait for Bridge: `/healthz` says when
   the mailbox is usable.

`SIGTERM` or `SIGINT` drains in-flight requests for up to 10 seconds and exits 0.

## Signing in to Proton (Proton backend)

With `MAIL_MCP_BACKEND=proton` the server never logs in by itself: it restores a session the mailbox owner stored
once with the `sign-in` subcommand of the same binary. Run it interactively, with the same `MAIL_MCP_DATA_DIR` and
`MAIL_MCP_SESSION_KEY_FILE` as the server; it needs none of the server's other settings.

```sh
MAIL_MCP_DATA_DIR=/data \
MAIL_MCP_SESSION_KEY_FILE=/run/secrets/mail-mcp-session-key \
./mail-mcp sign-in
```

In a cluster, run it as a one-off pod with a terminal attached that mounts the server's data volume and session
key secret, for example `kubectl run mail-mcp-sign-in -it --rm --restart=Never --image=ghcr.io/italolelis/proton-mail-mcp:<tag> --overrides=<pod spec with the volume, the secret and the two variables> -- sign-in`.
The image's entrypoint is the binary, so the argument is just `sign-in`. The data directory must be writable by
the image's user (uid 65532).

It asks, on the terminal, for:

1. the Proton username;
2. the password (not echoed);
3. the current TOTP code, if the account has two-factor authentication;
4. the mailbox password, if the account uses two-password mode.

If Proton asks for human verification, it prints a `https://verify.proton.me/...` URL. Open it in any browser,
solve the challenge, then press ENTER: the sign-in is retried with the challenge's token (and asks for a fresh TOTP
code). Proton may ask up to three times.

On success it prints `Signed in.`, stores the sealed session as `proton-session` in the data directory and exits 0.
A running server picks the new session up on its next request, without a restart. Signing in again replaces the
stored session; do so whenever `mailbox_status` or `/healthz` reports `sign_in_needed`.

It fails with status 1, a one-line reason on stderr and nothing stored when:

| Message | Cause |
|---|---|
| `Proton refused the username or password` | Wrong username or password. |
| `Proton refused the TOTP code` | Wrong or expired TOTP code. |
| `the mailbox password does not unlock the account's keys` | Wrong mailbox password (two-password mode), or a password that does not unlock the keys. |
| `human verification was not completed; ...` | The input ended (Ctrl-D) instead of ENTER, or Proton still asked for verification after three tries. |
| `the account's second factor is not TOTP; only TOTP is supported` | The account uses a security key only; add TOTP to it. |
| `sign-in cancelled` | Ctrl-C, or the input ended at a prompt. |

A sign-in that fails after Proton accepted the password also ends that Proton session, so nothing is left behind.

## Connecting an agent

Give the agent the MCP endpoint (`http://<host>:<port>/mcp`, streamable HTTP) and the bearer token, nothing else.
The client sends `Authorization: Bearer <token>` on every request. A wrong or missing token gets `401` with
`WWW-Authenticate: Bearer realm="mail-mcp"` and an audit record `request_rejected`; the server never reveals
whether the token was close. To rotate the token, change the secret and restart; existing sessions end.

The listener speaks plain HTTP. Keep it on loopback or a private network and put TLS in front of it (a reverse
proxy or the platform's ingress) if an agent reaches it across hosts.

## Endpoints

- `POST/GET/DELETE /mcp`: MCP streamable HTTP. Every request needs `Authorization: Bearer <token>`; without it the
  server answers 401 before any MCP processing, so a client cannot initialize, list tools or call them.
- `GET /healthz`: `200 {"access":"ok"}` or `503 {"access":"unreachable"|"auth_failed"|"error"}`. No
  authentication and no mailbox details. It runs the same check as `mailbox_status` on every request, so it
  recovers as soon as Bridge does.

## What the access check can and cannot tell

The check dials Bridge, logs in over STARTTLS and lists the mailboxes. Its states:

| State | Meaning |
|---|---|
| `ok` | Bridge is reachable, accepted the login and served the mailbox list. |
| `unreachable` | Connection refused, reset or timed out: Bridge is down or restarting. |
| `auth_failed` | Bridge refused the IMAP login. |
| `error` | Bridge answered but the mailbox list failed. |

Upstream session signals Bridge exposes over IMAP (from the Bridge v3.27.2 source):

- **Proton session revoked or refresh failed.** Bridge signs the account out and removes it from its IMAP server:
  open IMAP sessions are closed and every new LOGIN gets `NO`. The port stays up.
- **Wrong Bridge IMAP credentials, unknown or disabled address, account not loaded at startup.** LOGIN gets the same `NO`.
  IMAP cannot tell this apart from a revoked session, so both are `auth_failed`; the Bridge app or CLI shows which.
- **Proton unreachable (network down).** Bridge keeps serving its local cache with no IMAP signal. Reads succeed;
  writes that go through Proton (label copies, draft appends, mailbox creation) fail with `NO`, often after long
  timeouts.
- **Bridge stopped or restarting.** TCP connection refused or reset; the Mail server reconnects on the next call.

Recovery needs no action on the Mail server: it reconnects to Bridge on the next call, so `/healthz` returns to
`200 ok` as soon as Bridge does. What to do per state:

| `/healthz` | Operator action |
|---|---|
| `unreachable` | Start or restart Bridge; check it shares the server's network namespace and listens on `MAIL_MCP_BRIDGE_ADDR`. |
| `auth_failed` | Open Bridge (`bridge --cli`, then `info`): sign the account back in if it was signed out, or update the Bridge IMAP credentials secret if Bridge regenerated them, then restart `mail-mcp`. |
| `error` | Bridge is up but cannot list mailboxes, usually during its initial sync; wait, then check Bridge's logs. |

So `ok` establishes that cached mail is readable. A successful read of cached mail cannot establish that Bridge
is in sync with Proton or that writes will succeed; write failures surface on the write tools themselves.

## Confirming saved drafts stay unsent

`mail-mcp` has no send path: no SMTP client, no send tool, and Bridge only sends what arrives on its SMTP port.
Drafts go to the Drafts mailbox through IMAP `APPEND` with the `\Draft` flag, and Bridge stores them as drafts.
To confirm on a running deployment:

1. Every draft tool returns `"unsent": true`; the audit log records the call without addresses or content.
2. In Proton Mail (web or app) the draft is in **Drafts**, opens in the composer, and is absent from **Sent**.
3. Over IMAP, the draft's copy in `Drafts` carries `\Draft` and no copy with its Message-ID is in `Sent`. The
   integration suite checks exactly this for each draft it creates.

The owner sends a draft, if at all, from Proton Mail after reviewing it.

## Replacing Server drafts

Replacement is off until the operator turns it on with `MAIL_MCP_DRAFT_REPLACEMENT=enabled`: a replacement moves
the older version to Trash, so the server must first be able to recognise its own drafts through your Bridge. Run
the integration suite (it enables replacement for its own server processes) against a disposable mailbox; when
`TestBridgeNewDraftOwnershipAfterRestartAndReplacement` passes, the round trip is verified and you can enable it.
Until then `update_draft` refuses every call with "draft replacement disabled until the Bridge round trip is
verified", and agents revise by creating a new draft instead.

`update_draft` saves and verifies the revision first, then moves the older version to Trash. If that move fails,
Drafts holds two versions with the same draft ID until a repeat of the update finishes the cleanup. Because the owner
may edit one of those versions in Proton Mail meanwhile, the server only moves a version to Trash when it can prove
the version is still exactly what the server wrote:

- Each version's Message-ID carries, after the draft ID, a stamp: an HMAC (keyed with `MAIL_MCP_DRAFT_SECRET`) over
  the draft ID and the version's sender, recipients, subject and body, normalised so Bridge's round trip does not
  change it (lower-case sorted addresses, collapsed subject spaces, LF line endings, no trailing spaces).
- When Drafts holds one version, the update replaces it as before.
- When Drafts holds several versions, the update goes ahead only if every one still matches its stamp. Otherwise it
  fails with `conflict`, writes nothing and moves nothing; the owner keeps the version they want, moves the others to
  Trash, and the agent retries.

A draft saved before stamps existed has none, so it can still be replaced while it has one version, but a
failed cleanup on it needs the owner to tidy Drafts by hand.

## Reply drafts through stock Bridge

Bridge forwards only the subject, recipients, body and Message-ID of an appended draft. It drops `In-Reply-To` and
`References` and sets no Proton reply parent. The Mail server still writes both headers, and it recognises a Reply
draft after a restart from the signed Message-ID alone, so the dropped headers do not affect it.

Where Proton Mail shows such a draft is **not yet observed**. To record it, run
`TestBridgeReplyDraftRoundTripAfterRestart` (see below) against a disposable mailbox with
`MAIL_MCP_IT_KEEP_REPLY_DRAFT=1`, open the kept `Re: mail-mcp it reply …` draft in the Proton Mail web app, note here whether it opens
inside the original Thread or on its own, then delete the draft and its seeded message. Until then, assume it
opens on its own.

## Deployment contract

What any deployment must provide; the homelab project applies it with its own manifests, which do not belong in this
repository.

- **Artifact**: the `mail-mcp` image (or a `dist/` binary) for linux/amd64 or linux/arm64. Entrypoint `/mail-mcp`,
  no arguments, runs as a non-root user with a read-only root filesystem.
- **Network**: Bridge's IMAP port is reachable from `mail-mcp` on a loopback IP. Run both in one network namespace
  (one pod, or one host) and do not publish Bridge's ports. Set `MAIL_MCP_LISTEN` to the address agents reach
  (inside a container, `0.0.0.0:8080`); expose only that port, only to agents, behind TLS if it leaves the host.
- **Bridge**: one Bridge instance, signed in to the mailbox, in combined address mode, with its vault, keychain and
  cache on a persistent volume owned by Bridge alone. `mail-mcp` needs none of Bridge's files. With the
  `proton-mail-mcp-bridge` image (see [Container images](#container-images)): a sidecar in the same pod, no
  arguments, the volume at `/data` writable by uid/gid 10001, an amd64 node, and sign-in through the one-off
  `init` pod while the Deployment is scaled to 0.
- **Secrets**, mounted as files and passed by `_FILE`: the bearer token (≥32 characters), the Bridge IMAP password,
  and the draft secret (≥32 characters, never rotated casually: a new one orphans existing Server drafts).
  Optionally Bridge's certificate for `MAIL_MCP_BRIDGE_CA_FILE`.
- **Configuration**: `MAIL_MCP_BRIDGE_USERNAME`, `MAIL_MCP_PRIMARY_ADDRESS`, `MAIL_MCP_ALLOWED_ADDRESSES`, and the
  quota overrides if the defaults (10 draft writes and 100 label applications per hour) do not fit.
- **Probes**: `GET /healthz` on the listen port, no authentication. Use it for readiness and alerting, not for
  liveness: a `503` means Bridge needs attention, and restarting `mail-mcp` will not fix it. For liveness, a TCP
  check on the listen port is enough.
- **Logs**: stdout carries the audit stream (one JSON object per line); stderr carries operational logs. Collect
  both; neither holds message content, addresses or secrets.
- **Shutdown**: `SIGTERM`, with a grace period of at least 10 seconds.
- **Replicas**: one. Quotas are in memory per process, so more replicas would multiply the budgets.

## Integration suite against Bridge

`test/integration` is one opt-in suite that drives the server only through `/mcp` and `/healthz`, like an agent and
a monitor, against a live Bridge. A direct IMAP session is used only to seed disposable messages, inspect what Bridge
stored and clean up. Use a disposable mailbox: the suite appends test messages and drafts, and moves everything it
creates to Trash at the end.

```sh
MAIL_MCP_BRIDGE_IT=1 MAIL_MCP_TOKEN=... MAIL_MCP_BRIDGE_USERNAME=... MAIL_MCP_BRIDGE_PASSWORD=... \
MAIL_MCP_PRIMARY_ADDRESS=... MAIL_MCP_ALLOWED_ADDRESSES=... MAIL_MCP_DRAFT_SECRET=... \
go test -tags integration ./test/integration/ -v
```

| Test | Covers |
|---|---|
| `TestBridgeStatusHealthAndAuthentication` | `/healthz` ok, `401` without a token, `mailbox_status` identities and the four Triage labels after startup; logs which allowed addresses have visible mail (address mode). |
| `TestBridgeThreadsAcrossFoldersFilteringSafeReadsAndLabels` | A seeded INBOX message and Sent reply list and read as one Thread; subject, from, to, since and label filters; HTML link reduced to its domain; read state unchanged; `label_thread` add-only and idempotent, the message stays in INBOX. |
| `TestBridgeNewDraftOwnershipAfterRestartAndReplacement` | `create_draft` stored unsent with `\Draft` and the marker intact, not in Sent; a second server process replaces it twice; Drafts holds the newest version, Trash the two older ones; with a byte-identical second version in Drafts, the next update accepts both, so content stamps survive Bridge. |
| `TestBridgeUpdateDraftLeavesOtherDraftsUntouched` | A draft appended straight to Drafts with an ordinary Message-ID, and one copying the marker's shape and domain without the secret: `update_draft` rejects both, and both stay in Drafts unchanged and out of Trash. |
| `TestBridgeReplyDraftRoundTripAfterRestart` | `save_reply_draft` on a seeded message; a second process revises it as a Reply draft; logs which reply headers Bridge kept. |
| `TestBridgeHealthAcrossAnOutage` | Only with `MAIL_MCP_IT_OBSERVE_HEALTH=3m`: polls `/healthz` while the operator stops, restarts or signs out Bridge, logs each transition and requires recovery to `ok`. |

Without `MAIL_MCP_BRIDGE_IT=1` every live test skips, so routine `go test -tags integration ./...` needs no
credentials; `TestSuiteSelfCheckAgainstTheIMAPFake` then runs the same scenarios against the in-process IMAP fake to
prove the suite itself works (it says nothing about Bridge). Each live test logs its findings as `observed: …`
lines.

### Bridge behaviour observations

None of these has been recorded against a live Bridge yet. Record each result here, with the Bridge version, after
running the suite.

| Behaviour | Status | How to observe |
|---|---|---|
| Address mode | **Pending.** Assumed: combined mode lets one login see every address's mail. | Run `TestBridgeStatusHealthAndAuthentication` with every alias in `MAIL_MCP_ALLOWED_ADDRESSES` and some mail to each. In combined mode each line reads `visible=true`; in split mode only the login address does. Repeat after switching Bridge to split mode to confirm the difference. |
| Upstream session visibility | **Pending.** Expected from the Bridge v3.27.2 source (see above): a revoked session gives `auth_failed`; Proton offline keeps `ok`. | Run `TestBridgeHealthAcrossAnOutage` with `MAIL_MCP_IT_OBSERVE_HEALTH=5m`. During the window: stop and start Bridge (expect `unreachable` then `ok`); sign the account out in `bridge --cli` and back in (expect `auth_failed` then `ok`); cut the host's internet (expect `ok` throughout). |
| Reply draft web placement | **Pending.** Assumed: it opens on its own, outside the Thread. | Run `TestBridgeReplyDraftRoundTripAfterRestart` with `MAIL_MCP_IT_KEEP_REPLY_DRAFT=1`, then open the kept draft in the Proton Mail web app (see "Reply drafts through stock Bridge"). |
| Reply headers on append | **Pending.** Expected from the Bridge source: `In-Reply-To` and `References` dropped. | The reply test logs `reply headers kept In-Reply-To=… References=…`. |

## Live suite against Proton

`test/live` is the opt-in suite for the Proton backend. It runs the server as deployed against your real Proton
**test** account and drives it only through its MCP tools. It needs the `live` build tag and `MAIL_MCP_LIVE=1`, so
plain `go test ./...` and CI never run it. It never signs in: it restores the session you stored with `sign-in`.

You need:

- a Proton test account, signed in with `mail-mcp sign-in` (see "Signing in to Proton"), with the data directory
  and session key below;
- a test conversation in that account: a subject unique to it, at least one message received from someone else,
  and no `Triage: FYI` label.

```sh
MAIL_MCP_LIVE=1 \
MAIL_MCP_DATA_DIR=... MAIL_MCP_SESSION_KEY_FILE=... \
MAIL_MCP_PRIMARY_ADDRESS=... MAIL_MCP_DRAFT_SECRET=... \
MAIL_MCP_LIVE_SUBJECT='text unique to the test subject' \
MAIL_MCP_LIVE_MESSAGES=3 \
go test -tags live ./test/live/ -run TestLiveProton -v -count=1 -timeout 30m
```

`MAIL_MCP_LIVE_MESSAGES` (optional) is the number of messages Proton Mail shows in the test conversation; the suite
fails if its Thread holds a different number. `MAIL_MCP_DRAFT_SECRET` is any string of 32 or more characters; keep it
the same between runs. `MAIL_MCP_ALLOWED_ADDRESSES` and the limits are read as for the server.

`TestLiveProton` runs two server processes in turn (a deploy and a restart) and checks Proton directly after each.
It covers:

- the stored session restoring, and again after the restart with the rotated refresh token each process saved;
- `list_threads` and `read_thread` on the test conversation; each message carrying the Thread's `ConversationID` in
  Proton; the read state unchanged;
- `label_thread` adding `Triage: FYI` once;
- `save_reply_draft` landing with the parent's `ConversationID`, and `create_draft`;
- the Server draft marker surviving create, `update_draft` after the restart, and a second update;
- draft bodies coming back equal apart from line endings; it logs whether Proton stores CRLF.

At the end it takes `Triage: FYI` off the conversation and deletes its two drafts. Findings are logged as
`observed: …` lines; manual steps as `MANUAL: …` lines.

Manual steps:

1. **Human verification**: complete it in the browser during `sign-in`. The suite cannot check it otherwise.
2. **Reply placement**: run with `MAIL_MCP_LIVE_PAUSE=3m`. During the pause, open the test conversation in Proton
   Mail: the Reply draft must show inside it, not as a conversation of its own.
3. **Owner-changed drafts** (optional): run with `MAIL_MCP_LIVE_KEEP_DRAFTS=1`, which keeps the two drafts and logs
   their IDs. In Proton Mail, edit one and delete the other. Then run
   `MAIL_MCP_LIVE_DRAFT_IDS=<the logged IDs> go test -tags live ./test/live/ -run TestLiveOwnerTouchedDrafts -v -count=1`,
   with the same variables. It logs whether each marker survived and what `update_draft` answers, then deletes the
   drafts that still carry a marker. Delete any other draft starting with `mail-mcp live` by hand.
4. **TOTP errors**: the error codes for a wrong or unfinished TOTP step come from the fake server, not from Proton.
   Check them by hand with `sign-in` against a scratch data directory, so the stored session is untouched:
   - type a wrong TOTP code. Expect `Proton refused the TOTP code`. A `send the TOTP code: …` message means Proton
     answers otherwise; record it.
   - at the TOTP prompt press Ctrl-D. Expect `sign-in cancelled`, nothing stored, and no leftover session in Proton
     Mail's session list.
