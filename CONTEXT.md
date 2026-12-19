# Proton Mail MCP

An MCP server that gives AI agents a narrow, rule-bound way into one Proton mailbox: read **Threads**, add
**Triage labels**, write drafts, and (later) ask to send. The rules live in the server, because it alone holds the
**Mailbox credential**.

## Language

### The server and its authority

**Mail server**:
This project: the only path from an agent to the mailbox. It holds the **Mailbox credential** and enforces the mail
security rules itself.
_Avoid_: proton MCP, mail MCP, proton-safe-mcp (a separate Python project)

**Mailbox credential**:
Whatever grants access to the Proton mailbox: an account session and the keys that decrypt it. Whoever holds it has
full control of the mailbox, sending and deleting included.
_Avoid_: bridge password, mail token, proton login

**Bridge**:
Proton Mail Bridge, the program that exposes a Proton mailbox over IMAP and SMTP on loopback. The **Mail server**
connects to its IMAP service.
_Avoid_: proton bridge daemon, mail proxy

**Bridge IMAP credentials**:
The IMAP username and password **Bridge** generates for one signed-in account, which the **Mail server** uses to log
in to Bridge's IMAP service. They are not the Proton password, and Bridge may regenerate them.
_Avoid_: bridge password, IMAP password, app password

### Mail

**Thread**:
An original message and every reply to it, in the inbox and in Sent, exactly as Proton Mail groups them into one
conversation. The unit an agent reads, labels and replies to.
_Avoid_: conversation, message chain, email (when the whole exchange is meant)

**Triage label**:
One of a fixed set of labels the **Mail server** may add to a **Thread**. It can only add one; only the user removes
it.
_Avoid_: tag, category, folder

### Drafts and sending

**Reply draft**:
A draft answering a **Thread**. Its recipients, subject and sender address come from the **Thread**, never from the
agent.
_Avoid_: response, answer draft

**New draft**:
A draft that starts a new **Thread**. The agent chooses its recipients; its sender must be one of the user's own
addresses.
_Avoid_: compose, fresh email

**Server draft**:
A draft the **Mail server** created, either a **Reply draft** or a **New draft**. It is the only kind of draft the
**Mail server** may change or discard; the user's own drafts are never touched.
_Avoid_: agent draft, bot draft

**Send request**:
An email an agent asked to send. The **Mail server** holds it until the user gives **Approval**; until then nothing
leaves the mailbox.
_Avoid_: outbox, queued email, pending send

**Approval**:
The user's confirmation that one **Send request** may go out, given somewhere no agent can reach.
_Avoid_: confirmation (too loose: an agent "confirming" in chat is not an Approval)
