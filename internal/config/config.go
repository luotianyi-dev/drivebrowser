package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/pelletier/go-toml/v2"
)

const (
	ExportOffice   = "office"
	ExportDisabled = "disabled"

	SizeMaxUnitG         = "G"
	SizeMaxUnitT         = "T"
	SizeMaxUnitP         = "P"
	HomeTitleSite        = "site_name"
	HomeTitleRoot        = "root"
	HomeTitleRootAndSite = "default"
	BreadcrumbRootCustom = "custom"
	BreadcrumbRootSite   = "site"
	BreadcrumbRootFolder = "root"

	CacheBackendMemory = "memory"
	CacheBackendNone   = "none"
)

type ServerConfig struct {
	Listen          string   `toml:"listen"`
	PublicDirectory string   `toml:"public_directory"`
	StrictCSP       bool     `toml:"strict_csp"`
	DownloadDomains []string `toml:"download_domains"`
}

type GoogleConfig struct {
	ServiceAccountFile   string `toml:"service_account_file"`
	ServiceAccountBase64 string `toml:"service_account_base64"`
	ImpersonateUser      string `toml:"impersonate_user"`
	RootFolderID         string `toml:"root_folder_id"`
	NativeExport         string `toml:"native_export"`
}

type RulesConfig struct {
	Mask     []string `toml:"mask"`
	Disallow []string `toml:"disallow"`
}

type UIConfig struct {
	SiteName              string `toml:"site_name"`
	TitleSeparator        string `toml:"title_separator"`
	TitleHomeMode         string `toml:"title_home_mode"`
	BreadcrumbHomeMode    string `toml:"breadcrumb_home_mode"`
	BreadcrumbHomeText    string `toml:"breadcrumb_home_text"`
	FilelistHeightFixed   bool   `toml:"filelist_height_fixed"`
	FilelistSizeUnitSI    bool   `toml:"filelist_size_unit_si"`
	FilelistSizeMaxUnit   string `toml:"filelist_size_max_unit"`
	FilelistSizePrecision int    `toml:"filelist_size_precision"`
	FooterShowDebugInfo   bool   `toml:"footer_show_debug_info"`
	FooterCustomHTML      string `toml:"footer_custom_html"`
	FooterCustomHTMLFile  string `toml:"footer_custom_html_file"`
	FooterABTestHintText  string `toml:"footer_abtest_hint_text"`
}

type I18nLocaleConfig struct {
	SiteName           string `toml:"site_name"`
	BreadcrumbHomeText string `toml:"breadcrumb_home_text"`
}

type I18nConfig struct {
	EN     I18nLocaleConfig `toml:"en"`
	ZhHans I18nLocaleConfig `toml:"zh-Hans"`
	ZhHant I18nLocaleConfig `toml:"zh-Hant"`
}

type CacheConfig struct {
	Backend         string `toml:"backend"`
	TTL             string `toml:"ttl"`
	ScanInterval    string `toml:"scan_interval"`
	ScanConcurrency int    `toml:"scan_concurrency"`
}

func (c CacheConfig) TTLDuration() (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(c.TTL))
	if err != nil || d <= 0 {
		return 0, errors.New("cache.ttl must be a positive duration (e.g. 10m)")
	}
	return d, nil
}

func (c CacheConfig) ScanIntervalDuration() (time.Duration, error) {
	raw := strings.TrimSpace(c.ScanInterval)
	if raw == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, errors.New("cache.scan_interval must be 0 or a non-negative duration (e.g. 30m)")
	}
	return d, nil
}

type Config struct {
	Server ServerConfig `toml:"server"`
	Google GoogleConfig `toml:"google"`
	Rules  RulesConfig  `toml:"rules"`
	UI     UIConfig     `toml:"ui"`
	I18n   I18nConfig   `toml:"i18n"`
	Cache  CacheConfig  `toml:"cache"`
}

func Load(args []string, help io.Writer) (Config, error) {
	return load(args, help, os.LookupEnv)
}

