package browser

import (
	"bytes"
	"embed"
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

	"drivebrowser/internal/gdrive"
	"google.golang.org/api/googleapi"
)

const schemaPath = "/schema/fs-content"

//go:embed assets/*
var assets embed.FS

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{"size": displaySize}).
	ParseFS(assets, "assets/*.html"))

var (
	stylesheet = readAsset("style.css")
	searchJS   = readAsset("search.js")
	schema     = readAsset("fs-content.schema.json")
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
}

func (f Footer) HasContent() bool {
	return f.Version != "" || f.ABVersion != ""
}

type Handler struct {
	drive        Drive
	siteName     string
	mask         []string
	disallow     []string
	officeExport bool
	footer       Footer
}

func New(drive Drive, siteName string, mask, disallow []string, officeExport bool, footer Footer) *Handler {
	return &Handler{drive: drive, siteName: siteName, mask: mask, disallow: disallow, officeExport: officeExport, footer: footer}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		h.writeError(w, r, http.StatusMethodNotAllowed, "This service only supports GET and HEAD requests.")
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
	case "/assets/search.js":
		writeBytes(w, r, http.StatusOK, "text/javascript; charset=utf-8", searchJS)
		return
	}
	if !strings.HasPrefix(path, browsePrefix+"/") {
		h.writeError(w, r, http.StatusNotFound, "The requested item could not be found.")
		return
	}
	names, err := parseNames(path)
	if err != nil {
		h.writeError(w, r, http.StatusNotFound, "The requested item could not be found.")
		return
	}
	item, kind, err := h.resolve(r.Context(), names)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			h.writeError(w, r, http.StatusNotFound, "The requested item could not be found.")
		case errors.Is(err, errConflict):
			h.writeError(w, r, http.StatusConflict, errConflict.Error()+".")
		default:
			h.writeError(w, r, http.StatusBadGateway, "Google Drive could not resolve this path.")
		}
		return
	}
	folder := kind.kind == "folder"
	if folder {
		w.Header().Set("Vary", "Accept, Forwarded, X-Forwarded-Proto")
	}
	if folder != strings.HasSuffix(path, "/") {
		redirect(w, r, browseURL(names, folder))
		return
	}
	if folder {
		h.serveDirectory(w, r, item, names)
		return
	}
	h.serveDownload(w, r, item, kind)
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
	SiteName    string
	Title       string
	Breadcrumbs []breadcrumb
	Entries     []entry
	Ordering    ordering
	Footer      Footer
}

func (h *Handler) serveDirectory(w http.ResponseWriter, r *http.Request, item gdrive.Item, names []string) {
	contentType := negotiate(r.Header.Values("Accept"))
	if contentType == "" {
		h.writeError(w, r, http.StatusNotAcceptable, "This directory is available as HTML or Drivebrowser JSON.")
		return
	}
	origin := requestOrigin(r)
	if origin == "" {
		h.writeError(w, r, http.StatusBadRequest, "The request host is invalid.")
		return
	}
	entries, err := h.entries(r.Context(), item.ID, names, origin)
	if err != nil {
		h.writeError(w, r, http.StatusBadGateway, "Google Drive could not list this directory.")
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

	rootName := h.drive.Root().Name
	if rootName == "" {
		rootName = "Drive"
	}
	breadcrumbs := []breadcrumb{{Name: rootName, Href: browsePrefix + "/"}}
	for i, name := range names {
		breadcrumbs = append(breadcrumbs, breadcrumb{Name: name, Href: browseURL(names[:i+1], true)})
	}
	breadcrumbs[len(breadcrumbs)-1].Current = true
	query := r.URL.Query()
	order := ordering{column: "name", descending: query.Get("order") == "desc"}
	if query.Get("sort") == "size" {
		order.column = "size"
	}
	order.sort(entries)
	var body bytes.Buffer
	page := directoryPage{h.siteName, breadcrumbs[len(breadcrumbs)-1].Name, breadcrumbs, entries, order, h.footer}
	if err := pages.ExecuteTemplate(&body, "directory.html", page); err != nil {
		slog.Error("Could not render the directory template")
		h.writeError(w, r, http.StatusInternalServerError, "The directory page could not be rendered.")
		return
	}
	writeBytes(w, r, http.StatusOK, htmlType, body.Bytes())
}

func (o ordering) NameLink() string { return o.linkFor("name") }
func (o ordering) SizeLink() string { return o.linkFor("size") }
func (o ordering) NameSort() string { return o.ariaSort("name") }
func (o ordering) SizeSort() string { return o.ariaSort("size") }

func displaySize(size *int64) string {
	if size == nil {
		return "—"
	}
	if *size < 1024 {
		return fmt.Sprintf("%d B", *size)
	}
	amount := float64(*size)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		amount /= 1024
		if amount < 1024 || unit == "EiB" {
			return fmt.Sprintf("%.1f %s", amount, unit)
		}
	}
	return "—"
}

func (h *Handler) serveDownload(w http.ResponseWriter, r *http.Request, item gdrive.Item, kind resourceType) {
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
			h.writeError(w, r, http.StatusRequestedRangeNotSatisfiable, "The requested byte range is outside this file.")
			return
		}
		message := "Google Drive could not download this file."
		if kind.format != "" {
			message = "Google Drive could not export this document."
		}
		h.writeError(w, r, http.StatusBadGateway, message)
		return
	}
	defer response.Body.Close()

	copyHeaders(w.Header(), response.Header, "Content-Type", "Content-Length", "Content-Encoding")
	if kind.format == "" {
		copyHeaders(w.Header(), response.Header, "Accept-Ranges", "Content-Range")
		if w.Header().Get("Accept-Ranges") == "" {
			w.Header().Set("Accept-Ranges", "bytes")
		}
		if response.StatusCode == http.StatusOK && w.Header().Get("Content-Length") == "" && w.Header().Get("Content-Encoding") == "" && item.Size != nil && *item.Size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(*item.Size, 10))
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

func copyHeaders(dst, src http.Header, names ...string) {
	for _, name := range names {
		if value := src.Get(name); value != "" {
			dst.Set(name, value)
		}
	}
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, status int, message string) {
	var body bytes.Buffer
	page := struct {
		SiteName string
		Status   int
		Title    string
		Message  string
		Footer   Footer
	}{h.siteName, status, http.StatusText(status), message, h.footer}
	if err := pages.ExecuteTemplate(&body, "error.html", page); err != nil {
		http.Error(w, message, status)
		return
	}
	writeBytes(w, r, status, htmlType, body.Bytes())
}

func writeBytes(w http.ResponseWriter, r *http.Request, status int, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
