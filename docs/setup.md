# Running mail-mcp

`mail-mcp` is the **Mail server**. It reaches one Proton mailbox through Proton Mail Bridge's IMAP service on
loopback ([ADR 0001](adr/0001-proton-api-not-bridge.md): Bridge handles Proton sign-in, session state and
decryption; the Mail server holds only Bridge's IMAP credentials). Agents reach it over MCP (streamable HTTP) with a
bearer token.

This first slice serves one tool, `mailbox_status`, and the `/healthz` endpoint.

## Prerequisites

- **Proton Mail Bridge**, signed in to the mailbox, running on the same host or network namespace as `mail-mcp`.
  Keep Bridge's vault, keychain and cache on persistent storage, so a restart does not sign it out or resync the
  mailbox.
- **Bridge's IMAP credentials**: the username (an address of the account) and the Bridge-generated password,
  shown by `bridge --cli` → `info` or in the Bridge app. This is not the Proton password. Treat it as a secret.
- **Address mode**: use combined mode (Bridge's default) so one IMAP login sees the whole mailbox. In split mode
  each address is a separate IMAP account and the Mail server sees only the login address's mail.
- **The owner's addresses**: Bridge IMAP has no command that lists the account's addresses, so the operator
  supplies the primary address and the other addresses drafts may be sent from.
- **A bearer token** of at least 32 characters, for example `openssl rand -hex 32`. Agents get this token and
  nothing else.
- Go 1.27 to build (`mise install` reads `mise.toml`): `go build -o mail-mcp ./cmd/mail-mcp`.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `MAIL_MCP_TOKEN` or `MAIL_MCP_TOKEN_FILE` | required | Bearer token MCP clients must present. |
| `MAIL_MCP_LISTEN` | `127.0.0.1:8080` | HTTP listen address for `/mcp` and `/healthz`. |
| `MAIL_MCP_BRIDGE_ADDR` | `127.0.0.1:1143` | Bridge IMAP address. Must be a loopback IP. |
| `MAIL_MCP_BRIDGE_USERNAME` | required | Bridge IMAP username. |
| `MAIL_MCP_BRIDGE_PASSWORD` or `MAIL_MCP_BRIDGE_PASSWORD_FILE` | required | Bridge-generated IMAP password. |
| `MAIL_MCP_BRIDGE_CA_FILE` | unset | PEM of Bridge's self-signed certificate, to pin it. Unset: the loopback STARTTLS connection is not verified. |
| `MAIL_MCP_BRIDGE_TIMEOUT` | `10s` | Bound on connecting plus one IMAP operation. |
| `MAIL_MCP_PRIMARY_ADDRESS` | required | Owner's default sender address. |
| `MAIL_MCP_ALLOWED_ADDRESSES` | primary only | Comma-separated other owner addresses drafts may use. |
| `MAIL_MCP_DRAFT_WRITES_PER_HOUR` | `10` | Hourly budget of draft creations and replacements. |
| `MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR` | `100` | Hourly budget of Thread label applications. |
| `MAIL_MCP_DRAFT_SECRET` or `MAIL_MCP_DRAFT_SECRET_FILE` | required | At least 32 characters. Signs the Message-ID of every Server draft so the server can prove, after a restart, which drafts it made. Keep it stable: a new secret orphans earlier Server drafts. |

`mail-mcp` writes one JSON audit record per tool call to stdout (tool, Thread ID when there is one, outcome,
duration) and a `request_rejected` record for each request without a valid token. Records never contain message
content, addresses, tokens or credentials. Operational logs go to stderr.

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
- **Wrong Bridge password, unknown or disabled address, account not loaded at startup.** LOGIN gets the same `NO`.
  IMAP cannot tell this apart from a revoked session, so both are `auth_failed`; the Bridge app or CLI shows which.
- **Proton unreachable (network down).** Bridge keeps serving its local cache with no IMAP signal. Reads succeed;
  writes that go through Proton (label copies, draft appends, mailbox creation) fail with `NO`, often after long
  timeouts.
- **Bridge stopped or restarting.** TCP connection refused or reset; the Mail server reconnects on the next call.

So `ok` establishes that cached mail is readable. A successful read of cached mail cannot establish that Bridge
is in sync with Proton or that writes will succeed; write failures surface on the write tools themselves.

## Reply drafts through stock Bridge

Bridge forwards only the subject, recipients, body and Message-ID of an appended draft. It drops `In-Reply-To` and
`References` and sets no Proton reply parent. The Mail server still writes both headers, and it recognises a Reply
draft after a restart from the signed Message-ID alone, so the dropped headers do not affect it.

Where Proton Mail shows such a draft is **not yet observed**. To record it, run
`TestBridgeKeepsAReplyDraftRecognisableAfterRestart` (see `test/integration`) against a disposable mailbox with
`MAIL_MCP_IT_KEEP_REPLY_DRAFT=1`, open the draft it logs in the Proton Mail web app, note here whether it opens inside
the original conversation or on its own, then delete it. Until then, assume it opens on its own.
