package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/pelletier/go-toml/v2"
)

const (
	ExportOffice   = "office"
	ExportDisabled = "disabled"

	SizeUnitIEC          = "iec"
	SizeUnitSI           = "si"
	SizeMaxUnitG         = "G"
	SizeMaxUnitT         = "T"
	SizeMaxUnitP         = "P"
	HomeTitleSite        = "site"
	HomeTitleRoot        = "root"
	HomeTitleRootAndSite = "root_and_site"
	BreadcrumbRootCustom = "custom"
	BreadcrumbRootSite   = "site"
	BreadcrumbRootFolder = "root"
)

type FooterConfig struct {
	ShowDebug          bool   `toml:"show_debug"`
	CustomHTML         string `toml:"custom_html"`
	ABVersion          string `toml:"-"`
	AllowUnsafeScripts bool   `toml:"-"`
}

type UIConfig struct {
	SizeUnit           string `toml:"size_unit"`
	SizeMaxUnit        string `toml:"size_max_unit"`
	SizePrecision      int    `toml:"size_precision"`
	HomeTitleMode      string `toml:"home_title_mode"`
	TitleSeparator     string `toml:"title_separator"`
	BreadcrumbRootMode string `toml:"breadcrumb_root_mode"`
	BreadcrumbRootText string `toml:"breadcrumb_root_text"`
	FixedRowHeight     bool   `toml:"fixed_row_height"`
}

type PublicConfig struct {
	Dir string `toml:"dir"`
}

type Config struct {
	ServiceAccountFile   string       `toml:"service_account_file"`
	ServiceAccountBase64 string       `toml:"service_account_base64"`
	RootFolderID         string       `toml:"root_folder_id"`
	ImpersonateUser      string       `toml:"impersonate_user"`
	Listen               string       `toml:"listen"`
	Mask                 []string     `toml:"mask"`
	Disallow             []string     `toml:"disallow"`
	GoogleExport         string       `toml:"google_export"`
	SiteName             string       `toml:"site_name"`
	Footer               FooterConfig `toml:"footer"`
	UI                   UIConfig     `toml:"ui"`
	Public               PublicConfig `toml:"public"`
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
	flags.StringVar(&cli.ServiceAccountFile, "service-account-file", "", "path to the Service Account JSON file")
	flags.StringVar(&cli.RootFolderID, "root-folder-id", "", "Google Drive root folder ID")
	flags.StringVar(&cli.ImpersonateUser, "impersonate-user", "", "Google Workspace user email to impersonate")
	flags.StringVar(&cli.Listen, "listen", "", "address to listen on (default 127.0.0.1:8080)")
	flags.StringVar(&cli.GoogleExport, "google-export", "", "native document export mode: office or disabled (default office)")
	flags.Func("mask", "hide a root-relative glob (repeatable, empty to clear)", appendRule(&cli.Mask))
	flags.Func("disallow", "prohibit a root-relative glob (repeatable, empty to clear)", appendRule(&cli.Disallow))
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
		Listen:       "127.0.0.1:8080",
		GoogleExport: ExportOffice,
		SiteName:     "drivebrowser",
		UI: UIConfig{
			SizeUnit:           SizeUnitIEC,
			SizeMaxUnit:        SizeMaxUnitT,
			SizePrecision:      2,
			HomeTitleMode:      HomeTitleRootAndSite,
			TitleSeparator:     "·",
			BreadcrumbRootMode: BreadcrumbRootCustom,
			BreadcrumbRootText: "Home",
			FixedRowHeight:     true,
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
		{"service-account-file", "SERVICE_ACCOUNT_FILE", &cfg.ServiceAccountFile, cli.ServiceAccountFile},
		{"", "SERVICE_ACCOUNT_BASE64", &cfg.ServiceAccountBase64, ""},
		{"root-folder-id", "ROOT_FOLDER_ID", &cfg.RootFolderID, cli.RootFolderID},
		{"impersonate-user", "IMPERSONATE_USER", &cfg.ImpersonateUser, cli.ImpersonateUser},
		{"listen", "LISTEN", &cfg.Listen, cli.Listen},
		{"google-export", "GOOGLE_EXPORT", &cfg.GoogleExport, cli.GoogleExport},
		{"", "SITE_NAME", &cfg.SiteName, ""},
		{"", "FOOTER_CUSTOM_HTML", &cfg.Footer.CustomHTML, ""},
		{"", "UI_SIZE_UNIT", &cfg.UI.SizeUnit, ""},
		{"", "UI_SIZE_MAX_UNIT", &cfg.UI.SizeMaxUnit, ""},
		{"", "UI_HOME_TITLE_MODE", &cfg.UI.HomeTitleMode, ""},
		{"", "UI_TITLE_SEPARATOR", &cfg.UI.TitleSeparator, ""},
		{"", "UI_BREADCRUMB_ROOT_MODE", &cfg.UI.BreadcrumbRootMode, ""},
		{"", "UI_BREADCRUMB_ROOT_TEXT", &cfg.UI.BreadcrumbRootText, ""},
		{"", "PUBLIC_DIR", &cfg.Public.Dir, ""},
	} {
		if set[field.name] {
			*field.dst = field.cli
		} else if value, ok := env("DRIVEBROWSER_" + field.env); ok {
			*field.dst = value
		}
	}
	for _, field := range []struct {
		name string
		env  string
		dst  *[]string
		cli  []string
	}{
		{"mask", "DRIVEBROWSER_MASK", &cfg.Mask, cli.Mask},
		{"disallow", "DRIVEBROWSER_DISALLOW", &cfg.Disallow, cli.Disallow},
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
	if value, ok := env("DRIVEBROWSER_FOOTER_SHOW_DEBUG"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_FOOTER_SHOW_DEBUG must be a boolean")
		}
		cfg.Footer.ShowDebug = parsed
	}
	if value, ok := env("DRIVEBROWSER_AB_VERSION"); ok {
		cfg.Footer.ABVersion = strings.TrimSpace(value)
	}
	if value, ok := env("DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS must be a boolean")
		}
		cfg.Footer.AllowUnsafeScripts = parsed
	}
	if value, ok := env("DRIVEBROWSER_UI_SIZE_PRECISION"); ok {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_UI_SIZE_PRECISION must be an integer")
		}
		cfg.UI.SizePrecision = parsed
	}
	if value, ok := env("DRIVEBROWSER_UI_FIXED_ROW_HEIGHT"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, errors.New("DRIVEBROWSER_UI_FIXED_ROW_HEIGHT must be a boolean")
		}
		cfg.UI.FixedRowHeight = parsed
	}
	cfg.UI.SizeMaxUnit = strings.ToUpper(strings.TrimSpace(cfg.UI.SizeMaxUnit))
	decodedSeparator, err := decodeUnicodeEscapes(cfg.UI.TitleSeparator)
	if err != nil {
		return Config{}, err
	}
	cfg.UI.TitleSeparator = decodedSeparator
	return cfg, cfg.validate()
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
	if cfg.ServiceAccountFile != "" && !filepath.IsAbs(cfg.ServiceAccountFile) {
		absolutePath, err := filepath.Abs(filepath.Join(filepath.Dir(path), cfg.ServiceAccountFile))
		if err != nil {
			return errors.New("Could not resolve service_account_file relative to the TOML configuration")
		}
		cfg.ServiceAccountFile = absolutePath
	}
	if cfg.Public.Dir != "" && !filepath.IsAbs(cfg.Public.Dir) {
		absolutePath, err := filepath.Abs(filepath.Join(filepath.Dir(path), cfg.Public.Dir))
		if err != nil {
			return errors.New("Could not resolve public.dir relative to the TOML configuration")
		}
		cfg.Public.Dir = absolutePath
	}
	return nil
}

