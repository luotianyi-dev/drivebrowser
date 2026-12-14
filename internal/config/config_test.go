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
	data := `[server]
listen = "localhost:9000"
public_directory = "public"
strict_csp = false

[google]
service_account_file = "keys/account.json"
impersonate_user = "user@example.test"
root_folder_id = "toml"
native_export = "disabled"

[rules]
mask = ["toml"]
disallow = ["private/**"]

[ui]
site_name = "TOML Library"
footer_show_debug_info = true
footer_abtest_hint_text = " toml-a "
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
		"DRIVEBROWSER_UI_SITE_NAME":     "Team Library",
	}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	cfg, err := load([]string{"--config", path, "--root-folder-id=cli", "--mask=one", "--mask=two"}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Google.ServiceAccountFile != filepath.Join(dir, "keys", "account.json") ||
		cfg.Server.PublicDirectory != filepath.Join(dir, "public") ||
		cfg.Server.StrictCSP ||
		cfg.Google.RootFolderID != "cli" ||
		cfg.Google.ImpersonateUser != "" ||
		cfg.Server.Listen != "localhost:9000" ||
		cfg.Google.NativeExport != ExportDisabled ||
		cfg.UI.SiteName != "Team Library" ||
		!cfg.UI.FooterShowDebugInfo ||
		cfg.UI.FooterABTestHintText != "toml-a" ||
		!slices.Equal(cfg.Rules.Mask, []string{"one", "two"}) ||
		len(cfg.Rules.Disallow) != 0 {
		t.Fatalf("Unexpected merged configuration: %+v", cfg)
	}

	env["DRIVEBROWSER_STRICT_CSP"] = "true"
	env["DRIVEBROWSER_PUBLIC_DIRECTORY"] = "/srv/public"
	env["DRIVEBROWSER_UI_FOOTER_SHOW_DEBUG_INFO"] = "false"
	env["DRIVEBROWSER_UI_FOOTER_ABTEST_HINT_TEXT"] = " canary-b "
	env["DRIVEBROWSER_SERVICE_ACCOUNT_BASE64"] = "e30="
	if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil {
		t.Fatal("Credentials from distinct sources were accepted together")
	}
	cfg, err = load([]string{"--config", path, "--service-account-file=", "--mask=", "--strict-csp=false", "--public-directory=/cli/public"}, io.Discard, lookup)
	if err != nil ||
		cfg.Google.ServiceAccountFile != "" ||
		len(cfg.Rules.Mask) != 0 ||
		cfg.Google.RootFolderID != "env" ||
		cfg.Server.StrictCSP ||
		cfg.Server.PublicDirectory != "/cli/public" ||
		cfg.UI.FooterShowDebugInfo ||
		cfg.UI.FooterABTestHintText != "canary-b" {
		t.Fatalf("Explicit CLI overrides did not apply: %+v, %v", cfg, err)
	}
	if decoded, err := cfg.Credentials(); err != nil || string(decoded) != "{}" {
		t.Fatalf("Could not decode in-memory test credentials: %v", err)
	}

	delete(env, "DRIVEBROWSER_CONFIG")
	delete(env, "DRIVEBROWSER_SERVICE_ACCOUNT_BASE64")
	delete(env, "DRIVEBROWSER_UI_SITE_NAME")
	delete(env, "DRIVEBROWSER_UI_FOOTER_SHOW_DEBUG_INFO")
	delete(env, "DRIVEBROWSER_STRICT_CSP")
	delete(env, "DRIVEBROWSER_PUBLIC_DIRECTORY")
	env["DRIVEBROWSER_UI_FOOTER_ABTEST_HINT_TEXT"] = "  \t "
	env["DRIVEBROWSER_SERVICE_ACCOUNT_FILE"] = "relative.json"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil ||
		cfg.Google.ServiceAccountFile != "relative.json" ||
		cfg.UI.SiteName != "TOML Library" ||
		!cfg.UI.FooterShowDebugInfo ||
		cfg.UI.FooterABTestHintText != "" ||
		!slices.Equal(cfg.Rules.Mask, []string{"env"}) {
		t.Fatalf("Environment override failed: %+v, %v", cfg, err)
	}
}

func TestDefaultAndInvalidConfiguration(t *testing.T) {
	t.Chdir(t.TempDir())
	env := map[string]string{"DRIVEBROWSER_ROOT_FOLDER_ID": "root", "DRIVEBROWSER_SERVICE_ACCOUNT_FILE": "creds.json"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	cfg, err := load(nil, io.Discard, lookup)
	if err != nil ||
		cfg.Server.Listen != "127.0.0.1:6742" ||
		cfg.Server.PublicDirectory != "" ||
		!cfg.Server.StrictCSP ||
		cfg.Google.NativeExport != ExportOffice ||
		cfg.UI.SiteName != "drivebrowser" ||
		cfg.UI.TitleSeparator != "·" ||
		cfg.UI.TitleHomeMode != HomeTitleRootAndSite ||
		cfg.UI.BreadcrumbHomeMode != BreadcrumbRootCustom ||
		cfg.UI.BreadcrumbHomeText != "首页" ||
		!cfg.UI.FilelistHeightFixed ||
		!cfg.UI.FilelistSizeUnitSI ||
		cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitT ||
		cfg.UI.FilelistSizePrecision != 2 ||
		cfg.UI.FooterShowDebugInfo ||
		cfg.UI.FooterCustomHTML != "" ||
		cfg.UI.FooterCustomHTMLFile != "" ||
		cfg.UI.FooterABTestHintText != "" {
		t.Fatalf("Defaults failed: %+v, %v", cfg, err)
	}
	for _, args := range [][]string{
		{"--config=missing.toml"}, {"--config="}, {"--root-folder-id="}, {"--service-account-file="},
		{"--mask=["}, {"--native-export=pdf"}, {"--google-export=office"}, {"--listen="},
		{"--service-account-base64=TEST_SENTINEL"},
		{"--site-name=Library"}, {"--title-separator=|"}, {"--title-home-mode=site"},
		{"--breadcrumb-home-mode=site"}, {"--breadcrumb-home-text=Root"},
		{"--filelist-height-fixed=false"}, {"--filelist-size-unit-si=false"}, {"--filelist-size-max-unit=G"}, {"--filelist-size-precision=2"},
		{"--footer-show-debug-info=true"}, {"--footer-custom-html=<p>x</p>"}, {"--footer-custom-html-file=f.html"}, {"--footer-abtest-hint-text=a"},
		{"--cache-backend=none"}, {"--cache-ttl=5m"}, {"--cache-scan-interval=10m"}, {"--cache-scan-concurrency=2"},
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
	env["DRIVEBROWSER_UI_SITE_NAME"] = " \t"
	if _, err := load(nil, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "ui.site_name") {
		t.Errorf("Expected a validation error for a blank site name, got %v", err)
	}
	delete(env, "DRIVEBROWSER_UI_SITE_NAME")
	for _, key := range []string{"DRIVEBROWSER_STRICT_CSP", "DRIVEBROWSER_UI_FILELIST_HEIGHT_FIXED", "DRIVEBROWSER_UI_FILELIST_SIZE_UNIT_SI", "DRIVEBROWSER_UI_FOOTER_SHOW_DEBUG_INFO"} {
		for _, value := range []string{"yes", ""} {
			env[key] = value
			if _, err := load(nil, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("Expected a validation error for %s=%q, got %v", key, value, err)
			}
		}
		delete(env, key)
	}
	if err := os.WriteFile("drivebrowser.toml", []byte("[google]\nservice_account_base64 = [\"TEST_SENTINEL\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(nil, io.Discard, lookup); err == nil || strings.Contains(err.Error(), "TEST_SENTINEL") {
		t.Errorf("Expected a sanitized error for the invalid default file, got %v", err)
	}
	var help bytes.Buffer
	if _, err := load([]string{"--help"}, &help, lookup); !errors.Is(err, flag.ErrHelp) ||
		!strings.Contains(help.String(), "-native-export") ||
		!strings.Contains(help.String(), "-public-directory") ||
		!strings.Contains(help.String(), "-strict-csp") {
		t.Errorf("Help failed: %v, %q", err, &help)
	}
}

func TestUIConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui.toml")
	data := `[google]
