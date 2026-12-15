package browser

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"drivebrowser/internal/cache"
	"drivebrowser/internal/gdrive"
	"google.golang.org/api/googleapi"
)

const (
	schemaPath             = "/schema/fs-content"
	metadataWaitLimit      = 2 * time.Second
	jsonNegotiationMessage = "Media type application/json is not supported. Use Accept: " + listingType + " for JSON directory listings."

	strictCSP        = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'"
	unsafeScriptsCSP = "default-src 'self' https: http:; style-src 'self' 'unsafe-inline' https: http:; script-src 'self' 'unsafe-inline' https: http:; img-src 'self' data: https: http:; connect-src 'self' https: http:; base-uri 'none'; frame-ancestors 'none'"
)

//go:embed assets/*
var assets embed.FS

var pages = template.Must(template.New("pages").ParseFS(assets, "assets/*.html"))

var (
	stylesheet       = readAsset("style.css")
	langJS           = readAsset("lang.js")
	searchJS         = readAsset("search.js")
	sortJS           = readAsset("sort.js")
	checksumJS       = readAsset("checksum.js")
	downloadDomainJS = readAsset("download-domain.js")
	faviconSVG       = readAsset("favicon.svg")
	schema           = readAsset("fs-content.schema.json")
)

func readAsset(name string) []byte {
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		panic(err)
	}
	return data
}

type Footer struct {
	Version    string
	Commit     string
	ShowCommit bool
	BuildTime  string
	GoVersion  string
	ShowDebug  bool
	ABVersion  string
	CustomHTML template.HTML
}

func (f Footer) HasContent() bool {
	return f.Version != "" || f.ABVersion != "" || f.HasCustomHTML()
}

func (f Footer) HasCustomHTML() bool {
	return strings.TrimSpace(string(f.CustomHTML)) != ""
}

type UI struct {
	SizeUnit           string
	SizeMaxUnit        string
	SizePrecision      int
	HomeTitleMode      string
	TitleSeparator     string
	BreadcrumbRootMode string
	BreadcrumbRootText string
	FixedRowHeight     bool
}

func DefaultUI() UI {
	return UI{
		SizeUnit:           "iec",
		SizeMaxUnit:        "T",
		SizePrecision:      2,
		HomeTitleMode:      "default",
		TitleSeparator:     "·",
		BreadcrumbRootMode: "custom",
		BreadcrumbRootText: "首页",
		FixedRowHeight:     true,
	}
}

type Handler struct {
	drive           Drive
	siteName        string
	mask            []string
	disallow        []string
	officeExport    bool
	footer          Footer
	ui              UI
	publicDir       string
	strictCSP       bool
	downloadDomains []string
	i18n            I18nOverrides
}

func New(drive Drive, siteName string, mask, disallow []string, officeExport bool, footer Footer) *Handler {
	return &Handler{drive: drive, siteName: siteName, mask: mask, disallow: disallow, officeExport: officeExport, footer: footer, ui: DefaultUI(), strictCSP: true}
}

func (h *Handler) WithUI(ui UI) *Handler {
	defaults := DefaultUI()
	if strings.TrimSpace(ui.SizeUnit) == "" {
		ui.SizeUnit = defaults.SizeUnit
	}
	if strings.TrimSpace(ui.SizeMaxUnit) == "" {
		ui.SizeMaxUnit = defaults.SizeMaxUnit
	} else {
		ui.SizeMaxUnit = strings.ToUpper(strings.TrimSpace(ui.SizeMaxUnit))
	}
	if ui.SizePrecision < 0 || ui.SizePrecision > 2 {
		ui.SizePrecision = defaults.SizePrecision
	}
	if strings.TrimSpace(ui.HomeTitleMode) == "" {
		ui.HomeTitleMode = defaults.HomeTitleMode
	}
	if strings.TrimSpace(ui.TitleSeparator) == "" {
		ui.TitleSeparator = defaults.TitleSeparator
	}
	if strings.TrimSpace(ui.BreadcrumbRootMode) == "" {
		ui.BreadcrumbRootMode = defaults.BreadcrumbRootMode
	}
	if strings.TrimSpace(ui.BreadcrumbRootText) == "" {
		ui.BreadcrumbRootText = defaults.BreadcrumbRootText
	}
	h.ui = ui
	return h
}

func (h *Handler) WithPublicDir(dir string) *Handler {
	h.publicDir = strings.TrimSpace(dir)
	return h
}

func (h *Handler) WithStrictCSP(strict bool) *Handler {
	h.strictCSP = strict
	return h
}

func (h *Handler) WithDownloadDomains(domains []string) *Handler {
	h.downloadDomains = normalizeConfiguredDomains(domains)
	return h
}

func (h *Handler) WithI18n(overrides I18nOverrides) *Handler {
	h.i18n = overrides
	return h
}

