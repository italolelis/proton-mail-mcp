---
status: superseded by 0002 (delete this file when the Bridge path is removed)
---

# Access Proton Mail through Bridge IMAP

The **Mail server** will use Go and `github.com/emersion/go-imap/v2` to connect to Proton Mail Bridge over loopback.
Bridge handles Proton account sign-in, session state, and decryption. The **Mail server** authenticates to IMAP with
the credentials Bridge generates. [Go IMAP library](https://pkg.go.dev/github.com/emersion/go-imap/v2) ·
[Proton Mail Bridge](https://proton.me/mail/bridge)

## Direct API prototype

On 2026-12-17, Proton rejected the `go-proton-api` default app version with code `2064`. With
`linux-mail-mcp@0.0.1` and a guest session, Proton returned SRP parameters. The live account login then stopped at
human verification (`9001`), before TOTP or key unlock. The challenge triggered the Bridge fallback. Session
restore, the direct API’s reply placement, `ConversationID`, and draft `ExternalID` retention remain unverified.
[Probe and live results](../../cmd/proton-api-prototype/README.md)

## Reply drafts

Bridge v3.27.2’s IMAP draft creation forwards the parsed `ExternalID` but omits `ParentID` and `Action` in its Proton
API call. A reply saved through IMAP can open as a separate conversation in Proton Mail. The Bridge design needs to
account for that limitation and verify the **Server draft** marker through an IMAP round trip. Carrying a patched
Bridge to restore web threading would add a maintained fork. [Bridge draft creation](https://github.com/ProtonMail/proton-bridge/blob/v3.27.2/internal/services/imapservice/connector.go)

## Consequences

- Deployment needs to keep Bridge’s vault, keychain, and cache across restarts. The homelab deployment plan needs to
  account for Bridge and keep IMAP on loopback.
- Search remains metadata-only. The **Mail server** can use mail headers such as `Message-ID` and `References`
  to reconstruct **Threads** from IMAP messages.
- The **Mail server** enforces the agent-facing rules. Its IMAP credentials and Bridge state stay inaccessible to agents.
