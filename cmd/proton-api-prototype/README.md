# Throwaway Proton API probe

Can a headless client identify itself as Mail MCP, log in with SRP and TOTP, resume from encrypted session state after restart, and save a reply draft that Proton Mail opens in the original conversation?

The probe uses the `go-proton-api` revision pinned by Proton Mail Bridge v3.27.2 and that revision’s required Resty fork. It runs with Go 1.26.1 or later. [Bridge dependency pins](https://github.com/ProtonMail/proton-bridge/blob/v3.27.2/go.mod)

## Run

From this directory, the credential-free check is `go run . preflight`. Run `go run . -app-version go-proton-api preflight` to reproduce Proton’s rejection of the library default.

For the full run, use a test mailbox with TOTP enabled and one incoming message with a unique subject. Keep a browser at hand for Proton’s human-verification challenge.

1. Make a fresh state directory and a 32-byte session key, then log in:

   ```bash
   probe_state=$(mktemp -d "${TMPDIR:-/tmp}/proton-prototype-state.XXXXXX") &&
     probe_key=$(mktemp "${TMPDIR:-/tmp}/proton-prototype-key.XXXXXX") &&
     openssl rand -out "$probe_key" 32 &&
     go run . -state "$probe_state/session.enc" -key "$probe_key" login
   ```

   `login` prompts for the login name, the account password, the TOTP code and, for two-password accounts, the mailbox password. If Proton answers with human verification (code 9001), the probe prints a `https://verify.proton.me/?methods=…&token=…` URL, the same format Bridge’s CLI prints. Open it in a browser, complete the challenge, then press ENTER; the probe repeats the login with the challenge token and reports `human verification token sent=true`. A challenge raised by the first user request after TOTP restarts the login the same way, so expect to enter a fresh TOTP code. The probe gives up after three challenges.

2. In the same shell, resume in a new process without logging in:

   ```bash
   go run . -state "$probe_state/session.enc" -key "$probe_key" resume
   ```

3. Create the reply draft:

   ```bash
   go run . -state "$probe_state/session.enc" -key "$probe_key" reply
   ```

4. After recording the results, delete the reply draft in Proton Mail and remove the local state: `rm -r "$probe_state" "$probe_key"`.

The encrypted file holds Proton’s session UID, refresh token, and derived key passphrase. The refresh API requires the UID alongside the token. Each successful refresh replaces the token in the file. [Library refresh API](https://github.com/ProtonMail/go-proton-api/blob/8a62023d3e38/manager_auth.go#L20)

`reply` prompts for the test message’s exact subject. It creates one unsent reply using `ParentID` and `ReplyAction`, re-fetches it by ID, and reports whether the `ExternalID` marker survived and whether the original message and draft share a `ConversationID`. go-proton-api drops `ConversationID` from its structs, so the probe reads it from the raw `/mail/v4/messages` responses. Open the original conversation in Proton Mail and verify that the draft composer opens there with the body `Mail MCP prototype reply. Please leave this draft unsent.`

## Observed against Proton on 2026-12-19

| Check | Probe output or manual step | Result |
| --- | --- | --- |
| Human-verification retry | `login`: URL printed, then `SRP login accepted; human verification token sent=true` | Passed: code 9001 on the first attempt, accepted after the browser captcha |
| Login with TOTP (and mailbox password) | `login`: `TOTP accepted`, `Mailbox keys unlocked` | Passed (single-password account; the mailbox-password path was not exercised) |
| Session restore in a new process | `resume`: `Session resumed without login`, `Mailbox keys unlocked after restart` | Passed; the refresh token rotated and was saved on every resume |
| Reply placement in Proton Mail | Manual: the draft opens inside the original conversation | Passed: the draft opened inside the original conversation |
| Server draft marker (`ExternalID`) survival | `reply`: `ExternalID exact on read`, `marker preserved ignoring angle brackets` | Passed, sent bare: an ExternalID in angle brackets is refused (HTTP 422, code 2001); without them it is preserved exactly |
| ConversationID match | `reply`: `Parent ConversationID present=…, draft ConversationID present=…, match=…` | Passed: present on both, and equal |

## Observed against Proton on 2026-12-17

| Check | Result |
| --- | --- |
| Library default `x-pm-appversion: go-proton-api` | Proton rejected the SRP info request with HTTP 400, code 2064 (`Platform go is not valid`). |
| `x-pm-appversion: linux-mail-mcp@0.0.1` without guest session | The SRP info endpoint returned HTTP 401. |
| Mail MCP app version with a guest session | `POST /auth/v4/sessions` returned HTTP 200, code 1000. With the guest UID and access token, the library’s SRP info call returned SRP parameters. |
| Account login | Proton challenged the live SRP attempt with human-verification code `9001`, before TOTP or mailbox key unlock. |
| Restart, conversation ID, draft marker, and web placement | Unverified. The login challenge blocked the authenticated checks. |

The live challenge triggered a temporary fallback to Bridge IMAP, since replaced by the Proton API. [ADR 0002](../../docs/adr/0002-access-proton-mail-through-the-proton-api.md)
