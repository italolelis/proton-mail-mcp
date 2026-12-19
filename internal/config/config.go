// Package config holds the Mail server's operator configuration.
//
// Later tickets add fields in their own lines at the end of Config and their own parsing in
// Load, so concurrent changes stay append-only.
package config

import "time"

// Config is everything the operator supplies.
type Config struct {
	// Token is the bearer token MCP clients must present.
	Token string
	// Listen is the HTTP listen address for /mcp and /healthz.
	Listen string
	// Bridge is how to reach Bridge's IMAP service.
	Bridge Bridge
	// PrimaryAddress is the mailbox owner's default sender address. Bridge IMAP cannot list
	// the account's addresses, so the operator states them.
	PrimaryAddress string
	// AllowedAddresses are the owner's addresses an agent may send from, primary included.
	AllowedAddresses []string
	// Limits are the per-mailbox hourly write budgets.
	Limits Limits
	// DraftSecret keys the HMAC in Server draft markers. It must stay the same across
	// restarts, or the server stops recognising the drafts it made.
	DraftSecret string
	// DraftReplacement enables update_draft on the Bridge backend. It stays off until the
	// operator has verified, with the integration suite, that Server drafts survive Bridge's
	// round trip. The Proton backend updates drafts in place and ignores it.
	DraftReplacement bool
	// Backend is how the Mail server reaches the mailbox. The zero value is BackendBridge.
	Backend Backend
	// SessionKeyFile names the file holding the key that seals the stored Proton session.
	// It must not be on the data volume. Proton backend only.
	SessionKeyFile string
	// DataDir is the data volume's directory, where the sealed Proton session is stored.
	// Proton backend only.
	DataDir string
}

// Backend names a way to reach the mailbox.
type Backend string

// Backends.
const (
	// BackendBridge reaches the mailbox through Bridge's IMAP service. It is the default.
	BackendBridge Backend = "bridge"
	// BackendProton reaches the mailbox through the Proton API. The Bridge settings do not
	// apply to it.
	BackendProton Backend = "proton"
)

// Proton reports whether the Mail server uses the Proton backend.
func (c Config) Proton() bool { return c.Backend == BackendProton }

// Bridge is the IMAP connection to Proton Mail Bridge.
type Bridge struct {
	// Addr is Bridge's IMAP host:port; it must be a loopback address.
	Addr string
	// Username and Password are the IMAP credentials Bridge generated.
	Username string
	Password string
	// CAFile pins Bridge's self-signed certificate. Without it, and with InsecureSkipVerify,
	// the server accepts any certificate on the loopback connection.
	CAFile string
	// InsecureSkipVerify skips certificate verification of the loopback STARTTLS connection.
	InsecureSkipVerify bool
	// Timeout bounds dialing and each IMAP exchange.
	Timeout time.Duration
}

// Limits are hourly budgets per mailbox.
type Limits struct {
	DraftWritesPerHour       int
	LabelApplicationsPerHour int
}

// DefaultLimits are the budgets used when the operator sets none.
func DefaultLimits() Limits {
	return Limits{DraftWritesPerHour: 10, LabelApplicationsPerHour: 100}
}
