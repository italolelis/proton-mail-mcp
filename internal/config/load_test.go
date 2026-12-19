package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/config"
)

const (
	token    = "0123456789abcdef0123456789abcdef"
	password = "bridge-secret-canary"
	// draftSecret keys Server draft markers.
	draftSecret = "draft-secret-canary-0123456789abcdef"
)

func env(overrides map[string]string) func(string) string {
	base := map[string]string{
		"MAIL_MCP_TOKEN":             token,
		"MAIL_MCP_BRIDGE_USERNAME":   "owner@example.test",
		"MAIL_MCP_BRIDGE_PASSWORD":   password,
		"MAIL_MCP_PRIMARY_ADDRESS":   "Owner@Example.test",
		"MAIL_MCP_ALLOWED_ADDRESSES": "alias@example.test, owner@example.test",
		"MAIL_MCP_DRAFT_SECRET":      draftSecret,
	}
	for k, v := range overrides {
		base[k] = v
	}
	return func(k string) string { return base[k] }
}

func TestLoadAppliesDefaults(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.Bridge.Addr != "127.0.0.1:1143" {
		t.Errorf("Bridge.Addr = %q", cfg.Bridge.Addr)
	}
	if !cfg.Bridge.InsecureSkipVerify {
		t.Error("without a pinned certificate the loopback connection must skip verification")
	}
	if cfg.Bridge.Timeout != 10*time.Second {
		t.Errorf("Bridge.Timeout = %v", cfg.Bridge.Timeout)
	}
	if cfg.Limits != config.DefaultLimits() || cfg.Limits.DraftWritesPerHour != 10 || cfg.Limits.LabelApplicationsPerHour != 100 {
		t.Errorf("Limits = %+v, want 10 drafts and 100 labels per hour", cfg.Limits)
	}
	if cfg.DraftReplacement {
		t.Error("draft replacement is on by default; it must wait for the operator to verify the Bridge round trip")
	}
}

func TestLoadReadsTheDraftReplacementSetting(t *testing.T) {
	for v, want := range map[string]bool{"enabled": true, "disabled": false, "": false} {
		cfg, err := config.Load(env(map[string]string{"MAIL_MCP_DRAFT_REPLACEMENT": v}))
		if err != nil || cfg.DraftReplacement != want {
			t.Errorf("MAIL_MCP_DRAFT_REPLACEMENT=%q: DraftReplacement = %v, %v; want %v", v, cfg.DraftReplacement, err, want)
		}
	}
}

func TestLoadDefaultsToTheBridgeBackend(t *testing.T) {
	for _, v := range []string{"", "bridge"} {
		cfg, err := config.Load(env(map[string]string{"MAIL_MCP_BACKEND": v}))
		if err != nil {
			t.Fatalf("MAIL_MCP_BACKEND=%q: %v", v, err)
		}
		if cfg.Proton() {
			t.Errorf("MAIL_MCP_BACKEND=%q selects the Proton backend, want Bridge", v)
		}
	}
}

// keyCanary is a session key; no error may reveal it.
const keyCanary = "c2Vzc2lvbi1rZXktY2FuYXJ5LTAxMjM0NTY3ODlhYmM="

// protonEnv is a valid Proton backend configuration: a session key file outside a data
// directory.
func protonEnv(t *testing.T, overrides map[string]string) func(string) string {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "session-key")
	if err := os.WriteFile(keyFile, []byte(keyCanary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := map[string]string{
		"MAIL_MCP_BACKEND":          "proton",
		"MAIL_MCP_SESSION_KEY_FILE": keyFile,
		"MAIL_MCP_DATA_DIR":         t.TempDir(),
	}
	for k, v := range overrides {
		all[k] = v
	}
	return env(all)
}

func TestLoadReadsTheProtonSessionSettings(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(keyCanary), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()

	cfg, err := config.Load(protonEnv(t, map[string]string{
		"MAIL_MCP_SESSION_KEY_FILE": keyFile,
		"MAIL_MCP_DATA_DIR":         dataDir,
	}))

	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionKeyFile != keyFile || cfg.DataDir != dataDir {
		t.Errorf("SessionKeyFile = %q, DataDir = %q; want %q, %q", cfg.SessionKeyFile, cfg.DataDir, keyFile, dataDir)
	}
}

func TestLoadRejectsAnUnsafeOrIncompleteProtonSession(t *testing.T) {
	dataDir := t.TempDir()
	keyOnVolume := filepath.Join(dataDir, "secrets", "session-key")
	if err := os.MkdirAll(filepath.Dir(keyOnVolume), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyOnVolume, []byte(keyCanary), 0o600); err != nil {
		t.Fatal(err)
	}
	shortKey := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(shortKey, []byte("session-key-canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]map[string]string{
		"missing session key file":           {"MAIL_MCP_SESSION_KEY_FILE": ""},
		"unreadable session key file":        {"MAIL_MCP_SESSION_KEY_FILE": "/nonexistent/key"},
		"session key of the wrong size":      {"MAIL_MCP_SESSION_KEY_FILE": shortKey},
		"session key on the data volume":     {"MAIL_MCP_SESSION_KEY_FILE": keyOnVolume, "MAIL_MCP_DATA_DIR": dataDir},
		"missing data directory":             {"MAIL_MCP_DATA_DIR": ""},
		"data directory that does not exist": {"MAIL_MCP_DATA_DIR": "/nonexistent/data"},
		"data directory that is a file":      {"MAIL_MCP_DATA_DIR": shortKey},
	}
	for name, overrides := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(protonEnv(t, overrides))
			if err == nil {
				t.Fatal("configuration accepted")
			}
			for _, secret := range []string{keyCanary, "session-key-canary"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q reveals the session key", err)
				}
			}
		})
	}
}