func load(args []string, help io.Writer, env func(string) (string, bool)) (Config, error) {
	var cli Config
	var configPath string
	flags := flag.NewFlagSet("drivebrowser", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&configPath, "config", "", "path to the TOML configuration file")
	flags.StringVar(&cli.Server.Listen, "listen", "", "address to listen on (default 127.0.0.1:6742)")
	flags.StringVar(&cli.Server.PublicDirectory, "public-directory", "", "directory of public static files to serve at runtime")
	flags.BoolVar(&cli.Server.StrictCSP, "strict-csp", true, "enable strict Content-Security-Policy (default true)")
	flags.Func("download-domain", "allowed file download domain, host[:port] or http(s)://host[:port] (repeatable, empty to clear)", appendRule(&cli.Server.DownloadDomains))
	flags.StringVar(&cli.Google.ServiceAccountFile, "service-account-file", "", "path to the Service Account JSON file")
	flags.StringVar(&cli.Google.ImpersonateUser, "impersonate-user", "", "Google Workspace user email to impersonate")
	flags.StringVar(&cli.Google.RootFolderID, "root-folder-id", "", "Google Drive root folder ID")
	flags.StringVar(&cli.Google.NativeExport, "native-export", "", "native document export mode: office or disabled (default office)")
	flags.Func("mask", "hide a root-relative glob (repeatable, empty to clear)", appendRule(&cli.Rules.Mask))
	flags.Func("disallow", "prohibit a root-relative glob (repeatable, empty to clear)", appendRule(&cli.Rules.Disallow))
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintln(help, "Usage: drivebrowser [options]")
			flags.PrintDefaults()
			return Config{}, err
		}
		return Config{}, errors.New("Invalid command-line arguments. Run drivebrowser --help for usage")
	}
	if flags.NArg() != 0 {
		return Config{}, errors.New("Unexpected positional arguments. Run drivebrowser --help for usage")
	}
	set := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })

	cfg := Config{
		Server: ServerConfig{
			Listen:    "127.0.0.1:6742",
			StrictCSP: true,
		},
		Google: GoogleConfig{
			NativeExport: ExportOffice,
		},
		UI: UIConfig{
			SiteName:              "drivebrowser",
			TitleSeparator:        "·",
			TitleHomeMode:         HomeTitleRootAndSite,
			BreadcrumbHomeMode:    BreadcrumbRootCustom,
			BreadcrumbHomeText:    "首页",
			FilelistHeightFixed:   true,
			FilelistSizeUnitSI:    true,
			FilelistSizeMaxUnit:   SizeMaxUnitT,
			FilelistSizePrecision: 2,
		},
		Cache: CacheConfig{
			Backend:         CacheBackendMemory,
			TTL:             "10m",
			ScanInterval:    "30m",
			ScanConcurrency: 4,
		},
	}
	path, explicit := env("DRIVEBROWSER_CONFIG")
	if set["config"] {
		path, explicit = configPath, true
	}
	if !explicit {
		path = "drivebrowser.toml"
	}
	if err := readTOML(path, explicit, &cfg); err != nil {
		return Config{}, err
	}

	for _, field := range []struct {
		name string
		env  string
		dst  *string
		cli  string
	}{
		{"listen", "LISTEN", &cfg.Server.Listen, cli.Server.Listen},
		{"public-directory", "PUBLIC_DIRECTORY", &cfg.Server.PublicDirectory, cli.Server.PublicDirectory},
		{"service-account-file", "SERVICE_ACCOUNT_FILE", &cfg.Google.ServiceAccountFile, cli.Google.ServiceAccountFile},
		{"", "SERVICE_ACCOUNT_BASE64", &cfg.Google.ServiceAccountBase64, ""},
		{"impersonate-user", "IMPERSONATE_USER", &cfg.Google.ImpersonateUser, cli.Google.ImpersonateUser},
		{"root-folder-id", "ROOT_FOLDER_ID", &cfg.Google.RootFolderID, cli.Google.RootFolderID},
		{"native-export", "NATIVE_EXPORT", &cfg.Google.NativeExport, cli.Google.NativeExport},
		{"", "UI_SITE_NAME", &cfg.UI.SiteName, ""},
		{"", "UI_TITLE_SEPARATOR", &cfg.UI.TitleSeparator, ""},
		{"", "UI_TITLE_HOME_MODE", &cfg.UI.TitleHomeMode, ""},
		{"", "UI_BREADCRUMB_HOME_MODE", &cfg.UI.BreadcrumbHomeMode, ""},
		{"", "UI_BREADCRUMB_HOME_TEXT", &cfg.UI.BreadcrumbHomeText, ""},
		{"", "UI_FILELIST_SIZE_MAX_UNIT", &cfg.UI.FilelistSizeMaxUnit, ""},
		{"", "UI_FOOTER_CUSTOM_HTML", &cfg.UI.FooterCustomHTML, ""},
		{"", "UI_FOOTER_CUSTOM_HTML_FILE", &cfg.UI.FooterCustomHTMLFile, ""},
		{"", "UI_FOOTER_ABTEST_HINT_TEXT", &cfg.UI.FooterABTestHintText, ""},
		{"", "I18N_EN_SITE_NAME", &cfg.I18n.EN.SiteName, ""},
		{"", "I18N_EN_BREADCRUMB_HOME_TEXT", &cfg.I18n.EN.BreadcrumbHomeText, ""},
		{"", "I18N_ZH_HANS_SITE_NAME", &cfg.I18n.ZhHans.SiteName, ""},
		{"", "I18N_ZH_HANS_BREADCRUMB_HOME_TEXT", &cfg.I18n.ZhHans.BreadcrumbHomeText, ""},
		{"", "I18N_ZH_HANT_SITE_NAME", &cfg.I18n.ZhHant.SiteName, ""},
		{"", "I18N_ZH_HANT_BREADCRUMB_HOME_TEXT", &cfg.I18n.ZhHant.BreadcrumbHomeText, ""},
		{"", "CACHE_BACKEND", &cfg.Cache.Backend, ""},
		{"", "CACHE_TTL", &cfg.Cache.TTL, ""},
		{"", "CACHE_SCAN_INTERVAL", &cfg.Cache.ScanInterval, ""},
	} {
		if set[field.name] {
			*field.dst = field.cli
		} else if value, ok := env("DRIVEBROWSER_" + field.env); ok {
			*field.dst = value
		}
	}
	if set["strict-csp"] {
		cfg.Server.StrictCSP = cli.Server.StrictCSP
	} else if value, ok := env("DRIVEBROWSER_STRICT_CSP"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_STRICT_CSP must be a boolean")
		}
		cfg.Server.StrictCSP = parsed
	}
	if set["download-domain"] {
		cfg.Server.DownloadDomains = cli.Server.DownloadDomains
	} else if value, ok := env("DRIVEBROWSER_DOWNLOAD_DOMAINS"); ok {
		domains, valid := parseCommaList(value)
		if !valid {
			return Config{}, errors.New("DRIVEBROWSER_DOWNLOAD_DOMAINS must be a comma-separated list of nonempty domains")
		}
		cfg.Server.DownloadDomains = domains
	}
	for _, field := range []struct {
		name string
		env  string
		dst  *[]string
		cli  []string
	}{
		{"mask", "DRIVEBROWSER_MASK", &cfg.Rules.Mask, cli.Rules.Mask},
		{"disallow", "DRIVEBROWSER_DISALLOW", &cfg.Rules.Disallow, cli.Rules.Disallow},
	} {
		if set[field.name] {
			*field.dst = field.cli
		} else if value, ok := env(field.env); ok {
			rules, valid := parseRules(value)
			if !valid {
				return Config{}, fmt.Errorf("%s must be a JSON string array", field.env)
			}
			*field.dst = rules
		}
	}
	for _, field := range []struct {
		env string
		dst *bool
	}{
		{"DRIVEBROWSER_UI_FILELIST_HEIGHT_FIXED", &cfg.UI.FilelistHeightFixed},
		{"DRIVEBROWSER_UI_FILELIST_SIZE_UNIT_SI", &cfg.UI.FilelistSizeUnitSI},
		{"DRIVEBROWSER_UI_FOOTER_SHOW_DEBUG_INFO", &cfg.UI.FooterShowDebugInfo},
	} {
		if value, ok := env(field.env); ok {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be a boolean", field.env)
			}
			*field.dst = parsed
		}
	}
	if value, ok := env("DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION"); ok {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION must be an integer")
		}
		cfg.UI.FilelistSizePrecision = parsed
	}
	if value, ok := env("DRIVEBROWSER_CACHE_SCAN_CONCURRENCY"); ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_CACHE_SCAN_CONCURRENCY must be an integer")
		}
		cfg.Cache.ScanConcurrency = parsed
	}
	cfg.Cache.Backend = strings.ToLower(strings.TrimSpace(cfg.Cache.Backend))
	cfg.Cache.TTL = strings.TrimSpace(cfg.Cache.TTL)
	cfg.Cache.ScanInterval = strings.TrimSpace(cfg.Cache.ScanInterval)
	cfg.UI.FooterABTestHintText = strings.TrimSpace(cfg.UI.FooterABTestHintText)
	cfg.UI.FilelistSizeMaxUnit = strings.ToUpper(strings.TrimSpace(cfg.UI.FilelistSizeMaxUnit))
	for _, locale := range []*I18nLocaleConfig{&cfg.I18n.EN, &cfg.I18n.ZhHans, &cfg.I18n.ZhHant} {
		locale.SiteName = strings.TrimSpace(locale.SiteName)
		locale.BreadcrumbHomeText = strings.TrimSpace(locale.BreadcrumbHomeText)
	}
	decodedSeparator, err := decodeUnicodeEscapes(cfg.UI.TitleSeparator)
	if err != nil {
		return Config{}, err
	}
	cfg.UI.TitleSeparator = decodedSeparator
	normalizedDomains, err := normalizeDownloadDomains(cfg.Server.DownloadDomains)
	if err != nil {
		return Config{}, err
	}
	cfg.Server.DownloadDomains = normalizedDomains
	return cfg, cfg.validate()
}

