# proton-mail-mcp

A hardened MCP server for Proton Mail, built for privacy and security. It gives AI agents a narrow way into one
mailbox (read threads, add triage labels, write drafts) and enforces its rules on the server, because the server
alone holds the mailbox credential.

It connects to Proton Mail Bridge over loopback IMAP: Bridge handles Proton sign-in, session state and decryption,
and the server holds only Bridge's IMAP credentials. A direct Proton API client stopped at Proton's human
verification, so Bridge is the access path ([ADR 0001](docs/adr/0001-proton-api-not-bridge.md)).

**Status:** first slice. `mail-mcp` serves bearer-authenticated MCP with `mailbox_status` and a `/healthz`
endpoint. Prerequisites and configuration: [docs/setup.md](docs/setup.md).

```sh
mise install
go test ./...
go build -o mail-mcp ./cmd/mail-mcp
```

- Vocabulary: [CONTEXT.md](CONTEXT.md)
- Decisions: [docs/adr/](docs/adr/)
- Running it: [docs/setup.md](docs/setup.md)
