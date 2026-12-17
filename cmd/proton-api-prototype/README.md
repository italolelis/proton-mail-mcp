# Throwaway Proton API probe

Can a headless client identify itself as Mail MCP, log in with SRP and TOTP, resume from encrypted session state after restart, and save a reply draft that Proton Mail opens in the original conversation?

The probe uses the `go-proton-api` revision pinned by Proton Mail Bridge v3.27.2 and that revision’s required Resty fork. It runs with Go 1.26.1 or later. [Bridge dependency pins](https://github.com/ProtonMail/proton-bridge/blob/v3.27.2/go.mod)

## Run

From this directory, the credential-free check is `go run . preflight`. Run `go run . -app-version go-proton-api preflight` to reproduce Proton’s rejection of the library default.

For the full run, use a test mailbox with TOTP enabled and one incoming message with a unique subject. The commands run in separate processes and stop at the first error. Login prompts for the mailbox password when the account uses two-password mode.

```bash
probe_state=$(mktemp -d "${TMPDIR:-/tmp}/proton-prototype-state.XXXXXX") &&
  probe_key=$(mktemp "${TMPDIR:-/tmp}/proton-prototype-key.XXXXXX") &&
  openssl rand -out "$probe_key" 32 &&
  go run . -state "$probe_state/session.enc" -key "$probe_key" login &&
  go run . -state "$probe_state/session.enc" -key "$probe_key" resume &&
  go run . -state "$probe_state/session.enc" -key "$probe_key" reply
```

The encrypted file holds Proton’s session UID, refresh token, and derived key passphrase. The refresh API requires the UID alongside the token. Each successful refresh replaces the token in the file. [Library refresh API](https://github.com/ProtonMail/go-proton-api/blob/8a62023d3e38/manager_auth.go#L20)

`reply` prompts for the test message’s exact subject. It creates one unsent reply using `ParentID` and `ReplyAction`, re-fetches it by ID, and reports whether the original message and draft share a `ConversationID` and whether the `ExternalID` marker survived. Open the original conversation in Proton Mail and verify that the draft composer opens there with the body `Mail MCP prototype reply. Please leave this draft unsent.`

## Observed against Proton on 2026-12-17

| Check | Result |
| --- | --- |
| Library default `x-pm-appversion: go-proton-api` | Proton rejected the SRP info request with HTTP 400, code 2064 (`Platform go is not valid`). |
| `x-pm-appversion: linux-mail-mcp@0.0.1` without guest session | The SRP info endpoint returned HTTP 401. |
| Mail MCP app version with a guest session | `POST /auth/v4/sessions` returned HTTP 200, code 1000. With the guest UID and access token, the library’s SRP info call returned SRP parameters. |
| Account login | Proton challenged the live SRP attempt with human-verification code `9001`, before TOTP or mailbox key unlock. |
| Restart, conversation ID, draft marker, and web placement | Unverified. The login challenge blocked the authenticated checks. |

The live challenge triggered the handoff’s fallback to Bridge IMAP. [ADR 0001](../../docs/adr/0001-access-proton-mail-through-bridge-imap.md)