func parseCommaList(value string) ([]string, bool) {
	if strings.TrimSpace(value) == "" {
		return nil, true
	}
	parts := strings.Split(value, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			return nil, false
		}
		items = append(items, trimmed)
	}
	return items, true
}

// ParseDownloadDomain validates and normalizes a download domain entry.
// Accepted formats are host[:port] or http(s)://host[:port].
func ParseDownloadDomain(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	scheme := ""
	host := value
	if s, rest, hasScheme := strings.Cut(value, "://"); hasScheme {
		s = strings.ToLower(s)
		if s != "http" && s != "https" {
			return "", false
		}
		scheme = s
		host = rest
	}
	if !validHost(host) {
		return "", false
	}
	host = strings.ToLower(host)
	if scheme != "" {
		return scheme + "://" + host, true
	}
	return host, true
}

func validHost(host string) bool {
	if host == "" || strings.ContainsAny(host, " \t\r\n@/?#\\<>") {
		return false
	}
	parsed, err := url.Parse("http://" + host)
	if err != nil || parsed.Hostname() == "" || strings.HasSuffix(host, ":") || parsed.Host != host {
		return false
	}
	if strings.HasPrefix(host, "[") {
		address, err := netip.ParseAddr(parsed.Hostname())
		if err != nil || !address.Is6() {
			return false
		}
	} else if strings.ContainsAny(parsed.Hostname(), ":[]") {
		return false
	}
	return true
}