service_account_base64 = "e30="
root_folder_id = "root"

[ui]
title_separator = '\u2014'
title_home_mode = "site_name"
breadcrumb_home_mode = "root"
breadcrumb_home_text = "Drive Root"
filelist_height_fixed = false
filelist_size_unit_si = false
filelist_size_max_unit = " p "
filelist_size_precision = 0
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
	if cfg.UI.TitleSeparator != "—" ||
		cfg.UI.TitleHomeMode != HomeTitleSite ||
		cfg.UI.BreadcrumbHomeMode != BreadcrumbRootFolder ||
		cfg.UI.BreadcrumbHomeText != "Drive Root" ||
		cfg.UI.FilelistHeightFixed ||
		cfg.UI.FilelistSizeUnitSI ||
		cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitP ||
		cfg.UI.FilelistSizePrecision != 0 {
		t.Fatalf("Unexpected UI config from TOML: %+v", cfg.UI)
	}

	env["DRIVEBROWSER_UI_TITLE_SEPARATOR"] = `\u00bb`
	env["DRIVEBROWSER_UI_TITLE_HOME_MODE"] = "root"
	env["DRIVEBROWSER_UI_BREADCRUMB_HOME_MODE"] = "custom"
	env["DRIVEBROWSER_UI_BREADCRUMB_HOME_TEXT"] = "Files"
	env["DRIVEBROWSER_UI_FILELIST_HEIGHT_FIXED"] = "true"
	env["DRIVEBROWSER_UI_FILELIST_SIZE_UNIT_SI"] = "true"
	env["DRIVEBROWSER_UI_FILELIST_SIZE_MAX_UNIT"] = "g"
	env["DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION"] = "1"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil ||
		cfg.UI.TitleSeparator != "»" ||
		cfg.UI.TitleHomeMode != HomeTitleRoot ||
		cfg.UI.BreadcrumbHomeMode != BreadcrumbRootCustom ||
		cfg.UI.BreadcrumbHomeText != "Files" ||
		!cfg.UI.FilelistHeightFixed ||
		!cfg.UI.FilelistSizeUnitSI ||
		cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitG ||
		cfg.UI.FilelistSizePrecision != 1 {
		t.Fatalf("Unexpected UI config from env: %+v, %v", cfg.UI, err)
	}

	for _, tc := range []struct {
		key, val, wantErr string
	}{
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR", "  ", "ui.title_separator"},
		{"DRIVEBROWSER_UI_TITLE_SEPARATOR", `\u123`, "ui.title_separator"},
		{"DRIVEBROWSER_UI_TITLE_HOME_MODE", "invalid", "ui.title_home_mode"},
		{"DRIVEBROWSER_UI_BREADCRUMB_HOME_MODE", "invalid", "ui.breadcrumb_home_mode"},
		{"DRIVEBROWSER_UI_BREADCRUMB_HOME_TEXT", "   ", "ui.breadcrumb_home_text"},
		{"DRIVEBROWSER_UI_FILELIST_SIZE_MAX_UNIT", "M", "ui.filelist_size_max_unit"},
		{"DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION", "3", "ui.filelist_size_precision"},
		{"DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION", "abc", "DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION"},
	} {
		prev, had := env[tc.key]
		env[tc.key] = tc.val
		if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("Expected error containing %q for %s=%q, got %v", tc.wantErr, tc.key, tc.val, err)
		}
		if had {
			env[tc.key] = prev
		} else {
			delete(env, tc.key)
		}
	}
}

