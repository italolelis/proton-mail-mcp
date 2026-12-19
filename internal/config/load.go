package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
)

// MinTokenLength is the shortest bearer token Load accepts.
const MinTokenLength = 32

// Load reads the configuration from environment variables through getenv (os.Getenv in
// production). Secrets may come from a file named by the variable with a _FILE suffix.
// Errors name the variable at fault and never include its value.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	cfg := Config{
		Listen: or(getenv("MAIL_MCP_LISTEN"), "127.0.0.1:8080"),
		Limits: DefaultLimits(),
	}

	var err error
	if cfg.Token, err = secret(getenv, "MAIL_MCP_TOKEN"); err != nil {
		errs = append(errs, err)
	} else if len(cfg.Token) < MinTokenLength {
		fail("MAIL_MCP_TOKEN must be at least %d characters", MinTokenLength)
	}

	switch v := getenv("MAIL_MCP_BACKEND"); v {
	case "", string(BackendBridge):
		cfg.Backend = BackendBridge
		errs = append(errs, loadBridge(getenv, &cfg.Bridge)...)
	case string(BackendProton):
		cfg.Backend = BackendProton
		errs = append(errs, loadProton(getenv, &cfg)...)
	default:
		fail("MAIL_MCP_BACKEND must be bridge or proton")
	}

	primary, err := address(getenv("MAIL_MCP_PRIMARY_ADDRESS"))
	if err != nil {
		fail("MAIL_MCP_PRIMARY_ADDRESS: %w", err)
	}
	cfg.PrimaryAddress = primary
	cfg.AllowedAddresses = []string{primary}
	for i, raw := range strings.Split(getenv("MAIL_MCP_ALLOWED_ADDRESSES"), ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		a, err := address(raw)
		if err != nil {
			fail("MAIL_MCP_ALLOWED_ADDRESSES entry %d: %w", i+1, err)
			continue
		}
		if !contains(cfg.AllowedAddresses, a) {
			cfg.AllowedAddresses = append(cfg.AllowedAddresses, a)
		}
	}

	if cfg.Limits.DraftWritesPerHour, err = positive(getenv, "MAIL_MCP_DRAFT_WRITES_PER_HOUR", cfg.Limits.DraftWritesPerHour); err != nil {
		errs = append(errs, err)
	}
	if cfg.Limits.LabelApplicationsPerHour, err = positive(getenv, "MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR", cfg.Limits.LabelApplicationsPerHour); err != nil {
		errs = append(errs, err)
	}

	if cfg.DraftSecret, err = secret(getenv, "MAIL_MCP_DRAFT_SECRET"); err != nil {
		errs = append(errs, err)
	} else if len(cfg.DraftSecret) < MinTokenLength {
		fail("MAIL_MCP_DRAFT_SECRET must be at least %d characters", MinTokenLength)
	}

	switch getenv("MAIL_MCP_DRAFT_REPLACEMENT") {
	case "enabled":
		cfg.DraftReplacement = true
	case "", "disabled":
	default:
		fail("MAIL_MCP_DRAFT_REPLACEMENT must be enabled or disabled")
	}

	return cfg, errors.Join(errs...)
}

// loadBridge reads the Bridge settings, which only the Bridge backend uses.
func loadBridge(getenv func(string) string, b *Bridge) []error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	var err error
	b.Addr = or(getenv("MAIL_MCP_BRIDGE_ADDR"), "127.0.0.1:1143")
	if err := loopback(b.Addr); err != nil {
		fail("MAIL_MCP_BRIDGE_ADDR: %w", err)
	}
	if b.Username = strings.TrimSpace(getenv("MAIL_MCP_BRIDGE_USERNAME")); b.Username == "" {
		fail("MAIL_MCP_BRIDGE_USERNAME is required")
	}
	if b.Password, err = secret(getenv, "MAIL_MCP_BRIDGE_PASSWORD"); err != nil {
		errs = append(errs, err)
	}
	b.CAFile = getenv("MAIL_MCP_BRIDGE_CA_FILE")
	b.InsecureSkipVerify = b.CAFile == ""
	b.Timeout = 10 * time.Second
	if v := getenv("MAIL_MCP_BRIDGE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err != nil || d <= 0 {
			fail("MAIL_MCP_BRIDGE_TIMEOUT must be a positive duration such as 10s")
		} else {
			b.Timeout = d
		}
	}
	return errs
}

