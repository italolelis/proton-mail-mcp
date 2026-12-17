# proton-mail-mcp

A hardened MCP server for Proton Mail, built for privacy and security. It gives AI agents a narrow way into one
mailbox (read threads, add triage labels, write drafts) and enforces its rules on the server, because the server
alone holds the mailbox credential. It talks to Proton's API directly, without Proton Mail Bridge.

**Status:** design. Nothing to install yet.

- Vocabulary: [CONTEXT.md](CONTEXT.md)
- Decisions: [docs/adr/](docs/adr/)
