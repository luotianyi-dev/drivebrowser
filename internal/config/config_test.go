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
	if err != nil || cfg.Listen != "127.0.0.1:8080" || cfg.GoogleExport != ExportOffice || cfg.SiteName != "drivebrowser" || cfg.Footer.ShowDebug || cfg.Footer.ABVersion != "" ||
		cfg.UI.SizeUnit != SizeUnitIEC || cfg.UI.SizeMaxUnit != SizeMaxUnitT || cfg.UI.SizePrecision != 2 ||
		cfg.UI.HomeTitleMode != HomeTitleRootAndSite || cfg.UI.TitleSeparator != "·" ||
		cfg.UI.BreadcrumbRootMode != BreadcrumbRootCustom || cfg.UI.BreadcrumbRootText != "Home" ||
		!cfg.UI.FixedRowHeight {
		t.Fatalf("Defaults failed: %+v, %v", cfg, err)
	}
	for _, args := range [][]string{
		{"--config=missing.toml"}, {"--config="}, {"--root-folder-id="}, {"--service-account-file="},
		{"--mask=["}, {"--google-export=pdf"}, {"--listen="}, {"--service-account-base64=TEST_SENTINEL"}, {"--site-name=Library"},
		{"--show-debug=true"}, {"--footer-show-debug=true"}, {"--ab-version=canary"},
		{"--size-unit=si"}, {"--ui-size-unit=si"}, {"--size-max-unit=G"}, {"--size-precision=2"},
		{"--home-title-mode=site"}, {"--title-separator=|"}, {"--breadcrumb-root-mode=site"}, {"--breadcrumb-root-text=Root"},
		{"--fixed-row-height=false"}, {"--custom-html=<p>x</p>"}, {"--footer-custom-html=<p>x</p>"},
		{"--allow-unsafe-scripts=true"}, {"--footer-allow-unsafe-scripts=true"}, {"--public-dir=/tmp"},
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

func TestUISizeConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui.toml")
	data := `service_account_base64 = "e30="
root_folder_id = "root"

[ui]
size_unit = "si"
size_max_unit = " t "
size_precision = 0
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.SizeUnit != SizeUnitSI || cfg.UI.SizeMaxUnit != SizeMaxUnitT || cfg.UI.SizePrecision != 0 {
		t.Fatalf("Unexpected TOML [ui] config: %+v", cfg.UI)
	}

	env["DRIVEBROWSER_UI_SIZE_UNIT"] = "iec"
	env["DRIVEBROWSER_UI_SIZE_MAX_UNIT"] = " g "
	env["DRIVEBROWSER_UI_SIZE_PRECISION"] = "2"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.SizeUnit != SizeUnitIEC || cfg.UI.SizeMaxUnit != SizeMaxUnitG || cfg.UI.SizePrecision != 2 {
		t.Fatalf("Unexpected env-overridden [ui] config: %+v", cfg.UI)
	}

	for _, tc := range []struct {
		key, val string
	}{
		{"DRIVEBROWSER_UI_SIZE_UNIT", "binary"},
		{"DRIVEBROWSER_UI_SIZE_UNIT", ""},
		{"DRIVEBROWSER_UI_SIZE_MAX_UNIT", "M"},
		{"DRIVEBROWSER_UI_SIZE_MAX_UNIT", "E"},
		{"DRIVEBROWSER_UI_SIZE_MAX_UNIT", ""},
		{"DRIVEBROWSER_UI_SIZE_PRECISION", "-1"},
		{"DRIVEBROWSER_UI_SIZE_PRECISION", "3"},
		{"DRIVEBROWSER_UI_SIZE_PRECISION", "1.5"},
		{"DRIVEBROWSER_UI_SIZE_PRECISION", ""},
	} {
		resetEnv := map[string]string{
			"DRIVEBROWSER_SERVICE_ACCOUNT_BASE64": "e30=",
			"DRIVEBROWSER_ROOT_FOLDER_ID":         "root",
			tc.key:                                tc.val,
		}
		if _, err := load(nil, io.Discard, func(k string) (string, bool) { v, ok := resetEnv[k]; return v, ok }); err == nil {
			t.Errorf("Expected validation error for %s=%q", tc.key, tc.val)
		}
	}
}

func TestUITitleAndBreadcrumbConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui-titles.toml")
	data := `service_account_base64 = "e30="
root_folder_id = "root"

[ui]
home_title_mode = "site"
title_separator = "|"
breadcrumb_root_mode = "custom"
breadcrumb_root_text = "Files"
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.HomeTitleMode != HomeTitleSite || cfg.UI.TitleSeparator != "|" ||
		cfg.UI.BreadcrumbRootMode != BreadcrumbRootCustom || cfg.UI.BreadcrumbRootText != "Files" {
		t.Fatalf("Unexpected TOML title/breadcrumb [ui] config: %+v", cfg.UI)
	}

	env["DRIVEBROWSER_UI_HOME_TITLE_MODE"] = "root"
	env["DRIVEBROWSER_UI_TITLE_SEPARATOR"] = "/"
	env["DRIVEBROWSER_UI_BREADCRUMB_ROOT_MODE"] = "site"
	env["DRIVEBROWSER_UI_BREADCRUMB_ROOT_TEXT"] = "   "
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatalf("Unexpected error when breadcrumb_root_mode is site with blank text: %v", err)
	}
	if cfg.UI.HomeTitleMode != HomeTitleRoot || cfg.UI.TitleSeparator != "/" || cfg.UI.BreadcrumbRootMode != BreadcrumbRootSite {
		t.Fatalf("Unexpected env-overridden title/breadcrumb [ui] config: %+v", cfg.UI)
	}

	for _, extra := range []map[string]string{
		{"DRIVEBROWSER_UI_HOME_TITLE_MODE": "invalid"},
		{"DRIVEBROWSER_UI_HOME_TITLE_MODE": ""},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR": " \t "},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR": `\u0020`},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR": `\u12`},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR": `\uZZZZ`},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR": `\uD800`},
		{"DRIVEBROWSER_UI_BREADCRUMB_ROOT_MODE": "other"},
		{"DRIVEBROWSER_UI_BREADCRUMB_ROOT_MODE": "custom", "DRIVEBROWSER_UI_BREADCRUMB_ROOT_TEXT": "  "},
	} {
		resetEnv := map[string]string{
			"DRIVEBROWSER_SERVICE_ACCOUNT_BASE64": "e30=",
			"DRIVEBROWSER_ROOT_FOLDER_ID":         "root",
		}
		for k, v := range extra {
			resetEnv[k] = v
		}
		if _, err := load(nil, io.Discard, func(k string) (string, bool) { v, ok := resetEnv[k]; return v, ok }); err == nil {
			t.Errorf("Expected validation error for %v", extra)
		}
	}

	literalPath := filepath.Join(dir, "ui-literal-sep.toml")
	literalData := "service_account_base64 = \"e30=\"\nroot_folder_id = \"root\"\n\n[ui]\ntitle_separator = '\\u2022'\n"
	if err := os.WriteFile(literalPath, []byte(literalData), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = load([]string{"--config", literalPath}, io.Discard, func(string) (string, bool) { return "", false })
	if err != nil || cfg.UI.TitleSeparator != "•" {
		t.Fatalf("Expected TOML literal \\u2022 to decode to bullet, got %q, %v", cfg.UI.TitleSeparator, err)
	}

	for _, tc := range []struct {
		raw, want string
	}{
		{`\u00b7`, "·"},
		{`\u00B7`, "·"},
		{`\u2014`, "—"},
		{`\u003e\u003e`, ">>"},
		{`a\u00b7b`, "a·b"},
		{`\`, `\`},
	} {
		resetEnv := map[string]string{
			"DRIVEBROWSER_SERVICE_ACCOUNT_BASE64": "e30=",
			"DRIVEBROWSER_ROOT_FOLDER_ID":         "root",
			"DRIVEBROWSER_UI_TITLE_SEPARATOR":     tc.raw,
		}
		got, err := load(nil, io.Discard, func(k string) (string, bool) { v, ok := resetEnv[k]; return v, ok })
		if err != nil || got.UI.TitleSeparator != tc.want {
			t.Errorf("TitleSeparator %q = %q (err=%v), want %q", tc.raw, got.UI.TitleSeparator, err, tc.want)
		}
	}
}

func TestUIFixedRowHeightConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui-rows.toml")
	data := `service_account_base64 = "e30="
root_folder_id = "root"

[ui]
fixed_row_height = false
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.FixedRowHeight {
		t.Fatal("Expected fixed_row_height = false from TOML")
	}

	env["DRIVEBROWSER_UI_FIXED_ROW_HEIGHT"] = "true"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil || !cfg.UI.FixedRowHeight {
		t.Fatalf("Expected DRIVEBROWSER_UI_FIXED_ROW_HEIGHT=true to override TOML, got %v, %v", cfg.UI.FixedRowHeight, err)
	}

	env["DRIVEBROWSER_UI_FIXED_ROW_HEIGHT"] = "false"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil || cfg.UI.FixedRowHeight {
		t.Fatalf("Expected DRIVEBROWSER_UI_FIXED_ROW_HEIGHT=false to override, got %v, %v", cfg.UI.FixedRowHeight, err)
	}

	for _, bad := range []string{"yes", "invalid", ""} {
		env["DRIVEBROWSER_UI_FIXED_ROW_HEIGHT"] = bad
		if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "DRIVEBROWSER_UI_FIXED_ROW_HEIGHT") {
			t.Errorf("Expected error for DRIVEBROWSER_UI_FIXED_ROW_HEIGHT=%q, got %v", bad, err)
		}
	}
}

func TestFooterCustomHTMLConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "footer.toml")
	data := `service_account_base64 = "e30="
root_folder_id = "root"

[footer]
custom_html = "<p>Legal notice</p>"
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Footer.CustomHTML != "<p>Legal notice</p>" || cfg.Footer.AllowUnsafeScripts {
		t.Fatalf("Unexpected footer config from TOML: %+v", cfg.Footer)
	}

	env["DRIVEBROWSER_FOOTER_CUSTOM_HTML"] = `<script src="https://stats.example/s.js"></script>`
	env["DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS"] = "true"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil || cfg.Footer.CustomHTML != `<script src="https://stats.example/s.js"></script>` || !cfg.Footer.AllowUnsafeScripts {
		t.Fatalf("Expected env override for footer config, got %+v, %v", cfg.Footer, err)
	}

	for _, bad := range []string{"yes", ""} {
		env["DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS"] = bad
		if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS") {
			t.Errorf("Expected error for DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS=%q, got %v", bad, err)
		}
	}
	delete(env, "DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS")

	badTOML := filepath.Join(dir, "bad-footer.toml")
	if err := os.WriteFile(badTOML, []byte("service_account_base64 = \"e30=\"\nroot_folder_id = \"root\"\n[footer]\nallow_unsafe_scripts = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load([]string{"--config", badTOML}, io.Discard, lookup); err == nil {
		t.Error("Expected allow_unsafe_scripts in TOML [footer] to be rejected")
	}
}

func TestPublicDirConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "public.toml")
	data := `service_account_base64 = "e30="
root_folder_id = "root"

[public]
dir = "static"
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(dir, "static")
	if cfg.Public.Dir != wantDir {
		t.Fatalf("Public.Dir = %q, want %q", cfg.Public.Dir, wantDir)
	}

	env["DRIVEBROWSER_PUBLIC_DIR"] = "/srv/public"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil || cfg.Public.Dir != "/srv/public" {
		t.Fatalf("Expected DRIVEBROWSER_PUBLIC_DIR override, got %q, %v", cfg.Public.Dir, err)
	}
}