func (h *Handler) siteNameFor(lang string) string {
	if override := strings.TrimSpace(h.i18n.forLang(lang).SiteName); override != "" {
		return override
	}
	return h.siteName
}

func (h *Handler) breadcrumbHomeFor(lang string, msg messages) string {
	if override := strings.TrimSpace(h.i18n.forLang(lang).BreadcrumbHomeText); override != "" {
		return override
	}
	fallback := strings.TrimSpace(h.ui.BreadcrumbRootText)
	if fallback == "" || fallback == "首页" {
		return msg.BreadcrumbHome
	}
	return fallback
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	csp := strictCSP
	if !h.strictCSP {
		csp = unsafeScriptsCSP
	}
	w.Header().Set("Content-Security-Policy", csp)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		h.writeError(w, r, http.StatusMethodNotAllowed, func(m messages) string { return m.Errors.MethodNotAllowed })
		return
	}

	path := r.URL.EscapedPath()
	switch path {
	case "/", browsePrefix:
		redirect(w, r, browsePrefix+"/")
		return
	case schemaPath:
		writeBytes(w, r, http.StatusOK, "application/schema+json", schema)
		return
	case "/assets/style.css":
		writeBytes(w, r, http.StatusOK, "text/css; charset=utf-8", stylesheet)
		return
	case "/assets/lang.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", langJS)
		return
	case "/assets/search.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", searchJS)
		return
	case "/assets/sort.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", sortJS)
		return
	case "/assets/checksum.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", checksumJS)
		return
	case "/assets/download-domain.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", downloadDomainJS)
		return
	case "/assets/favicon.svg":
		writeBytes(w, r, http.StatusOK, "image/svg+xml; charset=utf-8", faviconSVG)
		return
	}
	if !strings.HasPrefix(path, browsePrefix+"/") {
		if h.servePublicFile(w, r, path) {
			return
		}
		h.writeError(w, r, http.StatusNotFound, func(m messages) string { return m.Errors.NotFound })
		return
	}
	names, err := parseNames(path)
	if err != nil {
		h.writeError(w, r, http.StatusNotFound, func(m messages) string { return m.Errors.NotFound })
		return
	}
	resolved, err := h.resolve(r.Context(), names)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			h.writeError(w, r, http.StatusNotFound, func(m messages) string { return m.Errors.NotFound })
		case errors.Is(err, errConflict):
			h.writeError(w, r, http.StatusConflict, func(m messages) string { return m.Errors.Conflict })
		default:
			h.writeError(w, r, http.StatusBadGateway, func(m messages) string { return m.Errors.ResolveFailed })
		}
		return
	}
	folder := resolved.kind.kind == "folder"
	if folder {
		w.Header().Set("Vary", "Accept")
	}
	if folder != strings.HasSuffix(path, "/") {
		redirect(w, r, browseURL(names, folder))
		return
	}
	if folder {
		h.serveDirectory(w, r, resolved.item, names)
		return
	}
	h.serveDownload(w, r, resolved)
}

func redirect(w http.ResponseWriter, r *http.Request, path string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		path += "?" + r.URL.RawQuery
	}
	w.Header().Set("Location", path)
	w.WriteHeader(http.StatusTemporaryRedirect)
}

type listing struct {
	Schema  string  `json:"$schema"`
	Entries []entry `json:"entries"`
}

type breadcrumb struct {
	Name    string
	Href    string
	Current bool
}

type directoryPage struct {
	Lang            string
	Languages       []languageOption
	T               messages
	SiteName        string
	Title           string
	PageTitle       string
	Breadcrumbs     []breadcrumb
	Entries         []entry
	Checksums       []checksumBlock
	DownloadDomains []downloadDomainOption
	Footer          Footer
	FixedRowHeight  bool
	ui              UI
}

func formatPageTitle(title, siteName, separator string) string {
	sep := strings.TrimSpace(separator)
	if sep == "" {
		sep = "·"
	}
	return title + " " + sep + " " + siteName
}

func (p directoryPage) FormatSize(size *int64) string {
	return formatSize(size, p.ui.SizeUnit, p.ui.SizeMaxUnit, p.ui.SizePrecision)
}

