package browser

import (
	"bytes"
	"embed"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

//go:embed public/*
var publicDefaults embed.FS

func isReservedPublicPath(escapedPath string) bool {
	for _, prefix := range []string{browsePrefix, "/assets", "/schema", "/healthz", "/readyz"} {
		if escapedPath == prefix || strings.HasPrefix(escapedPath, prefix+"/") {
			return true
		}
	}
	return false
}

func parsePublicPath(escapedPath string) (string, bool) {
	if !strings.HasPrefix(escapedPath, "/") || strings.HasSuffix(escapedPath, "/") {
		return "", false
	}
	if isReservedPublicPath(escapedPath) {
		return "", false
	}
	rawSegments := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
	segments := make([]string, 0, len(rawSegments))
	for _, raw := range rawSegments {
		decoded, err := url.PathUnescape(raw)
		if err != nil || decoded == "" || decoded == "." || decoded == ".." ||
			strings.ContainsAny(decoded, `/\`) || strings.ContainsRune(decoded, 0) {
			return "", false
		}
		segments = append(segments, decoded)
	}
	rel := strings.Join(segments, "/")
	if !fs.ValidPath(rel) {
		return "", false
	}
	return rel, true
}

func (h *Handler) servePublicFile(w http.ResponseWriter, r *http.Request, escapedPath string) bool {
	rel, ok := parsePublicPath(escapedPath)
	if !ok {
		return false
	}
	if h.publicDir != "" {
		if served := serveExternalPublicFile(w, r, h.publicDir, rel); served {
			return true
		}
	}
	return serveEmbeddedPublicFile(w, r, rel)
}

func serveExternalPublicFile(w http.ResponseWriter, r *http.Request, dir, rel string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()

	file, err := root.Open(rel)
	if err != nil {
		return false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return true
}

func serveEmbeddedPublicFile(w http.ResponseWriter, r *http.Request, rel string) bool {
	if rel == "favicon.svg" {
		writeBytes(w, r, http.StatusOK, "image/svg+xml; charset=utf-8", faviconSVG)
		return true
	}
	data, err := publicDefaults.ReadFile("public/" + rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		return false
	}
	ct := mime.TypeByExtension(path.Ext(rel))
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ct)
	http.ServeContent(w, r, path.Base(rel), time.Time{}, bytes.NewReader(data))
	return true
}
