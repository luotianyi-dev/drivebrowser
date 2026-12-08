package config

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConfigurationPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "example.toml")
	data := `service_account_file = "keys/account.json"
root_folder_id = "toml"
impersonate_user = "user@example.test"
listen = "localhost:9000"
mask = ["toml"]
disallow = ["private/**"]
google_export = "disabled"
site_name = "TOML Library"

[footer]
show_debug = true
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"DRIVEBROWSER_CONFIG":           filepath.Join(dir, "missing.toml"),
		"DRIVEBROWSER_ROOT_FOLDER_ID":   "env",
		"DRIVEBROWSER_MASK":             `["env"]`,
		"DRIVEBROWSER_DISALLOW":         `[]`,
		"DRIVEBROWSER_IMPERSONATE_USER": "",
		"DRIVEBROWSER_SITE_NAME":        "Team Library",
	}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	cfg, err := load([]string{"--config", path, "--root-folder-id=cli", "--mask=one", "--mask=two"}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServiceAccountFile != filepath.Join(dir, "keys", "account.json") || cfg.RootFolderID != "cli" ||
		cfg.ImpersonateUser != "" || cfg.Listen != "localhost:9000" || cfg.GoogleExport != ExportDisabled || cfg.SiteName != "Team Library" ||
		!cfg.Footer.ShowDebug || !slices.Equal(cfg.Mask, []string{"one", "two"}) || len(cfg.Disallow) != 0 {
		t.Fatalf("Unexpected merged configuration: %+v", cfg)
	}

	env["DRIVEBROWSER_FOOTER_SHOW_DEBUG"] = "false"
	env["DRIVEBROWSER_AB_VERSION"] = " canary-b "
	env["DRIVEBROWSER_SERVICE_ACCOUNT_BASE64"] = "e30="
	if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil {
		t.Fatal("Credentials from distinct sources were accepted together")
	}
	cfg, err = load([]string{"--config", path, "--service-account-file=", "--mask="}, io.Discard, lookup)
	if err != nil || cfg.ServiceAccountFile != "" || len(cfg.Mask) != 0 || cfg.RootFolderID != "env" || cfg.Footer.ShowDebug || cfg.Footer.ABVersion != "canary-b" {
		t.Fatalf("Explicit clears did not apply: %+v, %v", cfg, err)
	}
	if decoded, err := cfg.Credentials(); err != nil || string(decoded) != "{}" {
		t.Fatalf("Could not decode in-memory test credentials: %v", err)
	}

	delete(env, "DRIVEBROWSER_CONFIG")
	delete(env, "DRIVEBROWSER_SERVICE_ACCOUNT_BASE64")
	delete(env, "DRIVEBROWSER_SITE_NAME")
	delete(env, "DRIVEBROWSER_FOOTER_SHOW_DEBUG")
	env["DRIVEBROWSER_AB_VERSION"] = "  \t "
	env["DRIVEBROWSER_SERVICE_ACCOUNT_FILE"] = "relative.json"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil || cfg.ServiceAccountFile != "relative.json" || cfg.SiteName != "TOML Library" || !cfg.Footer.ShowDebug || cfg.Footer.ABVersion != "" || !slices.Equal(cfg.Mask, []string{"env"}) {
		t.Fatalf("Environment override failed: %+v, %v", cfg, err)
	}
}

func TestDefaultAndInvalidConfiguration(t *testing.T) {
	t.Chdir(t.TempDir())
	env := map[string]string{"DRIVEBROWSER_ROOT_FOLDER_ID": "root", "DRIVEBROWSER_SERVICE_ACCOUNT_FILE": "creds.json"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	cfg, err := load(nil, io.Discard, lookup)
	if err != nil || cfg.Listen != "127.0.0.1:8080" || cfg.GoogleExport != ExportOffice || cfg.SiteName != "drivebrowser" || cfg.Footer.ShowDebug || cfg.Footer.ABVersion != "" {
		t.Fatalf("Defaults failed: %v, %v", cfg, err)
	}
	for _, args := range [][]string{
		{"--config=missing.toml"}, {"--config="}, {"--root-folder-id="}, {"--service-account-file="},
		{"--mask=["}, {"--google-export=pdf"}, {"--listen="}, {"--service-account-base64=TEST_SENTINEL"}, {"--site-name=Library"},
		{"--show-debug=true"}, {"--footer-show-debug=true"}, {"--ab-version=canary"},
	} {
		if _, err := load(args, io.Discard, lookup); err == nil || strings.Contains(err.Error(), "TEST_SENTINEL") {
			t.Errorf("Expected a sanitized configuration error for %v, got %v", args, err)
		}
	}
	for _, value := range []string{`{}`, `null`, `[null]`, `[42]`, `["["]`} {
		env["DRIVEBROWSER_MASK"] = value
		if _, err := load(nil, io.Discard, lookup); err == nil {
			t.Errorf("Invalid environment rules accepted: %s", value)
		}
	}
	delete(env, "DRIVEBROWSER_MASK")
	env["DRIVEBROWSER_SITE_NAME"] = " \t"
	if _, err := load(nil, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "site_name") {
		t.Errorf("Expected a validation error for a blank site name, got %v", err)
	}
	delete(env, "DRIVEBROWSER_SITE_NAME")
	for _, value := range []string{"yes", ""} {
		env["DRIVEBROWSER_FOOTER_SHOW_DEBUG"] = value
		if _, err := load(nil, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "DRIVEBROWSER_FOOTER_SHOW_DEBUG") {
			t.Errorf("Expected a validation error for DRIVEBROWSER_FOOTER_SHOW_DEBUG=%q, got %v", value, err)
		}
	}
	delete(env, "DRIVEBROWSER_FOOTER_SHOW_DEBUG")
	if err := os.WriteFile("drivebrowser.toml", []byte(`service_account_base64 = ["TEST_SENTINEL"]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(nil, io.Discard, lookup); err == nil || strings.Contains(err.Error(), "TEST_SENTINEL") {
		t.Errorf("Expected a sanitized error for the invalid default file, got %v", err)
	}
	var help bytes.Buffer
	if _, err := load([]string{"--help"}, &help, lookup); !errors.Is(err, flag.ErrHelp) || !strings.Contains(help.String(), "-google-export") {
		t.Errorf("Help failed: %v, %q", err, &help)
	}
	if err := os.WriteFile("drivebrowser.toml", []byte("[footer]\nab_version = \"canary\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(nil, io.Discard, lookup); err == nil {
		t.Error("Expected ab_version in TOML [footer] to be rejected")
	}
}