func (h *Handler) serveDirectory(w http.ResponseWriter, r *http.Request, item gdrive.Item, names []string) {
	contentType := negotiate(r.Header.Values("Accept"))
	if contentType == "" {
		h.writeError(w, r, http.StatusNotAcceptable, func(m messages) string { return m.Errors.NotAcceptable })
		return
	}
	origin := requestOrigin(r)
	if origin == "" {
		h.writeError(w, r, http.StatusBadRequest, func(m messages) string { return m.Errors.InvalidHost })
		return
	}
	entries, err := h.entries(r.Context(), item.ID, names, origin)
	if err != nil {
		h.writeError(w, r, http.StatusBadGateway, func(m messages) string { return m.Errors.ListFailed })
		return
	}
	if contentType == listingType {
		schemaURL := origin + schemaPath
		w.Header().Set("Link", "<"+schemaURL+">; rel=\"describedby\"")
		w.Header().Set("Content-Type", listingType)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(listing{schemaURL, entries})
		}
		return
	}

	lang := negotiateLanguage(r)
	msg := catalogs[lang]
	siteName := h.siteNameFor(lang)
	w.Header().Set("Vary", "Accept, Accept-Language, Cookie")

	rootName := h.drive.Root().Name
	if rootName == "" {
		rootName = "Drive"
	}
	rootCrumb := h.breadcrumbHomeFor(lang, msg)
	switch h.ui.BreadcrumbRootMode {
	case "site":
		rootCrumb = siteName
	case "root":
		rootCrumb = rootName
	}
	breadcrumbs := []breadcrumb{{Name: rootCrumb, Href: browsePrefix + "/"}}
	for i, name := range names {
		breadcrumbs = append(breadcrumbs, breadcrumb{Name: name, Href: browseURL(names[:i+1], true)})
	}
	breadcrumbs[len(breadcrumbs)-1].Current = true
	var heading, pageTitle string
	if len(names) == 0 {
		switch h.ui.HomeTitleMode {
		case "site_name":
			heading = siteName
			pageTitle = siteName
		case "root":
			heading = rootName
			pageTitle = rootName
		default:
			heading = rootName
			pageTitle = formatPageTitle(rootName, siteName, h.ui.TitleSeparator)
		}
	} else {
		heading = names[len(names)-1]
		pageTitle = formatPageTitle(heading, siteName, h.ui.TitleSeparator)
	}

	downloadDomains, downloadPrefix := resolveDownloadDomains(h.downloadDomains, r, origin)
	if downloadPrefix != "" {
		for i := range entries {
			if entries[i].Type != "folder" {
				entries[i].DownloadHref = downloadPrefix + entries[i].Href
			}
		}
	}

	sortDefault(entries)
	checksums := h.loadChecksums(r.Context(), entries)
	var body bytes.Buffer
	page := directoryPage{lang, languageOptions(lang), msg, siteName, heading, pageTitle, breadcrumbs, entries, checksums, downloadDomains, h.footer, h.ui.FixedRowHeight, h.ui}
	if err := pages.ExecuteTemplate(&body, "directory.html", page); err != nil {
		slog.Error("Could not render the directory template")
		h.writeError(w, r, http.StatusInternalServerError, func(m messages) string { return m.Errors.RenderFailed })
		return
	}
	writeBytes(w, r, http.StatusOK, htmlType, body.Bytes())
}

func formatSize(size *int64, unitSystem, maxUnit string, precision int) string {
	if size == nil {
		return "—"
	}
	base := int64(1024)
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	if unitSystem == "si" {
		base = 1000
		units = []string{"KB", "MB", "GB", "TB", "PB"}
	}
	if *size < base {
		return fmt.Sprintf("%d B", *size)
	}
	maxIdx := 3
	switch strings.ToUpper(strings.TrimSpace(maxUnit)) {
	case "G":
		maxIdx = 2
	case "T":
		maxIdx = 3
	case "P":
		maxIdx = 4
	}
	if precision < 0 || precision > 2 {
		precision = 2
	}
	amount := float64(*size)
	for i := 0; i <= maxIdx; i++ {
		amount /= float64(base)
		if amount < float64(base) || i == maxIdx {
			return fmt.Sprintf("%.*f %s", precision, amount, units[i])
		}
	}
	return "—"
}