func TestLoadSelectsTheProtonBackendWithoutBridgeSettings(t *testing.T) {
	cfg, err := config.Load(protonEnv(t, map[string]string{
		"MAIL_MCP_BRIDGE_USERNAME": "",
		"MAIL_MCP_BRIDGE_PASSWORD": "",
		"MAIL_MCP_BRIDGE_ADDR":     "bridge.internal:1143",
		"MAIL_MCP_BRIDGE_TIMEOUT":  "soon",
	}))
	if err != nil {
		t.Fatalf("Proton backend without Bridge settings: %v", err)
	}
	if !cfg.Proton() {
		t.Error("MAIL_MCP_BACKEND=proton does not select the Proton backend")
	}
	if want := []string{"owner@example.test", "alias@example.test"}; !slices.Equal(cfg.AllowedAddresses, want) {
		t.Errorf("AllowedAddresses = %v, want %v", cfg.AllowedAddresses, want)
	}
}

func TestLoadNormalisesAddressesWithPrimaryFirst(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PrimaryAddress != "owner@example.test" {
		t.Errorf("PrimaryAddress = %q", cfg.PrimaryAddress)
	}
	if want := []string{"owner@example.test", "alias@example.test"}; !slices.Equal(cfg.AllowedAddresses, want) {
		t.Errorf("AllowedAddresses = %v, want %v", cfg.AllowedAddresses, want)
	}
}

