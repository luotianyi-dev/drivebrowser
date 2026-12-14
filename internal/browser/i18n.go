package browser

import (
	"bytes"
	"embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

const (
	LangZhHans = "zh-Hans"
	LangZhHant = "zh-Hant"
	LangEN     = "en"

	defaultLang = LangZhHans
	langCookie  = "drivebrowser_lang"
)

//go:embed locales/*.json
var localeFiles embed.FS

type LocaleOverrides struct {
	SiteName           string
	BreadcrumbHomeText string
}

type I18nOverrides struct {
	EN     LocaleOverrides
	ZhHans LocaleOverrides
	ZhHant LocaleOverrides
}

func (o I18nOverrides) forLang(lang string) LocaleOverrides {
	switch lang {
	case LangEN:
		return o.EN
	case LangZhHant:
		return o.ZhHant
	default:
		return o.ZhHans
	}
}

type languageOption struct {
	Code     string
	Label    string
	Selected bool
}

var supportedLanguages = []struct {
	code  string
	label string
}{
	{LangZhHans, "简体中文"},
	{LangZhHant, "繁體中文"},
	{LangEN, "English"},
}

type errorMessages struct {
	MethodNotAllowed    string `json:"method_not_allowed"`
	NotFound            string `json:"not_found"`
	Conflict            string `json:"conflict"`
	ResolveFailed       string `json:"resolve_failed"`
	NotAcceptable       string `json:"not_acceptable"`
	InvalidHost         string `json:"invalid_host"`
	ListFailed          string `json:"list_failed"`
	RenderFailed        string `json:"render_failed"`
	RangeNotSatisfiable string `json:"range_not_satisfiable"`
	DownloadFailed      string `json:"download_failed"`
	ExportFailed        string `json:"export_failed"`
}

type messages struct {
	LanguageLabel       string            `json:"language_label"`
	BreadcrumbLabel     string            `json:"breadcrumb_label"`
	BreadcrumbHome      string            `json:"breadcrumb_home"`
	SearchPlaceholder   string            `json:"search_placeholder"`
	DownloadServerLabel string            `json:"download_server_label"`
	FolderContentsLabel string            `json:"folder_contents_label"`
	ColumnName          string            `json:"column_name"`
	ColumnSize          string            `json:"column_size"`
	FolderPrefix        string            `json:"folder_prefix"`
	NoSearchResults     string            `json:"no_search_results"`
	EmptyFolder         string            `json:"empty_folder"`
	ChecksumsLabel      string            `json:"checksums_label"`
	Copy                string            `json:"copy"`
	Copied              string            `json:"copied"`
	CopyFailed          string            `json:"copy_failed"`
	BackToRoot          string            `json:"back_to_root"`
	FooterCommit        string            `json:"footer_commit"`
	FooterBuilt         string            `json:"footer_built"`
	HTTPStatus          map[string]string `json:"http_status"`
	Errors              errorMessages     `json:"errors"`
}

func (m messages) statusText(status int) string {
	if text, ok := m.HTTPStatus[strconv.Itoa(status)]; ok && text != "" {
		return text
	}
	return http.StatusText(status)
}

var catalogs = map[string]messages{
	LangEN:     loadCatalog("en.json"),
	LangZhHans: loadCatalog("zh-Hans.json"),
	LangZhHant: loadCatalog("zh-Hant.json"),
}

func loadCatalog(name string) messages {
	data, err := localeFiles.ReadFile("locales/" + name)
	if err != nil {
		panic(err)
	}
	var m messages
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		panic(err)
	}
	return m
}

func normalizeLanguageTag(tag string) string {
	cleaned := strings.ToLower(strings.TrimSpace(tag))
	if cleaned == "" {
		return ""
	}
	cleaned = strings.ReplaceAll(cleaned, "_", "-")
	switch cleaned {
	case "en":
		return LangEN
	case "zh-hans":
		return LangZhHans
	case "zh-hant":
		return LangZhHant
	}
	return ""
}

func matchAcceptLanguageTag(tag string) string {
	cleaned := strings.ToLower(strings.TrimSpace(tag))
	if cleaned == "" {
		return ""
	}
	cleaned = strings.ReplaceAll(cleaned, "_", "-")
	if cleaned == "*" {
		return defaultLang
	}
	if cleaned == "en" || strings.HasPrefix(cleaned, "en-") {
		return LangEN
	}
	if cleaned == "zh" || strings.HasPrefix(cleaned, "zh-") {
		parts := strings.Split(cleaned, "-")
		for _, part := range parts[1:] {
			switch part {
			case "hant", "tw", "hk", "mo":
				return LangZhHant
			case "hans", "cn", "sg":
				return LangZhHans
			}
		}
		return LangZhHans
	}
	return ""
}

func negotiateLanguage(r *http.Request) string {
	if cookie, err := r.Cookie(langCookie); err == nil {
		if lang := normalizeLanguageTag(cookie.Value); lang != "" {
			return lang
		}
	}
	values := r.Header.Values("Accept-Language")
	if len(values) == 0 {
		return defaultLang
	}
	bestLang := ""
	bestQuality := 0
	for _, line := range values {
		for raw := range headerParts(line, ',') {
			part := strings.TrimSpace(raw)
			if part == "" {
				continue
			}
			tagPart, paramPart, hasParams := strings.Cut(part, ";")
			quality := 1000
			if hasParams {
				for param := range headerParts(paramPart, ';') {
					key, val, ok := strings.Cut(param, "=")
					if strings.EqualFold(strings.TrimSpace(key), "q") {
						if !ok {
							quality = -1
						} else {
							quality = parseQuality(strings.TrimSpace(val))
						}
						break
					}
				}
			}
			if quality <= 0 {
				continue
			}
			matched := matchAcceptLanguageTag(tagPart)
			if matched != "" && quality > bestQuality {
				bestQuality = quality
				bestLang = matched
			}
		}
	}
	if bestLang != "" {
		return bestLang
	}
	return defaultLang
}

func languageOptions(current string) []languageOption {
	options := make([]languageOption, len(supportedLanguages))
	for i, lang := range supportedLanguages {
		options[i] = languageOption{
			Code:     lang.code,
			Label:    lang.label,
			Selected: lang.code == current,
		}
	}
	return options
}
