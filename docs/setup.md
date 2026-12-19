# Running mail-mcp

`mail-mcp` is the **Mail server**. It reaches one Proton mailbox through the Proton API, with Proton's Go client library
`go-proton-api` ([ADR 0002](adr/0002-access-proton-mail-through-the-proton-api.md)). It holds the mailbox
session itself: the owner signs in once with `mail-mcp sign-in`, and the server restores that session, refreshes it
and keeps it sealed on a data volume. Agents reach it over MCP (streamable HTTP) with a bearer token.

It serves seven tools and nothing else: `mailbox_status`, `list_threads`, `read_thread`, `label_thread`
(the four fixed Triage labels, add-only), `create_draft`, `save_reply_draft` and `update_draft`. No tool sends, deletes,
moves or unlabels mail, and `update_draft` changes a Server draft in place. A test
(`TestAuthenticatedClientDiscoversExactlyTheSevenReleaseTools`) pins the registry to exactly these seven.

## Prerequisites

- **A Proton account** whose second factor, if any, is TOTP (a security key alone is not supported). The owner
  signs in once with `mail-mcp sign-in` (see [Signing in to Proton](#signing-in-to-proton)).
- **The trusted sender set**: the primary address (`MAIL_MCP_PRIMARY_ADDRESS`) and the other addresses drafts may be
  sent from (`MAIL_MCP_ALLOWED_ADDRESSES`). Together they are the owner's identities: `create_draft` accepts only these
  as `from`, a Reply draft is sent from whichever of them the incoming message was addressed to, and reply-all never
  copies them. Each must be an address of the Proton account; startup stops on one that is not. Addresses of the
  account that you leave out are never used.
- **A bearer token** of at least 32 characters, for example `openssl rand -hex 32`. Agents get this token and
  nothing else.
- **A draft secret** of at least 32 characters, kept stable (see [Configuration](#configuration)).
- **A session key**: 32 random bytes, for example `openssl rand -base64 32`, stored as a secret outside the data
  volume (see [Session key and data volume](#session-key-and-data-volume)).
- **A data volume**: a persistent directory the server can write, for the sealed session.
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

The binary writes only to `MAIL_MCP_DATA_DIR` and needs outbound HTTPS to the Proton API. Its Thread index lives
in memory and is rebuilt from Proton on every start.

## Container image

CI (`.github/workflows/main.yml`) builds one image on every push and pull request, for both platforms, and
publishes it to GHCR only on pushes to `main` and `v*` tags:

| Image | Built from | Platforms | User |
|---|---|---|---|
| `ghcr.io/italolelis/proton-mail-mcp` | `Dockerfile` | linux/amd64, linux/arm64 | distroless `nonroot` (uid/gid 65532) |

Tags: the branch name (`main`), `pr-<n>` (built, not pushed), `sha-<short>` for every published commit, and for a
`vX.Y.Z` tag `X.Y.Z`, `X.Y` and `X` plus `latest`. Pin a deployment to a semver or `sha-` tag. The GHCR package
does not exist until the first publish from `main` creates it; it starts private, so make it public or give the
cluster a pull secret.

The entrypoint is `/mail-mcp`. With no arguments it serves; with `sign-in` it runs the owner's sign-in (see
[Signing in to Proton](#signing-in-to-proton)). Mount the data volume writable by uid/gid 65532 (in Kubernetes,
`fsGroup: 65532`).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `MAIL_MCP_TOKEN` or `MAIL_MCP_TOKEN_FILE` | required | Bearer token MCP clients must present. |
| `MAIL_MCP_LISTEN` | `127.0.0.1:8080` | HTTP listen address for `/mcp` and `/healthz`. |
| `MAIL_MCP_DATA_DIR` | required | Existing directory on the data volume. The sealed Proton session is stored there as `proton-session` and rewritten on every refresh. Without a usable session the server runs and reports `sign_in_needed`; it never logs in by itself. |
| `MAIL_MCP_SESSION_KEY_FILE` | required | File with 32 random bytes, raw or base64 (`openssl rand -base64 32`), that seals the stored Proton session. Mount it from a secret: it must not be inside `MAIL_MCP_DATA_DIR`, so the data volume alone cannot open the session. |
| `MAIL_MCP_PRIMARY_ADDRESS` | required | Owner's default sender address; an address of the Proton account. |
| `MAIL_MCP_ALLOWED_ADDRESSES` | primary only | Comma-separated other owner addresses drafts may use; each an address of the Proton account. |
| `MAIL_MCP_DRAFT_WRITES_PER_HOUR` | `10` | Hourly budget of draft creations and updates. |
| `MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR` | `100` | Hourly budget of Thread label applications. |
| `MAIL_MCP_DRAFT_SECRET` or `MAIL_MCP_DRAFT_SECRET_FILE` | required | At least 32 characters. Signs the marker every Server draft carries, so the server can prove, after a restart, which drafts it made. Keep it stable: a new secret orphans earlier Server drafts. |

`mail-mcp` writes one JSON audit record per tool call to stdout (tool, Thread ID when there is one, outcome,
duration), and a `request_rejected` record for each request without a valid token. The Thread ID is recorded as a
keyed hash (HMAC with `MAIL_MCP_DRAFT_SECRET`): records about the same Thread share one value, but the value cannot
be turned back into the ID. Records never contain message content, addresses, tokens or credentials. Operational
logs go to stderr.

Every secret (`MAIL_MCP_TOKEN`, `MAIL_MCP_DRAFT_SECRET`) can come from a file named by the `_FILE` variant instead
of the environment; the session key is always a file. Prefer the files: mount them read-only, readable only by the
server's user, and keep them out of images, shell history and process listings.

The hourly quotas count per mailbox, across every MCP session, in memory: a restart resets them. Lower
`MAIL_MCP_DRAFT_WRITES_PER_HOUR` and `MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR` for a new or untrusted agent; a call over
budget fails with a limit error and changes nothing.

## Session key and data volume

The Proton session is the **Mailbox credential**: whoever holds it controls the mailbox, sending and deleting
included. The server keeps it in two parts that must stay apart:

- **The data volume** (`MAIL_MCP_DATA_DIR`) holds `proton-session`: the session UID, the refresh token and the key
  passphrase, sealed with AES-256-GCM. `sign-in` writes it; the server rewrites it each time Proton rotates the
  refresh token. Nothing else is stored; the Thread index is rebuilt in memory on every start.
- **The session key** (`MAIL_MCP_SESSION_KEY_FILE`) opens it. Keep it in a secret store, never on the data volume;
  the server refuses to start if the key file is inside the data directory.

A copy of the volume without the key, or of the key without the volume, does not open the mailbox. To rotate the
key, or after losing it or the volume, create a new key and sign in again: the old file can no longer be opened, so
the server reports `sign_in_needed` until the new session is stored. To revoke the server's access, end its session
in Proton Mail's session list, or delete `proton-session`.

## Starting it

```sh
MAIL_MCP_TOKEN_FILE=/run/secrets/mail-mcp-token \
MAIL_MCP_DATA_DIR=/data \
MAIL_MCP_SESSION_KEY_FILE=/run/secrets/mail-mcp-session-key \
MAIL_MCP_PRIMARY_ADDRESS=owner@example.com \
MAIL_MCP_ALLOWED_ADDRESSES=alias@example.com \
MAIL_MCP_DRAFT_SECRET_FILE=/run/secrets/mail-mcp-draft-secret \
./mail-mcp
```

On start the server:

1. Validates the whole configuration and exits with status 1, naming every bad variable (never its value), if any
   is missing or invalid, including a session key inside the data directory.
2. Listens on `MAIL_MCP_LISTEN` and logs `mail-mcp listening`. It does not wait for Proton: `/healthz` says when
   the mailbox is usable.
3. In the background, restores the stored session, checks that every allowed address is an address of the account,
   builds the Thread index from the mailbox's metadata and keeps it current from Proton's event stream, then
   ensures the four Triage labels exist. While Proton is unreachable, the session needs a sign-in or Proton refuses
   to create a label, it logs a warning to stderr and retries, waiting up to 30 seconds between attempts, and logs
   `startup complete` once done. Reads work as soon as the index is built, even while the labels are retried.
   An allowed address the account lacks stops the server with status 1, naming the address.

`SIGTERM` or `SIGINT` drains in-flight requests for up to 10 seconds and exits 0.

## Signing in to Proton

The server never logs in by itself: it restores a session the mailbox owner stored once with the `sign-in`
subcommand of the same binary. Run it interactively, with the same `MAIL_MCP_DATA_DIR` and
`MAIL_MCP_SESSION_KEY_FILE` as the server; it needs none of the server's other settings.

```sh
MAIL_MCP_DATA_DIR=/data \
MAIL_MCP_SESSION_KEY_FILE=/run/secrets/mail-mcp-session-key \
./mail-mcp sign-in
```

In a cluster, run it as a one-off pod with a terminal attached that mounts the server's data volume and session
key secret, for example `kubectl run mail-mcp-sign-in -it --rm --restart=Never --image=ghcr.io/italolelis/proton-mail-mcp:<tag> --overrides=<pod spec with the volume, the secret and the two variables> -- sign-in`.
The image's entrypoint is the binary, so the argument is just `sign-in`. The data directory must be writable by
the image's user (uid 65532). The server can keep running meanwhile: the sign-in only writes the session file.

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
- `GET /healthz`: `200 {"access":"ok"}` or `503 {"access":"unreachable"|"sign_in_needed"|"index_building"|"error"}`.
  No authentication and no mailbox details. It runs the same check as `mailbox_status` on every request, so it
  recovers as soon as the mailbox does.

## What the access check can and cannot tell

The check asks Proton for the account's labels with the stored session and looks at the Thread index. Its states:

| State | Meaning | Operator action |
|---|---|---|
| `ok` | The session is valid, Proton answered just now, and the first index build has completed. | None. |
| `index_building` | Proton answers, but the first index build since the server started has not completed. Tools that need Threads wait for it briefly, then fail with "the mailbox index is still being built". | Wait; a large mailbox takes longer. |
| `sign_in_needed` | There is no stored session, the key does not open it, or Proton refused, expired or revoked it. | Run `sign-in` (below). |
| `unreachable` | Proton did not answer, or answered that it is unavailable or rate-limiting. | Check the pod's outbound network and Proton's status; the server retries by itself. |
| `error` | Proton answered with any other failure. | Check the server's stderr. |

`ok` does not prove that writes will succeed; write failures surface on the write tools themselves.

### Recovering from "sign-in needed"

`mailbox_status` and `/healthz` report `sign_in_needed`, and every tool that reads or writes mail fails with
"Proton sign-in needed; check mailbox_status". The server keeps running and does not ask Proton again until the
stored session changes. To recover:

1. Run `mail-mcp sign-in` with the server's `MAIL_MCP_DATA_DIR` and `MAIL_MCP_SESSION_KEY_FILE` (in a cluster, the
   one-off pod in [Signing in to Proton](#signing-in-to-proton)). The server can keep running meanwhile.
2. Check `/healthz`: the server picks up the new session on its next request, without a restart, and reports `ok`
   once Proton accepts it. If the first index build had not completed, it reports `index_building` until it has.

## Confirming saved drafts stay unsent

`mail-mcp` has no send path: no tool sends, and the server never calls Proton's send endpoint. Drafts are created
and updated through Proton's draft API, and Proton keeps them in Drafts. To confirm on a running deployment:

1. Every draft tool returns `"unsent": true`; the audit log records the call without addresses or content.
2. In Proton Mail (web or app) the draft is in **Drafts**, opens in the composer, and is absent from **Sent**. A
   Reply draft opens inside the conversation it answers.

The owner sends a draft, if at all, from Proton Mail after reviewing it.

## Server drafts

A Server draft carries a marker in its `ExternalID` (the Message-ID Proton gives it): the draft ID, an HMAC with
`MAIL_MCP_DRAFT_SECRET` that only this server can produce, and a stamp of the content it last wrote. The server
keeps no other record, so it recognises its drafts after a restart, and never touches a draft without a valid
marker, such as the owner's own.

`update_draft` changes a Server draft in place: it finds the one draft carrying the draft ID, reads it back from
Proton to check the marker again, and rewrites it with a fresh stamp. Nothing moves to Trash. A Server draft the
owner moved to Trash or deleted is not found.

## Deployment contract

What any deployment must provide; the homelab project applies it with its own manifests, which do not belong in this
repository.

- **Artifact**: the `mail-mcp` image (or a `dist/` binary) for linux/amd64 or linux/arm64. Entrypoint `/mail-mcp`,
  no arguments, runs as a non-root user with a read-only root filesystem.
- **Network**: outbound HTTPS to the Proton API. Set `MAIL_MCP_LISTEN` to the address agents reach (inside a
  container, `0.0.0.0:8080`); expose only that port, only to agents, behind TLS if it leaves the host.
- **Data volume**: a persistent volume mounted at `MAIL_MCP_DATA_DIR`, writable by the server's user (65532 for the
  image), used by this server alone. Treat it as sensitive: with the session key it opens the mailbox.
- **Secrets**, mounted as files: the bearer token (≥32 characters, `MAIL_MCP_TOKEN_FILE`), the draft secret
  (≥32 characters, `MAIL_MCP_DRAFT_SECRET_FILE`, never rotated casually: a new one orphans existing Server drafts),
  and the session key (32 random bytes, `MAIL_MCP_SESSION_KEY_FILE`, outside the data volume).
- **Configuration**: `MAIL_MCP_DATA_DIR`, `MAIL_MCP_PRIMARY_ADDRESS`, `MAIL_MCP_ALLOWED_ADDRESSES`, and the quota
  overrides if the defaults (10 draft writes and 100 label applications per hour) do not fit.
- **Sign-in**: once, and again whenever the server reports `sign_in_needed`, through a one-off interactive pod with
  the same volume, secret and variables (see [Signing in to Proton](#signing-in-to-proton)).
- **Probes**: `GET /healthz` on the listen port, no authentication. Use it for readiness and alerting, not for
  liveness: a `503` means Proton or the session needs attention, and restarting `mail-mcp` will not fix it. For
  liveness, a TCP check on the listen port is enough.
- **Logs**: stdout carries the audit stream (one JSON object per line); stderr carries operational logs. Collect
  both; neither holds message content, addresses or secrets.
- **Shutdown**: `SIGTERM`, with a grace period of at least 10 seconds.
- **Replicas**: one. Quotas are in memory per process, so more replicas would multiply the budgets, and two
  processes would rotate the one stored session against each other.

## Deployment follow-up (homelab)

The homelab repository still deploys the Bridge release. To move it to this one:

1. **Drop the Bridge container** (the `proton-mail-mcp-bridge` sidecar) and its volume and secrets: the Bridge IMAP
   password and any Bridge certificate. Remove the `MAIL_MCP_BRIDGE_*`, `MAIL_MCP_BACKEND` and
   `MAIL_MCP_DRAFT_REPLACEMENT` variables; the server ignores them.
2. **Add the session-key secret**: create 32 random bytes (`openssl rand -base64 32`) as a secret and mount it as a
   file outside the data volume, named by `MAIL_MCP_SESSION_KEY_FILE`.
3. **Set `MAIL_MCP_DATA_DIR`** to a persistent volume mounted into the `mail-mcp` container, writable by uid/gid
   65532 (`fsGroup: 65532`).
4. **Unpin the node**: Bridge was amd64 only; the `mail-mcp` image is amd64 and arm64, so drop the amd64 node
   selector or affinity.
5. **Run `sign-in` once** in a one-off pod with the same volume, secret and variables (see
   [Signing in to Proton](#signing-in-to-proton)), then check that `/healthz` reports `ok`.

## Live suite against Proton

`test/live` is the opt-in suite against the Proton API. It runs the server as deployed against your real Proton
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
