---
status: accepted
---

# Talk to Proton's API directly, not through Bridge

The **Mail server** reaches the mailbox through Proton's own Go client library, go-proton-api (MIT, maintained by
Proton AG), not through Proton Mail Bridge's IMAP. Bridge drops `In-Reply-To`/`References` when a draft is saved over
IMAP and never sets a parent message, so every **Reply draft** opened as a new conversation (v3.27.2,
`internal/services/imapservice/connector.go`, `createDraftWithParser`; community fixes #526/#538/#541 sit unmerged).
The API's `CreateDraft` takes `ParentID` and `Action: ReplyAction`, so replies thread; labels are native; and there is
no Bridge to run, no 1.7 GB cache, no `pass`/GPG keychain, and no decrypted copy of the mailbox at rest.

## Considered Options

**Go or Rust in front of Bridge's IMAP.** Keeps the threading bug and all of Bridge's operational weight (a stateful
vault and keychain, a sidecar bound to loopback, an image built from the `.deb`). It is the fallback if the API path
fails its prototype.

**Build Bridge from source with #526 applied.** Fixes threading, but means maintaining a patched mail client and
drifting from upstream.

**Rust.** Proton maintains no Rust client library, so Rust would in practice mean the Bridge path.

## Consequences

- We own login: SRP, 2FA and mailbox-password key unlock, done once interactively. We store only the refresh token and
  the derived key passphrase, encrypted at rest. Proton rotates refresh tokens, so exactly one instance may run.
- Proton's API is undocumented for third parties, and Proton may challenge or refuse a login from an app it does not
  recognise. This is the deciding unknown, and the first prototype exists to answer it.
- No body search: Proton cannot search encrypted bodies on its servers, and the only workaround (a local decrypted
  index, which is what Bridge keeps) is what this decision removes. Search covers metadata only.
- The **Mail server**'s rules bind only agents whose sole path to the mailbox is the server. Anyone who can read the
  host or volume holding the **Mailbox credential** can bypass them, so deployments must keep agents off that host.