func (cfg Config) validate() error {
	switch {
	case (cfg.ServiceAccountFile == "") == (cfg.ServiceAccountBase64 == ""):
		return errors.New("Exactly one of service_account_file and service_account_base64 is required")
	case cfg.RootFolderID == "":
		return errors.New("root_folder_id is required")
	case cfg.Listen == "":
		return errors.New("listen must be nonempty")
	case cfg.GoogleExport != ExportOffice && cfg.GoogleExport != ExportDisabled:
		return errors.New("google_export must be office or disabled")
	case strings.TrimSpace(cfg.SiteName) == "":
		return errors.New("site_name must be nonempty")
	case cfg.UI.SizeUnit != SizeUnitIEC && cfg.UI.SizeUnit != SizeUnitSI:
		return errors.New("ui.size_unit must be iec or si")
	case cfg.UI.SizeMaxUnit != SizeMaxUnitG && cfg.UI.SizeMaxUnit != SizeMaxUnitT && cfg.UI.SizeMaxUnit != SizeMaxUnitP:
		return errors.New("ui.size_max_unit must be G, T, or P")
	case cfg.UI.SizePrecision < 0 || cfg.UI.SizePrecision > 2:
		return errors.New("ui.size_precision must be 0, 1, or 2")
	case cfg.UI.HomeTitleMode != HomeTitleSite && cfg.UI.HomeTitleMode != HomeTitleRoot && cfg.UI.HomeTitleMode != HomeTitleRootAndSite:
		return errors.New("ui.home_title_mode must be site, root, or root_and_site")
	case strings.TrimSpace(cfg.UI.TitleSeparator) == "":
		return errors.New("ui.title_separator must be nonempty")
	case cfg.UI.BreadcrumbRootMode != BreadcrumbRootCustom && cfg.UI.BreadcrumbRootMode != BreadcrumbRootSite && cfg.UI.BreadcrumbRootMode != BreadcrumbRootFolder:
		return errors.New("ui.breadcrumb_root_mode must be custom, site, or root")
	case cfg.UI.BreadcrumbRootMode == BreadcrumbRootCustom && strings.TrimSpace(cfg.UI.BreadcrumbRootText) == "":
		return errors.New("ui.breadcrumb_root_text must be nonempty when breadcrumb_root_mode is custom")
	}
	for _, ruleList := range []struct {
		name  string
		rules []string
	}{{"mask", cfg.Mask}, {"disallow", cfg.Disallow}} {
		for i, rule := range ruleList.rules {
			if rule == "" || !doublestar.ValidatePattern(rule) {
				return fmt.Errorf("Invalid glob in %s at position %d", ruleList.name, i+1)
			}
		}
	}
	return nil
}

func (cfg Config) Credentials() ([]byte, error) {
	if cfg.ServiceAccountFile != "" {
		data, err := os.ReadFile(cfg.ServiceAccountFile)
		if err != nil {
			return nil, errors.New("Could not read the Service Account credentials file")
		}
		return data, nil
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding.Strict(), base64.RawStdEncoding.Strict()} {
		if data, err := encoding.DecodeString(cfg.ServiceAccountBase64); err == nil {
			return data, nil
		}
	}
	return nil, errors.New("Invalid Base64 Service Account credentials")
}
