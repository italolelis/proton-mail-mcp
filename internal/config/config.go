// Package config holds the Mail server's operator configuration.
//
// Later tickets add fields in their own lines at the end of Config and their own parsing in
// Load, so concurrent changes stay append-only.
package config

// Config is everything the operator supplies.
type Config struct {
	// Token is the bearer token MCP clients must present.
	Token string
	// Listen is the HTTP listen address for /mcp and /healthz.
	Listen string
	// PrimaryAddress is the mailbox owner's default sender address. It and AllowedAddresses
	// must be addresses of the Proton account; startup checks them.
	PrimaryAddress string
	// AllowedAddresses are the owner's addresses an agent may send from, primary included.
	AllowedAddresses []string
	// Limits are the per-mailbox hourly write budgets.
	Limits Limits
	// DraftSecret keys the HMAC in Server draft markers. It must stay the same across
	// restarts, or the server stops recognising the drafts it made.
	DraftSecret string
	// SessionKeyFile names the file holding the key that seals the stored Proton session.
	// It must not be on the data volume.
	SessionKeyFile string
	// DataDir is the data volume's directory, where the sealed Proton session is stored.
	DataDir string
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