// SignIn is what the sign-in command needs: where the Proton session is stored and the key
// that seals it.
type SignIn struct {
	DataDir        string
	SessionKeyFile string
}

// LoadSignIn reads the sign-in command's settings, MAIL_MCP_DATA_DIR and
// MAIL_MCP_SESSION_KEY_FILE, under the same rules as the Proton backend's. It needs none of
// the server's other settings.
func LoadSignIn(getenv func(string) string) (SignIn, error) {
	var cfg Config
	if err := errors.Join(loadProton(getenv, &cfg)...); err != nil {
		return SignIn{}, err
	}
	return SignIn{DataDir: cfg.DataDir, SessionKeyFile: cfg.SessionKeyFile}, nil
}

// loadProton reads the Proton session settings, which only the Proton backend uses.
func loadProton(getenv func(string) string, cfg *Config) []error {
	var errs []error
	cfg.DataDir = getenv("MAIL_MCP_DATA_DIR")
	if cfg.DataDir == "" {
		errs = append(errs, errors.New("MAIL_MCP_DATA_DIR is required"))
	} else if fi, err := os.Stat(cfg.DataDir); err != nil || !fi.IsDir() {
		errs = append(errs, errors.New("MAIL_MCP_DATA_DIR must be an existing directory"))
	}
	cfg.SessionKeyFile = getenv("MAIL_MCP_SESSION_KEY_FILE")
	if cfg.SessionKeyFile == "" {
		return append(errs, errors.New("MAIL_MCP_SESSION_KEY_FILE is required"))
	}
	if _, err := protonapi.ReadKey(cfg.SessionKeyFile); err != nil {
		errs = append(errs, errors.New("MAIL_MCP_SESSION_KEY_FILE must name a readable file of 32 random bytes, raw or base64-encoded"))
	}
	if cfg.DataDir != "" && within(cfg.SessionKeyFile, cfg.DataDir) {
		errs = append(errs, errors.New("MAIL_MCP_SESSION_KEY_FILE must not be inside MAIL_MCP_DATA_DIR: the data volume alone must not open the session"))
	}
	return errs
}

// within reports whether path is inside dir, following symbolic links where they resolve.
func within(path, dir string) bool {
	resolve := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return p
	}
	rel, err := filepath.Rel(resolve(dir), resolve(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// secret reads NAME, or the file named by NAME_FILE, trimming surrounding whitespace.
func secret(getenv func(string) string, name string) (string, error) {
	if v := getenv(name); v != "" {
		return strings.TrimSpace(v), nil
	}
	path := getenv(name + "_FILE")
	if path == "" {
		return "", fmt.Errorf("%s or %s_FILE is required", name, name)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s_FILE cannot be read", name)
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("%s_FILE is empty", name)
	}
	return v, nil
}

// loopback accepts only a literal loopback IP with a port: Bridge must not be reached over a
// network, and a hostname could resolve elsewhere.
func loopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return errors.New("must be a loopback host:port such as 127.0.0.1:1143")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errors.New("must be a loopback IP address such as 127.0.0.1")
	}
	return nil
}

// address accepts a bare email address and lower-cases it.
func address(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("is required")
	}
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Name != "" || a.Address != raw {
		return "", errors.New("must be a bare email address such as me@example.com")
	}
	return strings.ToLower(a.Address), nil
}

func positive(getenv func(string) string, name string, def int) (int, error) {
	v := getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def, fmt.Errorf("%s must be a positive integer", name)
	}
	return n, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
