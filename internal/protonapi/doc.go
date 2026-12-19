// Package protonapi is the real Proton account adapter: proton.Account on go-proton-api, the
// library Proton Mail Bridge uses, pinned to the revision Bridge pins (ADR-0002).
//
// # Session
//
// The adapter never logs in. It restores a session someone else stored: the owner's sign-in
// command, run interactively, writes it once. The stored session is a Session — the Proton
// session UID, the refresh token, and the key passphrase (the mailbox password salted for the
// account's primary user key, as go-proton-api's Salts.SaltForKey derives it).
//
// It lives in the file SessionFile ("proton-session") in the data directory, written with
// SessionStore.Save:
//
//   - the content is the Session as JSON: {"UID": "...", "RefreshToken": "...",
//     "KeyPassphrase": "<base64>"};
//   - sealed with AES-256-GCM under the session key, with a random 12-byte nonce in front of
//     the ciphertext and no additional data;
//   - written atomically (temporary file, then rename), readable by its owner only.
//
// The session key is KeySize (32) random bytes, raw or base64-encoded, read from a file that
// must not be on the data volume (ReadKey): the volume alone does not grant the mailbox.
//
// On first use the adapter refreshes the stored session, saves the rotated refresh token and
// unlocks the account's keys. Every later refresh, which go-proton-api performs when an
// access token expires, rewrites the stored session; a failed write is retried on the next
// call. If there is no stored session, it cannot be opened, Proton refuses its refresh token
// or revokes it, or its passphrase does not unlock the keys, every method fails with
// proton.ErrSignInNeeded. The adapter then does not ask Proton again until the stored
// session changes, which a new sign-in does; it picks that up without a restart.
//
// # Requests
//
// Each request carries the Mail server's own app version (AppVersion), never Bridge's. A
// call runs under its context's deadline as a whole; each request also fails when it makes
// no progress for the stall timeout. Proton's rate-limit answers (429, 503) are waited out
// as Proton asks (Retry-After) when the deadline leaves room, and fail at once with
// proton.ErrUnavailable when it does not.
//
// # Conversations
//
// go-proton-api drops the ConversationID the Proton API returns with every message; the
// adapter reads it from the raw responses (conversation.go). A message without one is a
// conversation of its own.
package protonapi