func normalizeDownloadDomains(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		normalized, ok := ParseDownloadDomain(item)
		if !ok {
			return nil, fmt.Errorf("Invalid download domain in server.download_domains at position %d", i+1)
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out, nil
}

func decodeUnicodeEscapes(value string) (string, error) {
	if !strings.Contains(value, `\u`) {
		return value, nil
	}
	var out strings.Builder
	out.Grow(len(value))
	for i := 0; i < len(value); {
		if i+1 < len(value) && value[i] == '\\' && value[i+1] == 'u' {
			if i+6 > len(value) {
				return "", errors.New("ui.title_separator contains an invalid \\uXXXX escape")
			}
			code, err := strconv.ParseUint(value[i+2:i+6], 16, 32)
			if err != nil || !utf8.ValidRune(rune(code)) {
				return "", errors.New("ui.title_separator contains an invalid \\uXXXX escape")
			}
			out.WriteRune(rune(code))
			i += 6
			continue
		}
		out.WriteByte(value[i])
		i++
	}
	return out.String(), nil
}

func appendRule(rules *[]string) func(string) error {
	return func(value string) error {
		if value != "" {
			*rules = append(*rules, value)
		}
		return nil
	}
}

func parseRules(value string) ([]string, bool) {
	if value == "" {
		return nil, true
	}
	// JSON null silently decodes into a Go string's zero value.
	var elements []*string
	if err := json.Unmarshal([]byte(value), &elements); err != nil || elements == nil {
		return nil, false
	}
	rules := make([]string, 0, len(elements))
	for _, element := range elements {
		if element == nil {
			return nil, false
		}
		rules = append(rules, *element)
	}
	return rules, true
}

func resolveRelativeToTOML(tomlPath, fieldName string, target *string) error {
	if *target == "" || filepath.IsAbs(*target) {
		return nil
	}
	absolutePath, err := filepath.Abs(filepath.Join(filepath.Dir(tomlPath), *target))
	if err != nil {
		return fmt.Errorf("Could not resolve %s relative to the TOML configuration", fieldName)
	}
	*target = absolutePath
	return nil
}

func readTOML(path string, explicit bool, cfg *Config) error {
	file, err := os.Open(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("Could not open the selected TOML configuration file")
	}
	defer file.Close()
	// Decoder errors can quote sources containing inline credentials.
	if err := toml.NewDecoder(file).DisallowUnknownFields().Decode(cfg); err != nil {
		return errors.New("Invalid TOML configuration: check syntax, field names, and value types")
	}
	for _, rel := range []struct {
		name string
		dst  *string
	}{
		{"google.service_account_file", &cfg.Google.ServiceAccountFile},
		{"server.public_directory", &cfg.Server.PublicDirectory},
		{"ui.footer_custom_html_file", &cfg.UI.FooterCustomHTMLFile},
	} {
		if err := resolveRelativeToTOML(path, rel.name, rel.dst); err != nil {
			return err
		}
	}
	return nil
}

func (cfg Config) validate() error {
	switch {
	case (cfg.Google.ServiceAccountFile == "") == (cfg.Google.ServiceAccountBase64 == ""):
		return errors.New("Exactly one of google.service_account_file and google.service_account_base64 is required")
	case cfg.Google.RootFolderID == "":
		return errors.New("google.root_folder_id is required")
	case cfg.Server.Listen == "":
		return errors.New("server.listen must be nonempty")
	case cfg.Google.NativeExport != ExportOffice && cfg.Google.NativeExport != ExportDisabled:
		return errors.New("google.native_export must be office or disabled")
	case strings.TrimSpace(cfg.UI.SiteName) == "":
		return errors.New("ui.site_name must be nonempty")
	case cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitG && cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitT && cfg.UI.FilelistSizeMaxUnit != SizeMaxUnitP:
		return errors.New("ui.filelist_size_max_unit must be G, T, or P")
	case cfg.UI.FilelistSizePrecision < 0 || cfg.UI.FilelistSizePrecision > 2:
		return errors.New("ui.filelist_size_precision must be 0, 1, or 2")
	case cfg.UI.TitleHomeMode != HomeTitleSite && cfg.UI.TitleHomeMode != HomeTitleRoot && cfg.UI.TitleHomeMode != HomeTitleRootAndSite:
		return errors.New("ui.title_home_mode must be default, site_name, or root")
	case strings.TrimSpace(cfg.UI.TitleSeparator) == "":
		return errors.New("ui.title_separator must be nonempty")
	case cfg.UI.BreadcrumbHomeMode != BreadcrumbRootCustom && cfg.UI.BreadcrumbHomeMode != BreadcrumbRootSite && cfg.UI.BreadcrumbHomeMode != BreadcrumbRootFolder:
		return errors.New("ui.breadcrumb_home_mode must be custom, site, or root")
	case cfg.UI.BreadcrumbHomeMode == BreadcrumbRootCustom && strings.TrimSpace(cfg.UI.BreadcrumbHomeText) == "":
		return errors.New("ui.breadcrumb_home_text must be nonempty when ui.breadcrumb_home_mode is custom")
	case cfg.UI.FooterCustomHTML != "" && cfg.UI.FooterCustomHTMLFile != "":
		return errors.New("ui.footer_custom_html and ui.footer_custom_html_file are mutually exclusive")
	case cfg.Cache.Backend != CacheBackendMemory && cfg.Cache.Backend != CacheBackendNone:
		return errors.New("cache.backend must be memory or none")
	case cfg.Cache.ScanConcurrency < 1 || cfg.Cache.ScanConcurrency > 64:
		return errors.New("cache.scan_concurrency must be between 1 and 64")
	}
	if _, err := cfg.Cache.TTLDuration(); err != nil {
		return err
	}
	if _, err := cfg.Cache.ScanIntervalDuration(); err != nil {
		return err
	}
	for _, ruleList := range []struct {
		name  string
		rules []string
	}{{"rules.mask", cfg.Rules.Mask}, {"rules.disallow", cfg.Rules.Disallow}} {
		for i, rule := range ruleList.rules {
			if rule == "" || !doublestar.ValidatePattern(rule) {
				return fmt.Errorf("Invalid glob in %s at position %d", ruleList.name, i+1)
			}
		}
	}
	return nil
}

func (cfg Config) Credentials() ([]byte, error) {
	if cfg.Google.ServiceAccountFile != "" {
		data, err := os.ReadFile(cfg.Google.ServiceAccountFile)
		if err != nil {
			return nil, errors.New("Could not read the Service Account credentials file")
		}
		return data, nil
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding.Strict(), base64.RawStdEncoding.Strict()} {
		if data, err := encoding.DecodeString(cfg.Google.ServiceAccountBase64); err == nil {
			return data, nil
		}
	}
	return nil, errors.New("Invalid Base64 Service Account credentials")
}

func (cfg Config) FooterCustomHTML() (string, error) {
	if cfg.UI.FooterCustomHTMLFile != "" {
		data, err := os.ReadFile(cfg.UI.FooterCustomHTMLFile)
		if err != nil {
			return "", errors.New("Could not read the custom footer HTML file")
		}
		return string(data), nil
	}
	return cfg.UI.FooterCustomHTML, nil
}
