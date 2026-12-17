# proton-mail-mcp

A hardened MCP server for Proton Mail, built for privacy and security. It gives AI agents a narrow way into one
mailbox (read threads, add triage labels, write drafts) and enforces its rules on the server, because the server
alone holds the mailbox credential.

It connects to Proton Mail Bridge over loopback IMAP: Bridge handles Proton sign-in, session state and decryption,
and the server holds only Bridge's IMAP credentials. A direct Proton API client stopped at Proton's human
verification, so Bridge is the access path ([ADR 0001](docs/adr/0001-access-proton-mail-through-bridge-imap.md)).

**Status:** Release 1. `mail-mcp` serves seven bearer-authenticated MCP tools (`mailbox_status`, `list_threads`,
`read_thread`, `label_thread`, `create_draft`, `save_reply_draft`, `update_draft`) and a `/healthz` endpoint. It
never sends mail. Prerequisites, configuration, packaging and the deployment contract: [docs/setup.md](docs/setup.md).

```sh
mise install
mise run test     # vet, vet -tags integration, go test -race ./...
mise run build    # dist/mail-mcp-linux-{amd64,arm64}, static (CGO_ENABLED=0)
```

- Vocabulary: [CONTEXT.md](CONTEXT.md)
- Decisions: [docs/adr/](docs/adr/)
- Running it: [docs/setup.md](docs/setup.md)