func TestFooterCustomHTMLAndFile(t *testing.T) {
	dir := t.TempDir()
	footerFile := filepath.Join(dir, "partials", "footer.html")
	if err := os.MkdirAll(filepath.Dir(footerFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(footerFile, []byte("<p>From file</p>"), 0600); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "footer.toml")
	data := `[google]
service_account_base64 = "e30="
root_folder_id = "root"

[ui]
footer_custom_html_file = "partials/footer.html"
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
	if cfg.UI.FooterCustomHTMLFile != footerFile {
		t.Fatalf("FooterCustomHTMLFile = %q, want %q", cfg.UI.FooterCustomHTMLFile, footerFile)
	}
	html, err := cfg.FooterCustomHTML()
	if err != nil || html != "<p>From file</p>" {
		t.Fatalf("FooterCustomHTML() = %q, %v", html, err)
	}

	// Mutually exclusive with footer_custom_html.
	env["DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML"] = "<p>Inline</p>"
	if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("Expected mutual exclusion error, got %v", err)
	}

	// Clearing file via env allows inline HTML.
	env["DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML_FILE"] = ""
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	html, err = cfg.FooterCustomHTML()
	if err != nil || html != "<p>Inline</p>" {
		t.Fatalf("Inline FooterCustomHTML() = %q, %v", html, err)
	}

	// Missing file returns an error when read.
	env["DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML"] = ""
	env["DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML_FILE"] = filepath.Join(dir, "missing.html")
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.FooterCustomHTML(); err == nil {
		t.Fatal("Expected error for missing footer_custom_html_file")
	}
}

func TestDownloadDomainsConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "drivebrowser.toml")
	content := `
[server]
download_domains = ["CDN1.example.com", "https://cdn2.example.com:8443", "cdn1.example.com"]

[google]
service_account_file = "sa.json"
root_folder_id = "root"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	wantTOML := []string{"cdn1.example.com", "https://cdn2.example.com:8443"}
	if !slices.Equal(cfg.Server.DownloadDomains, wantTOML) {
		t.Fatalf("TOML DownloadDomains = %v, want %v", cfg.Server.DownloadDomains, wantTOML)
	}

	env["DRIVEBROWSER_DOWNLOAD_DOMAINS"] = "mirror1.test, http://mirror2.test:8080, MIRROR1.test"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	wantEnv := []string{"mirror1.test", "http://mirror2.test:8080"}
	if !slices.Equal(cfg.Server.DownloadDomains, wantEnv) {
		t.Fatalf("Env DownloadDomains = %v, want %v", cfg.Server.DownloadDomains, wantEnv)
	}

	cfg, err = load([]string{"--config", path, "--download-domain", "cli1.test", "--download-domain", "https://cli2.test"}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	wantCLI := []string{"cli1.test", "https://cli2.test"}
	if !slices.Equal(cfg.Server.DownloadDomains, wantCLI) {
		t.Fatalf("CLI DownloadDomains = %v, want %v", cfg.Server.DownloadDomains, wantCLI)
	}

	// Empty CLI flag clears configured domains.
	cfg, err = load([]string{"--config", path, "--download-domain", ""}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Server.DownloadDomains) != 0 {
		t.Fatalf("Cleared DownloadDomains = %v, want empty", cfg.Server.DownloadDomains)
	}

	// Invalid env and domain values fail validation.
	for _, invalid := range []string{"a.test,,b.test", "ftp://bad.test", "bad.test/path", "user@bad.test"} {
		env["DRIVEBROWSER_DOWNLOAD_DOMAINS"] = invalid
		if _, err := load([]string{"--config", path}, io.Discard, lookup); err == nil {
			t.Errorf("Expected error for DRIVEBROWSER_DOWNLOAD_DOMAINS=%q", invalid)
		}
	}
}

func TestI18nConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "drivebrowser.toml")
	content := `
[google]
service_account_file = "sa.json"
root_folder_id = "root"

[ui]
site_name = "默认站点"
breadcrumb_home_text = "全部文件"

[i18n.en]
site_name = "English Site"
breadcrumb_home_text = "All Files"

[i18n.zh-Hans]
site_name = "简体站点"

[i18n.zh-Hant]
site_name = "繁體站點"
breadcrumb_home_text = "所有檔案"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.I18n.EN.SiteName != "English Site" || cfg.I18n.EN.BreadcrumbHomeText != "All Files" ||
		cfg.I18n.ZhHans.SiteName != "简体站点" || cfg.I18n.ZhHans.BreadcrumbHomeText != "" ||
		cfg.I18n.ZhHant.SiteName != "繁體站點" || cfg.I18n.ZhHant.BreadcrumbHomeText != "所有檔案" {
		t.Fatalf("Unexpected TOML i18n config: %+v", cfg.I18n)
	}

	env["DRIVEBROWSER_I18N_EN_SITE_NAME"] = "Env English"
	env["DRIVEBROWSER_I18N_ZH_HANS_BREADCRUMB_HOME_TEXT"] = "环境变量首页"
	env["DRIVEBROWSER_I18N_ZH_HANT_SITE_NAME"] = "環境變數站點"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.I18n.EN.SiteName != "Env English" ||
		cfg.I18n.ZhHans.BreadcrumbHomeText != "环境变量首页" ||
		cfg.I18n.ZhHant.SiteName != "環境變數站點" {
		t.Fatalf("Unexpected env i18n overrides: %+v", cfg.I18n)
	}
}

func TestCacheConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "drivebrowser.toml")
	content := `
[google]
service_account_file = "sa.json"
root_folder_id = "root"

[cache]
backend = "none"
ttl = "15m"
scan_interval = "0"
scan_concurrency = 8
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }

	cfg, err := load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	ttl, err := cfg.Cache.TTLDuration()
	if err != nil || ttl.String() != "15m0s" {
		t.Fatalf("Unexpected TTLDuration: %v, %v", ttl, err)
	}
	interval, err := cfg.Cache.ScanIntervalDuration()
	if err != nil || interval != 0 {
		t.Fatalf("Unexpected ScanIntervalDuration: %v, %v", interval, err)
	}
	if cfg.Cache.Backend != CacheBackendNone || cfg.Cache.ScanConcurrency != 8 {
		t.Fatalf("Unexpected TOML cache config: %+v", cfg.Cache)
	}

	env["DRIVEBROWSER_CACHE_BACKEND"] = " MEMORY "
	env["DRIVEBROWSER_CACHE_TTL"] = "5m"
	env["DRIVEBROWSER_CACHE_SCAN_INTERVAL"] = "1h"
	env["DRIVEBROWSER_CACHE_SCAN_CONCURRENCY"] = "2"
	cfg, err = load([]string{"--config", path}, io.Discard, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cache.Backend != CacheBackendMemory || cfg.Cache.TTL != "5m" || cfg.Cache.ScanInterval != "1h" || cfg.Cache.ScanConcurrency != 2 {
		t.Fatalf("Unexpected env cache overrides: %+v", cfg.Cache)
	}

	for _, invalid := range []map[string]string{
		{"DRIVEBROWSER_CACHE_BACKEND": "redis"},
		{"DRIVEBROWSER_CACHE_TTL": "0s"},
		{"DRIVEBROWSER_CACHE_TTL": "-5m"},
		{"DRIVEBROWSER_CACHE_TTL": "bad"},
		{"DRIVEBROWSER_CACHE_SCAN_INTERVAL": "-1m"},
		{"DRIVEBROWSER_CACHE_SCAN_INTERVAL": "invalid"},
		{"DRIVEBROWSER_CACHE_SCAN_CONCURRENCY": "0"},
		{"DRIVEBROWSER_CACHE_SCAN_CONCURRENCY": "65"},
		{"DRIVEBROWSER_CACHE_SCAN_CONCURRENCY": "abc"},
	} {
		testEnv := map[string]string{}
		for k, v := range invalid {
			testEnv[k] = v
		}
		badLookup := func(key string) (string, bool) { value, ok := testEnv[key]; return value, ok }
		if _, err := load([]string{"--config", path}, io.Discard, badLookup); err == nil {
			t.Errorf("Expected validation error for %v", invalid)
		}
	}
}