func TestLoadReadsSecretsFromFiles(t *testing.T) {
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "token")
	passFile := filepath.Join(dir, "pass")
	os.WriteFile(tokFile, []byte(token+"\n"), 0o600)
	os.WriteFile(passFile, []byte("from-file\n"), 0o600)

	cfg, err := config.Load(env(map[string]string{
		"MAIL_MCP_TOKEN": "", "MAIL_MCP_TOKEN_FILE": tokFile,
		"MAIL_MCP_BRIDGE_PASSWORD": "", "MAIL_MCP_BRIDGE_PASSWORD_FILE": passFile,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token != token || cfg.Bridge.Password != "from-file" {
		t.Errorf("secrets from files not loaded (token ok=%v, password ok=%v)", cfg.Token == token, cfg.Bridge.Password == "from-file")
	}
}

func TestLoadAcceptsOverrides(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"MAIL_MCP_LISTEN":                      "0.0.0.0:9000",
		"MAIL_MCP_BRIDGE_ADDR":                 "[::1]:1144",
		"MAIL_MCP_BRIDGE_TIMEOUT":              "3s",
		"MAIL_MCP_DRAFT_WRITES_PER_HOUR":       "4",
		"MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR": "40",
		"MAIL_MCP_BRIDGE_CA_FILE":              "/etc/bridge/cert.pem",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "0.0.0.0:9000" || cfg.Bridge.Addr != "[::1]:1144" || cfg.Bridge.Timeout != 3*time.Second {
		t.Errorf("overrides not applied: %+v", cfg)
	}
	if cfg.Limits.DraftWritesPerHour != 4 || cfg.Limits.LabelApplicationsPerHour != 40 {
		t.Errorf("Limits = %+v", cfg.Limits)
	}
	if cfg.Bridge.CAFile != "/etc/bridge/cert.pem" || cfg.Bridge.InsecureSkipVerify {
		t.Errorf("pinned certificate not used: %+v", cfg.Bridge)
	}
}

func TestLoadRejectsUnsafeOrIncompleteConfiguration(t *testing.T) {
	cases := map[string]map[string]string{
		"missing token":           {"MAIL_MCP_TOKEN": ""},
		"short token":             {"MAIL_MCP_TOKEN": "short"},
		"missing bridge username": {"MAIL_MCP_BRIDGE_USERNAME": ""},
		"missing Bridge IMAP credentials password": {"MAIL_MCP_BRIDGE_PASSWORD": ""},
		"remote bridge host":                       {"MAIL_MCP_BRIDGE_ADDR": "10.0.0.5:1143"},
		"bridge by hostname":                       {"MAIL_MCP_BRIDGE_ADDR": "bridge.internal:1143"},
		"bridge without port":                      {"MAIL_MCP_BRIDGE_ADDR": "127.0.0.1"},
		"missing primary address":                  {"MAIL_MCP_PRIMARY_ADDRESS": ""},
		"malformed primary":                        {"MAIL_MCP_PRIMARY_ADDRESS": "not-an-address"},
		"malformed allowed":                        {"MAIL_MCP_ALLOWED_ADDRESSES": "owner@example.test, nope"},
		"display name in address":                  {"MAIL_MCP_PRIMARY_ADDRESS": "Owner <owner@example.test>"},
		"zero draft limit":                         {"MAIL_MCP_DRAFT_WRITES_PER_HOUR": "0"},
		"non-numeric label limit":                  {"MAIL_MCP_LABEL_APPLICATIONS_PER_HOUR": "lots"},
		"bad timeout":                              {"MAIL_MCP_BRIDGE_TIMEOUT": "soon"},
		"unreadable password file":                 {"MAIL_MCP_BRIDGE_PASSWORD": "", "MAIL_MCP_BRIDGE_PASSWORD_FILE": "/nonexistent/pass"},
		"missing draft secret":                     {"MAIL_MCP_DRAFT_SECRET": ""},
		"short draft secret":                       {"MAIL_MCP_DRAFT_SECRET": "draft-secret-canary"},
		"unknown draft replacement setting":        {"MAIL_MCP_DRAFT_REPLACEMENT": "yes"},
		"unknown backend":                          {"MAIL_MCP_BACKEND": "imap"},
	}
	for name, overrides := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(env(overrides))
			if err == nil {
				t.Fatal("configuration accepted")
			}
			for _, secret := range []string{token, password, draftSecret, "draft-secret-canary"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q reveals a secret", err)
				}
			}
		})
	}
}

func TestLoadReadsTheDraftSecretFromAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft")
	os.WriteFile(path, []byte(draftSecret+"\n"), 0o600)

	cfg, err := config.Load(env(map[string]string{"MAIL_MCP_DRAFT_SECRET": "", "MAIL_MCP_DRAFT_SECRET_FILE": path}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DraftSecret != draftSecret {
		t.Error("draft secret from file not loaded")
	}
}

func TestLoadSignInNeedsOnlyTheProtonSessionSettings(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(keyCanary), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	only := map[string]string{"MAIL_MCP_SESSION_KEY_FILE": keyFile, "MAIL_MCP_DATA_DIR": dataDir}

	cfg, err := config.LoadSignIn(func(k string) string { return only[k] })

	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionKeyFile != keyFile || cfg.DataDir != dataDir {
		t.Errorf("SessionKeyFile = %q, DataDir = %q; want %q, %q", cfg.SessionKeyFile, cfg.DataDir, keyFile, dataDir)
	}
}

func TestLoadSignInRejectsASessionKeyOnTheDataVolume(t *testing.T) {
	dataDir := t.TempDir()
	keyOnVolume := filepath.Join(dataDir, "session-key")
	if err := os.WriteFile(keyOnVolume, []byte(keyCanary), 0o600); err != nil {
		t.Fatal(err)
	}
	only := map[string]string{"MAIL_MCP_SESSION_KEY_FILE": keyOnVolume, "MAIL_MCP_DATA_DIR": dataDir}

	_, err := config.LoadSignIn(func(k string) string { return only[k] })

	if err == nil || !strings.Contains(err.Error(), "MAIL_MCP_SESSION_KEY_FILE") {
		t.Fatalf("LoadSignIn = %v, want an error naming MAIL_MCP_SESSION_KEY_FILE", err)
	}
}
