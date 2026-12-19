# proton-mail-mcp

A hardened MCP server for Proton Mail, built for privacy and security. It gives AI agents a narrow way into one
mailbox (read threads, add triage labels, write drafts) and enforces its rules on the server, because the server
alone holds the mailbox credential.

It talks to the Proton API directly ([ADR 0002](docs/adr/0002-access-proton-mail-through-the-proton-api.md)). The
mailbox owner signs in once with `mail-mcp sign-in` (password, TOTP and, if Proton asks, human verification in a
browser); the server restores that session, keeps it sealed on a data volume under a separate session key, and
reports `sign_in_needed` when the owner must sign in again. It indexes message metadata in memory, kept current
from Proton's event stream, and decrypts bodies only when a thread is read.

**Status:** Release 1. `mail-mcp` serves seven bearer-authenticated MCP tools (`mailbox_status`, `list_threads`,
`read_thread`, `label_thread`, `create_draft`, `save_reply_draft`, `update_draft`) and a `/healthz` endpoint. It
never sends mail. Prerequisites, sign-in, the session key and data volume, configuration, packaging and the
deployment contract: [docs/setup.md](docs/setup.md).

```sh
mise install
mise run test     # vet, vet -tags live, go test -race ./...
mise run build    # dist/mail-mcp-linux-{amd64,arm64}, static (CGO_ENABLED=0)
```

- Vocabulary: [CONTEXT.md](CONTEXT.md)
- Decisions: [docs/adr/](docs/adr/)
- Running it: [docs/setup.md](docs/setup.md)
- Live suite against a real Proton account (opt-in, never in CI): [docs/setup.md](docs/setup.md#live-suite-against-proton)
