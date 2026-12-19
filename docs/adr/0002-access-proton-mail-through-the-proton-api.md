---
status: accepted
---

# Access Proton Mail through the Proton API

The **Mail server** talks to Proton directly with `github.com/ProtonMail/go-proton-api`, the library Proton Mail Bridge
uses, and replaces Bridge. It holds the **Mailbox credential** itself: a session restored from encrypted state on disk,
refreshed on its own, and created once by an interactive sign-in that the operator runs (password, TOTP, and Proton's
human verification completed in a browser). It keeps an index of message metadata, kept current by Proton's event
stream, and fetches and decrypts bodies only when a **Thread** is read. A **Thread** is Proton's own conversation.

We chose this for three reasons:
- **Reply drafts in the right conversation.** Bridge's IMAP draft creation drops `ParentID` and `Action`, so a
  **Reply draft** can open as a separate conversation in Proton Mail.
- **Owning the path for sending later.** Future **Send requests** need the Proton side under our control.
- **Speed.** Bridge answers every header search by decrypting and parsing each stored message. On a 12,655-message
  mailbox that took 10–25 s per folder, which broke `list_threads` and `read_thread`.

## Considered Options

- **Bridge IMAP (the previous decision, now dropped).** Bridge signed in, synced and decrypted; the **Mail server**
  rebuilt **Threads** from `Message-ID`/`References` with IMAP SEARCH.
  - We adopted it after a 2026-12-17 probe of the direct API stopped at human verification (code `9001`). That probe
    never retried with a verification token. Bridge's own CLI does retry, so the challenge can be solved.
  - We dropped it for the reply placement and SEARCH cost above.
- **Bridge IMAP with a local header index.** Fetching every envelope costs 3.5 s for the whole mailbox, so this would
  fix the speed. It would not fix reply placement and would keep Bridge in the path to sending.
- **Run both Bridge and a direct sync.** Rejected: two sync engines and two writers on one mailbox.

## Consequences

- The agent-facing process holds the decrypted keys and the refresh token. The pod remains the unit of trust.
- `go-proton-api` does not expose `ConversationID`, though the Proton API returns it. We read it ourselves.
- Thread IDs change shape. IDs issued from the header-based design stop resolving.
- Verified on 2026-12-19 against the live account (#15): login after human verification, session restore in a new
  process, a **Reply draft** created with `ParentID` opening inside its conversation, matching `ConversationID`s, and
  the **Server draft** marker surviving as `ExternalID`. Proton refuses an `ExternalID` in angle brackets, so the
  marker is stored bare.