func (h *Handler) serveDownload(w http.ResponseWriter, r *http.Request, target resolvedPath) {
	item := target.item
	kind := target.kind
	cd, hasCache := h.drive.(cachedDrive)

	var refresh *cache.FileRefresh
	if hasCache {
		refresh = cd.StartFileRefresh(target.parentID, target.parentRelPath, item.ID)
	}

	name := item.Name
	var response *http.Response
	var err error
	if kind.format == "" {
		response, err = h.drive.Download(r.Context(), item.ID, r.Header.Get("Range"))
	} else {
		response, err = h.drive.Export(r.Context(), item.ID, kind.format)
		if !strings.HasSuffix(strings.ToLower(name), kind.extension) {
			name += kind.extension
		}
	}
	if err != nil {
		var apiErr *googleapi.Error
		if kind.format == "" && errors.As(err, &apiErr) && apiErr.Code == http.StatusRequestedRangeNotSatisfiable {
			copyHeaders(w.Header(), apiErr.Header, "Accept-Ranges", "Content-Range")
			h.writeError(w, r, http.StatusRequestedRangeNotSatisfiable, func(m messages) string { return m.Errors.RangeNotSatisfiable })
			return
		}
		if kind.format != "" {
			h.writeError(w, r, http.StatusBadGateway, func(m messages) string { return m.Errors.ExportFailed })
			return
		}
		h.writeError(w, r, http.StatusBadGateway, func(m messages) string { return m.Errors.DownloadFailed })
		return
	}
	defer response.Body.Close()

	var resolvedLength *int64
	if kind.format == "" && response.StatusCode == http.StatusOK &&
		response.Header.Get("Content-Length") == "" && response.Header.Get("Content-Encoding") == "" {
		if hasCache {
			res, completed := refresh.Wait(r.Context(), metadataWaitLimit)
			if r.Context().Err() != nil {
				return
			}
			if completed && res.Outcome == cache.RefreshOK &&
				res.Item.Size != nil && *res.Item.Size >= 0 &&
				matchesStreamRevision(response.Header, res.Item) {
				resolvedLength = res.Item.Size
			}
		} else if item.Size != nil && *item.Size >= 0 && matchesStreamRevision(response.Header, item) {
			resolvedLength = item.Size
		}
	}

	copyHeaders(w.Header(), response.Header, "Content-Type", "Content-Length", "Content-Encoding")
	if kind.format == "" {
		copyHeaders(w.Header(), response.Header, "Accept-Ranges", "Content-Range")
		if w.Header().Get("Accept-Ranges") == "" {
			w.Header().Set("Accept-Ranges", "bytes")
		}
		if resolvedLength != nil {
			w.Header().Set("Content-Length", strconv.FormatInt(*resolvedLength, 10))
		}
	}
	if w.Header().Get("Content-Type") == "" {
		contentType := kind.format
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.WriteHeader(response.StatusCode)
	if r.Method != http.MethodHead {
		if _, err := io.Copy(w, response.Body); err != nil && r.Context().Err() == nil {
			// Abort an incomplete stream so an unknown-length transfer cannot appear successful.
			panic(http.ErrAbortHandler)
		}
	}
}

func matchesStreamRevision(headers http.Header, item gdrive.Item) bool {
	if item.MD5Checksum != "" {
		if streamMD5 := extractGoogMD5(headers.Values("X-Goog-Hash")); streamMD5 != "" && !strings.EqualFold(streamMD5, item.MD5Checksum) {
			return false
		}
	}
	if raw := headers.Get("Last-Modified"); raw != "" && !item.ModifiedTime.IsZero() {
		if lm, err := http.ParseTime(raw); err == nil {
			if !item.ModifiedTime.UTC().Truncate(time.Second).Equal(lm.UTC().Truncate(time.Second)) {
				return false
			}
		}
	}
	return true
}

func extractGoogMD5(values []string) string {
	for _, line := range values {
		for part := range strings.SplitSeq(line, ",") {
			key, val, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "md5") {
				continue
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(val))
			if err != nil || len(decoded) == 0 {
				continue
			}
			return hex.EncodeToString(decoded)
		}
	}
	return ""
}

func copyHeaders(dst, src http.Header, names ...string) {
	for _, name := range names {
		if value := src.Get(name); value != "" {
			dst.Set(name, value)
		}
	}
}

type jsonErrorResponse struct {
	Message string `json:"message"`
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, status int, msgFn func(messages) string) {
	switch primaryAccept(r.Header.Values("Accept")) {
	case jsonMedia:
		w.Header().Set("Vary", "Accept")
		message := jsonNegotiationMessage
		if status != http.StatusNotAcceptable {
			message = msgFn(catalogs[LangEN]) + " " + jsonNegotiationMessage
		}
		writeJSONError(w, r, status, message)
		return
	case listingType:
		w.Header().Set("Vary", "Accept")
		writeJSONError(w, r, status, msgFn(catalogs[LangEN]))
		return
	}

	lang := negotiateLanguage(r)
	msg := catalogs[lang]
	siteName := h.siteNameFor(lang)
	w.Header().Set("Vary", "Accept, Accept-Language, Cookie")
	var body bytes.Buffer
	title := msg.statusText(status)
	message := msgFn(msg)
	page := struct {
		Lang      string
		Languages []languageOption
		T         messages
		SiteName  string
		Status    int
		Title     string
		PageTitle string
		Message   string
		Footer    Footer
	}{lang, languageOptions(lang), msg, siteName, status, title, formatPageTitle(title, siteName, h.ui.TitleSeparator), message, h.footer}
	if err := pages.ExecuteTemplate(&body, "error.html", page); err != nil {
		http.Error(w, message, status)
		return
	}
	writeBytes(w, r, status, htmlType, body.Bytes())
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, message string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(jsonErrorResponse{Message: message})
	writeBytes(w, r, status, jsonType, buf.Bytes())
}

func writeBytes(w http.ResponseWriter, r *http.Request, status int, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
