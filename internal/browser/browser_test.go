package browser

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"drivebrowser/internal/cache"
	"drivebrowser/internal/gdrive"
	"google.golang.org/api/googleapi"
)

type fakeDrive struct {
	children      map[string][]gdrive.Item
	items         map[string]gdrive.Item
	itemErr       map[string]error
	childrenCalls int
	getCalls      int
	transferCalls int
	transfer      func(context.Context, string, string) (*http.Response, error)
}

func (d *fakeDrive) Root() gdrive.Item {
	return object("root", "Team Drive", gdrive.FolderMIME)
}

func (d *fakeDrive) Children(_ context.Context, parent, name string) ([]gdrive.Item, error) {
	d.childrenCalls++
	var result []gdrive.Item
	for _, item := range d.children[parent] {
		if name == "" || item.Name == name {
			result = append(result, item)
		}
	}
	return result, nil
}

func (d *fakeDrive) Get(_ context.Context, id string) (gdrive.Item, error) {
	d.getCalls++
	if d.itemErr != nil {
		if err, ok := d.itemErr[id]; ok && err != nil {
			return gdrive.Item{}, err
		}
	}
	if d.items != nil {
		if item, ok := d.items[id]; ok {
			return item, nil
		}
	}
	for _, list := range d.children {
		for _, item := range list {
			if item.ID == id {
				return item, nil
			}
		}
	}
	return gdrive.Item{}, &googleapi.Error{Code: http.StatusNotFound}
}

func (d *fakeDrive) Download(ctx context.Context, id, byteRange string) (*http.Response, error) {
	d.transferCalls++
	return d.transfer(ctx, id, byteRange)
}

func (d *fakeDrive) Export(ctx context.Context, id, format string) (*http.Response, error) {
	return d.transfer(ctx, id, format)
}

func object(id, name, mimeType string) gdrive.Item {
	return gdrive.Item{ID: id, Name: name, MIMEType: mimeType, ModifiedTime: time.Unix(123, 456789000)}
}

func fixture() *fakeDrive {
	restricted := object("restricted", "restricted", "text/plain")
	restricted.Capabilities.CanDownload = new(false)
	zero := object("zero", "zero", "text/plain")
	zero.Size = new(int64(0))
	return &fakeDrive{children: map[string][]gdrive.Item{
		"root": {
			object("folder", "public space", gdrive.FolderMIME),
			object("empty", "empty", gdrive.FolderMIME),
			object("masked", "masked", gdrive.FolderMIME),
			object("private", "private", gdrive.FolderMIME),
			object("duplicate1", "duplicate", "text/plain"),
			object("duplicate2", "duplicate", gdrive.FolderMIME),
			object("shortcut", "shortcut", "application/vnd.google-apps.shortcut"),
			object("form", "form", "application/vnd.google-apps.form"),
			object("docs", "My résumé", "application/vnd.google-apps.document"),
			object("sheets", "Table.XLSX", "application/vnd.google-apps.spreadsheet"),
			object("slides", "Slides", "application/vnd.google-apps.presentation"),
			object("masked-file", "hidden.tmp", "text/plain"),
			restricted,
			zero,
		},
		"folder": {
			object("slash", "a/b", "text/plain"),
			object("pct", "A%20 report.txt", "text/plain"),
			object("inner", "nested", gdrive.FolderMIME),
		},
		"masked":  {object("child", "visible", "text/plain")},
		"private": {object("child", "hidden", "text/plain")},
	}}
}

func request(h http.Handler, target, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://internal.test"+target, nil)
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSiteNameInHTML(t *testing.T) {
	h := New(fixture(), "Library <Archive> & Files", nil, nil, true, Footer{})
	for _, page := range []struct {
		path, title string
		status      int
	}{
		{"/_/", "Team Drive", http.StatusOK},
		{"/_/missing", "未找到", http.StatusNotFound},
	} {
		w := request(h, page.path, "")
		const escapedName = "Library &lt;Archive&gt; &amp; Files"
		if w.Code != page.status || !strings.Contains(w.Body.String(), "<title>"+page.title+" · "+escapedName+"</title>") ||
			!strings.Contains(w.Body.String(), `<a class="brand" href="/_/">`+escapedName+"</a>") {
			t.Errorf("Unexpected site name on %s: HTTP %d, %s", page.path, w.Code, w.Body)
		}
	}
}

func TestRoutesAndVisibility(t *testing.T) {
	d := fixture()
	d.transfer = func(_ context.Context, id, _ string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(id))}, nil
	}
	h := New(d, "Drivebrowser", []string{"masked", "**/*.tmp"}, []string{"private"}, true, Footer{})
	for _, tc := range []struct {
		path   string
		status int
		value  string
	}{
		{"/?q=1", 307, "/_/?q=1"},
		{"/_", 307, "/_/"},
		{"/_/public%20space?sort=size", 307, "/_/public%20space/?sort=size"},
		{"/_/public%20space/A%2520%20report.txt/?q=%2F", 307, "/_/public%20space/A%2520%20report.txt?q=%2F"},
		{"/_/public%20space/A%2520%20report.txt", 200, "pct"},
		{"/_/public%20space/a%2Fb", 200, "slash"},
		{"/_/public%20space/nested/", 200, "当前目录为空。"},
		{"/_/masked/", 200, "visible"},
		{"/_/hidden.tmp", 200, "masked-file"},
		{"/_/duplicate/", 409, "多个同名"},
		{"/_/public%20space/%2e%2e/", 404, ""},
		{"/_/./", 404, ""},
		{"/_/public%20space//nested/", 404, ""},
		{"/_/private", 404, ""},
		{"/_/private/hidden", 404, ""},
		{"/_/restricted", 404, ""},
		{"/_/shortcut", 404, ""},
		{"/_/form", 404, ""},
	} {
		w := request(h, tc.path, "")
		got := w.Body.String()
		if tc.status == 307 {
			got = w.Header().Get("Location")
			if got != tc.value {
				t.Errorf("%s redirected to %q, want %q", tc.path, got, tc.value)
			}
		}
		if w.Code != tc.status || !strings.Contains(got, tc.value) {
			t.Errorf("%s returned %d, want %d with %q", tc.path, w.Code, tc.status, tc.value)
		}
	}
	root := request(h, "/_/", "").Body.String()
	for _, hidden := range []string{"masked", "private", "hidden.tmp", "restricted", "shortcut", "form"} {
		if strings.Contains(root, "data-name>"+hidden+"<") {
			t.Errorf("HTML exposed %q", hidden)
		}
	}
	if strings.Contains(root, "?sort=") || strings.Contains(root, "#ZgotmplZ") ||
		!strings.Contains(root, `data-sort="name"`) || !strings.Contains(root, `data-sort="size"`) ||
		!strings.Contains(root, `data-size="0"`) || !strings.Contains(root, `data-size=""`) ||
		!strings.Contains(root, "<td>0 B</td>") || !strings.Contains(root, "<td>—</td>") {
		t.Fatal("HTML did not render client-side sort controls and file sizes")
	}
	if w := request(h, "/assets/sort.js", ""); w.Code != http.StatusOK ||
		w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
		!strings.Contains(w.Body.String(), "data-directory-table") {
		t.Fatalf("Unexpected /assets/sort.js response: %d, %v", w.Code, w.Header())
	}
	withDisabledExport := New(d, "Drivebrowser", nil, []string{"private/**"}, false, Footer{})
	if w := request(withDisabledExport, "/_/My%20r%C3%A9sum%C3%A9", listingType); w.Code != 404 {
		t.Errorf("Disabled export returned %d", w.Code)
	}
	if w := request(withDisabledExport, "/_/private/", ""); w.Code != 404 {
		t.Errorf("Trailing recursive rule returned %d for the directory itself", w.Code)
	}
	if w := request(withDisabledExport, "/_/", listingType); strings.Contains(w.Body.String(), "google-docs") || !strings.Contains(w.Body.String(), `"name":"zero"`) {
		t.Errorf("Unexpected listing with Office exports disabled: %s", w.Body.String())
	}
}

func TestDirectoryJSONAndSchema(t *testing.T) {
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	r := httptest.NewRequest(http.MethodGet, "http://internal.test/_/public%20space/?sort=size&order=desc", nil)
	r.Header.Set("Accept", listingType)
	r.Header.Set("Forwarded", `for="quoted,element;here";proto=HTTPS;host="drive.example.test:9443", host=ignored.test`)
	r.Header.Set("X-Forwarded-Proto", "http, https")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	origin := "https://drive.example.test:9443"
	schemaURL := origin + schemaPath
	if w.Code != 200 || w.Header().Get("Content-Type") != listingType ||
		w.Header().Get("Link") != "<"+schemaURL+`>; rel="describedby"` ||
		w.Header().Get("Vary") != "Accept" {
		t.Fatalf("Unexpected JSON response: %d, %v", w.Code, w.Header())
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response) != 2 || string(response["$schema"]) != `"`+schemaURL+`"` {
		t.Fatalf("Unexpected JSON envelope: %s, %v", w.Body, err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(response["entries"], &entries); err != nil || len(entries) != 3 {
		t.Fatalf("Unexpected entries: %s, %v", response["entries"], err)
	}
	for i, expected := range []struct{ name, path, suffix, kind string }{
		{"a/b", "/public space/a/b", "a%2Fb", "file"},
		{"A%20 report.txt", "/public space/A%20 report.txt", "A%2520%20report.txt", "file"},
		{"nested", "/public space/nested/", "nested/", "folder"},
	} {
		entry := entries[i]
		if len(entry) != 6 || entry["type"] != expected.kind || entry["name"] != expected.name ||
			entry["path"] != expected.path || entry["url"] != origin+"/_/public%20space/"+expected.suffix ||
			entry["size"] != nil || entry["modifiedAt"] != float64(123) {
			t.Errorf("Unexpected entry %d: %v", i, entry)
		}
	}
	w = request(h, "/_/empty/", listingType)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"entries":[]`) || !strings.Contains(w.Body.String(), `"$schema":"http://internal.test/schema/fs-content"`) {
		t.Errorf("Unexpected empty directory: %d %s", w.Code, w.Body)
	}
	w = request(h, schemaPath, "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/schema+json" || !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), "https://json-schema.org/draft/2020-12/schema") {
		t.Errorf("Unexpected schema: %d %v", w.Code, w.Header())
	}
}

func TestOriginFallback(t *testing.T) {
	for _, tc := range []struct{ forwarded, proto, target, want string }{
		{`host="[2001:db8::1]:8443"`, "https,http", "http://original.test", "https://[2001:db8::1]:8443"},
		{`proto=ftp;host="proxy.test:443"`, "https", "http://original.test", "https://proxy.test:443"},
		{`proto=http;host="user@proxy.test"`, "https", "https://original.test:8090", "http://original.test:8090"},
		{`for=none,proto=https;host=ignored.test`, "ftp, https", "http://original.test", "http://original.test"},
		{`host="proxy.test/path"`, "", "https://original.test", "https://original.test"},
		{`host="proxy.test\:443";proto="https"`, "", "http://original.test", "https://proxy.test:443"},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.target, nil)
		r.Header.Set("Forwarded", tc.forwarded)
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		if got := requestOrigin(r); got != tc.want {
			t.Errorf("Origin for %q was %q, want %q", tc.forwarded, got, tc.want)
		}
	}
}

func TestAcceptPreferences(t *testing.T) {
	for _, tc := range []struct {
		header []string
		want   string
	}{
		{nil, htmlType},
		{[]string{"*/*"}, htmlType},
		{[]string{"*/*;q=0"}, ""},
		{[]string{"image/png"}, ""},
		{[]string{listingType}, listingType},
		{[]string{"text/html;q=0.9, " + listingType + ";q=0.8"}, htmlType},
		{[]string{"text/html;q=0, */*;q=1"}, listingType},
		{[]string{listingType + ";q=0, application/*, text/*;q=0"}, ""},
		{[]string{listingType, "text/html"}, listingType},
		{[]string{"text/html, " + listingType}, htmlType},
		{[]string{"application/*;q=0.7, text/*;q=0.7"}, htmlType},
		{[]string{"*/*, " + listingType}, listingType},
		{[]string{`text/html;charset="utf-8";q=0.2, text/html;q=1, application/*;q=0.5`}, listingType},
		{[]string{`text/html;charset="iso-8859-1", application/*;q=0.2`}, listingType},
	} {
		if got := negotiate(tc.header); got != tc.want {
			t.Errorf("Accept %v got %q, want %q", tc.header, got, tc.want)
		}
	}
	w := request(New(fixture(), "Drivebrowser", nil, nil, true, Footer{}), "/_/", "image/png")
	if w.Code != 406 || w.Header().Get("Vary") != "Accept, Accept-Language, Cookie" {
		t.Errorf("Unacceptable representation returned %d, %v", w.Code, w.Header())
	}
}

func TestDirectoryOrdering(t *testing.T) {
	entries := []entry{
		{Type: "file", Name: "file10", Size: new(int64(10))},
		{Type: "folder", Name: "folder10"},
		{Type: "google-docs", Name: "file1", Size: new(int64(10))},
		{Type: "file", Name: "file2", Size: new(int64(2))},
		{Type: "folder", Name: "folder2"},
		{Type: "file", Name: "unknown"},
		{Type: "file", Name: "zero", Size: new(int64(0))},
	}
	want := []string{"folder2", "folder10", "file1", "file2", "file10", "unknown", "zero"}
	ordered := slices.Clone(entries)
	sortDefault(ordered)
	var names []string
	for _, entry := range ordered {
		names = append(names, entry.Name)
	}
	if !slices.Equal(names, want) {
		t.Errorf("sortDefault returned %v, want %v", names, want)
	}

	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	defaultBody := request(h, "/_/", "").Body.String()
	queryBody := request(h, "/_/?sort=size&order=desc", "").Body.String()
	if defaultBody != queryBody {
		t.Errorf("Expected server HTML to ignore ?sort= query parameters")
	}
	if strings.Contains(queryBody, `aria-sort="descending"`) {
		t.Errorf("Expected server HTML to always start with default ascending sort")
	}
}

func TestDownloadAndExportResponses(t *testing.T) {
	d := fixture()
	for _, tc := range []struct {
		path, id, arg, filename string
		status                  int
	}{
		{"zero", "zero", "bytes=2-4", "zero", 206},
		{"zero", "zero", "bytes=100-", "", 416},
		{"My%20r%C3%A9sum%C3%A9", "docs", officeTypes["application/vnd.google-apps.document"].format, "My résumé.docx", 200},
		{"Table.XLSX", "sheets", officeTypes["application/vnd.google-apps.spreadsheet"].format, "Table.XLSX", 200},
		{"Slides", "slides", officeTypes["application/vnd.google-apps.presentation"].format, "Slides.pptx", 200},
	} {
		d.transfer = func(_ context.Context, id, arg string) (*http.Response, error) {
			if id != tc.id || arg != tc.arg {
				t.Errorf("Unexpected transfer: %q %q", id, arg)
			}
			header := http.Header{"Content-Length": {"3"}}
			if tc.status == 416 {
				return nil, &googleapi.Error{Code: 416, Header: http.Header{"Content-Range": {"bytes */9"}}}
			}
			if tc.status == 206 {
				header.Set("Content-Range", "bytes 2-4/9")
				header.Set("Accept-Ranges", "bytes")
			}
			return &http.Response{StatusCode: tc.status, Header: header, Body: io.NopCloser(strings.NewReader("abc"))}, nil
		}
		r := httptest.NewRequest(http.MethodGet, "/_/"+tc.path, nil)
		r.Header.Set("Accept", listingType)
		r.Header.Set("Range", "bytes=2-4")
		if tc.status == 416 {
			r.Header.Set("Range", tc.arg)
		}
		w := httptest.NewRecorder()
		New(d, "Drivebrowser", nil, nil, true, Footer{}).ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s returned %d, want %d", tc.path, w.Code, tc.status)
		}
		if tc.status == 416 {
			if got := w.Header().Get("Content-Range"); got != "bytes */9" {
				t.Errorf("Incorrect unsatisfied range: %q", got)
			}
			continue
		}
		kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != tc.filename || w.Body.String() != "abc" || w.Header().Get("Content-Length") != "3" {
			t.Errorf("Incorrect download: %v, %s", w.Header(), w.Body)
		}
		if tc.status == 206 && (w.Header().Get("Accept-Ranges") != "bytes" || w.Header().Get("Content-Range") != "bytes 2-4/9") {
			t.Errorf("Partial content lost range headers: %v", w.Header())
		}
	}
	d.transfer = func(context.Context, string, string) (*http.Response, error) {
		return nil, errors.New("MOCK_UPSTREAM_PAYLOAD")
	}
	w := request(New(d, "Drivebrowser", nil, nil, true, Footer{}), "/_/Slides", "")
	if w.Code != 502 || !strings.Contains(w.Body.String(), "无法导出") || strings.Contains(w.Body.String(), "MOCK_UPSTREAM_PAYLOAD") {
		t.Errorf("Unexpected upstream error response: %d %s", w.Code, w.Body)
	}
}

func TestDownloadStreamsAndClosesOnCancellation(t *testing.T) {
	const payloadSize = 8 * 1024 * 1024
	for _, cancelEarly := range []bool{false, true} {
		d := fixture()
		ctx, cancel := context.WithCancel(t.Context())
		body := &streamBody{remaining: payloadSize}
		defer cancel()
		d.transfer = func(requestContext context.Context, _, _ string) (*http.Response, error) {
			if requestContext != ctx {
				t.Fatal("Download did not propagate the request context")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		}
		w := &streamWriter{
			header: make(http.Header),
			write: func(data []byte) (int, error) {
				if body.remaining == 0 && len(data) == payloadSize {
					t.Fatal("Handler buffered the complete transfer before writing")
				}
				if cancelEarly {
					cancel()
					return 0, io.ErrClosedPipe
				}
				return len(data), nil
			},
		}
		New(d, "Drivebrowser", nil, nil, true, Footer{}).ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/_/zero", nil))
		if !body.closed || body.largestRead > 64*1024 || w.status != http.StatusOK ||
			(cancelEarly && body.remaining < payloadSize-64*1024) ||
			(!cancelEarly && body.remaining != 0) {
			t.Errorf("Unexpected transfer with early cancellation=%t: %+v, HTTP %d", cancelEarly, body, w.status)
		}
	}
}

func TestDownloadFallbackHeaders(t *testing.T) {
	sized := object("sized", "sized.bin", "application/octet-stream")
	sized.Size = new(int64(918552576))
	unsized := object("unsized", "unsized.bin", "application/octet-stream")
	doc := object("doc", "notes", "application/vnd.google-apps.document")
	doc.Size = new(int64(1234))

	cases := []struct {
		name              string
		path              string
		rangeHeader       string
		upstreamStatus    int
		upstreamHeader    http.Header
		wantStatus        int
		wantAcceptRanges  string
		wantContentLength string
		wantContentRange  string
	}{
		{
			name:              "200 normal file uses item.Size and Accept-Ranges fallback",
			path:              "/_/sized.bin",
			upstreamStatus:    http.StatusOK,
			upstreamHeader:    http.Header{},
			wantStatus:        http.StatusOK,
			wantAcceptRanges:  "bytes",
			wantContentLength: "918552576",
		},
		{
			name:              "200 gzip normal file omits Content-Length fallback",
			path:              "/_/sized.bin",
			upstreamStatus:    http.StatusOK,
			upstreamHeader:    http.Header{"Content-Encoding": {"gzip"}},
			wantStatus:        http.StatusOK,
			wantAcceptRanges:  "bytes",
			wantContentLength: "",
		},
		{
			name:              "200 normal file preserves upstream Accept-Ranges and Content-Length",
			path:              "/_/sized.bin",
			upstreamStatus:    http.StatusOK,
			upstreamHeader:    http.Header{"Accept-Ranges": {"none"}, "Content-Length": {"42"}},
			wantStatus:        http.StatusOK,
			wantAcceptRanges:  "none",
			wantContentLength: "42",
		},
		{
			name:              "206 partial content preserves fragment Content-Length and adds Accept-Ranges",
			path:              "/_/sized.bin",
			rangeHeader:       "bytes=0-2",
			upstreamStatus:    http.StatusPartialContent,
			upstreamHeader:    http.Header{"Content-Length": {"3"}, "Content-Range": {"bytes 0-2/918552576"}},
			wantStatus:        http.StatusPartialContent,
			wantAcceptRanges:  "bytes",
			wantContentLength: "3",
			wantContentRange:  "bytes 0-2/918552576",
		},
		{
			name:              "200 unsized normal file omits Content-Length",
			path:              "/_/unsized.bin",
			upstreamStatus:    http.StatusOK,
			upstreamHeader:    http.Header{},
			wantStatus:        http.StatusOK,
			wantAcceptRanges:  "bytes",
			wantContentLength: "",
		},
		{
			name:              "200 Google native export omits Accept-Ranges and item.Size fallback",
			path:              "/_/notes",
			upstreamStatus:    http.StatusOK,
			upstreamHeader:    http.Header{},
			wantStatus:        http.StatusOK,
			wantAcceptRanges:  "",
			wantContentLength: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDrive{
				children: map[string][]gdrive.Item{
					"root": {sized, unsized, doc},
				},
				transfer: func(context.Context, string, string) (*http.Response, error) {
					return &http.Response{
						StatusCode: tc.upstreamStatus,
						Header:     tc.upstreamHeader.Clone(),
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				},
			}
			r := httptest.NewRequest(http.MethodGet, "http://internal.test"+tc.path, nil)
			if tc.rangeHeader != "" {
				r.Header.Set("Range", tc.rangeHeader)
			}
			w := httptest.NewRecorder()
			New(d, "Drivebrowser", nil, nil, true, Footer{}).ServeHTTP(w, r)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tc.wantStatus)
			}
			if got := w.Header().Get("Accept-Ranges"); got != tc.wantAcceptRanges {
				t.Errorf("Accept-Ranges = %q, want %q", got, tc.wantAcceptRanges)
			}
			if got := w.Header().Get("Content-Length"); got != tc.wantContentLength {
				t.Errorf("Content-Length = %q, want %q", got, tc.wantContentLength)
			}
			if tc.wantContentRange != "" {
				if got := w.Header().Get("Content-Range"); got != tc.wantContentRange {
					t.Errorf("Content-Range = %q, want %q", got, tc.wantContentRange)
				}
			}
		})
	}
}

func TestFooterVersionAndDebugInfo(t *testing.T) {
	base := Footer{
		Version:    "v1.2.3",
		Commit:     "1717ad4",
		ShowCommit: true,
		BuildTime:  "2026-12-08T12:00:00Z",
		GoVersion:  "go1.26.5",
	}

	hiddenDebug := New(fixture(), "Drivebrowser", nil, nil, true, base)
	for _, path := range []string{"/_/", "/_/missing"} {
		body := request(hiddenDebug, path, "").Body.String()
		if !strings.Contains(body, `<footer class="site-footer">`) || !strings.Contains(body, "<span>v1.2.3</span>") {
			t.Errorf("Expected version in footer on %s: %s", path, body)
		}
		if strings.Contains(body, "drivebrowser v1.2.3") {
			t.Errorf("Unexpected drivebrowser prefix in footer on %s: %s", path, body)
		}
		for _, secret := range []string{"commit 1717ad4", "built 2026-12-08T12:00:00Z", "go1.26.5"} {
			if strings.Contains(body, secret) {
				t.Errorf("Unexpected debug info %q on %s when disabled", secret, path)
			}
		}
	}

	withDebug := base
	withDebug.ShowDebug = true
	shownDebug := New(fixture(), "Drivebrowser", nil, nil, true, withDebug)
	for _, path := range []string{"/_/", "/_/missing"} {
		body := request(shownDebug, path, "").Body.String()
		if strings.Contains(body, "drivebrowser ") {
			t.Errorf("Unexpected drivebrowser prefix in footer on %s: %s", path, body)
		}
		for _, want := range []string{"<span>v1.2.3</span>", "commit 1717ad4", "built 2026-12-08T12:00:00Z", "go1.26.5"} {
			if !strings.Contains(body, want) {
				t.Errorf("Expected %q in footer on %s: %s", want, path, body)
			}
		}
	}

	for _, branchVer := range []string{"ce31aa2", "dev/ci (ce31aa2)"} {
		branchHandler := New(fixture(), "Drivebrowser", nil, nil, true, Footer{
			Version:    branchVer,
			Commit:     "ce31aa2",
			ShowCommit: false,
			BuildTime:  "2026-12-08T12:00:00Z",
			GoVersion:  "go1.26.5",
			ShowDebug:  true,
		})
		for _, path := range []string{"/_/", "/_/missing"} {
			body := request(branchHandler, path, "").Body.String()
			if !strings.Contains(body, "<span>"+branchVer+"</span>") {
				t.Errorf("Expected branch version %q in footer on %s: %s", branchVer, path, body)
			}
			if strings.Contains(body, "commit ") {
				t.Errorf("Unexpected commit in branch footer on %s: %s", path, body)
			}
			for _, want := range []string{"built 2026-12-08T12:00:00Z", "go1.26.5"} {
				if !strings.Contains(body, want) {
					t.Errorf("Expected %q in branch footer on %s: %s", want, path, body)
				}
			}
		}
	}

	escaped := New(fixture(), "Drivebrowser", nil, nil, true, Footer{Version: "v1.0<script>"})
	if body := request(escaped, "/_/", "").Body.String(); !strings.Contains(body, "<span>v1.0&lt;script&gt;</span>") {
		t.Errorf("Expected escaped footer version, got %s", body)
	}
}

func TestFooterABVersion(t *testing.T) {
	withoutAB := New(fixture(), "Drivebrowser", nil, nil, true, Footer{Version: "v1.2.3"})
	for _, path := range []string{"/_/", "/_/missing"} {
		body := request(withoutAB, path, "").Body.String()
		if strings.Contains(body, "data-ab-version") || strings.Contains(body, "footer-ab") {
			t.Errorf("Unexpected A/B label on %s when unset: %s", path, body)
		}
	}

	withAB := New(fixture(), "Drivebrowser", nil, nil, true, Footer{Version: "v1.2.3", ABVersion: "canary <B>&1"})
	for _, path := range []string{"/_/", "/_/missing"} {
		body := request(withAB, path, "").Body.String()
		if !strings.Contains(body, `<footer class="site-footer">`) || !strings.Contains(body, `<span class="footer-ab" data-ab-version>canary &lt;B&gt;&amp;1</span>`) {
			t.Errorf("Expected escaped A/B label in footer on %s: %s", path, body)
		}
	}
}

func TestBreadcrumbsBelowDirectoryHeading(t *testing.T) {
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})

	rootBody := request(h, "/_/", "").Body.String()
	if strings.Contains(rootBody, `class="breadcrumbs"`) {
		t.Errorf("Unexpected breadcrumbs on root directory: %s", rootBody)
	}

	subBody := request(h, "/_/public%20space/", "").Body.String()
	headingIdx := strings.Index(subBody, `class="directory-heading"`)
	breadcrumbsIdx := strings.Index(subBody, `class="breadcrumbs"`)
	directoryIdx := strings.Index(subBody, `class="directory fixed-rows"`)
	if headingIdx < 0 || breadcrumbsIdx < 0 || directoryIdx < 0 || !(headingIdx < breadcrumbsIdx && breadcrumbsIdx < directoryIdx) {
		t.Errorf("Expected directory-heading < breadcrumbs < directory, got indices (%d, %d, %d)", headingIdx, breadcrumbsIdx, directoryIdx)
	}
}

func TestStylesheetThemeTokens(t *testing.T) {
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	w := request(h, "/assets/style.css", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("Unexpected /assets/style.css response: %d, %v", w.Code, w.Header())
	}
	css := w.Body.String()
	for _, want := range []string{"color-scheme: light dark", "@media (prefers-color-scheme: dark)"} {
		if !strings.Contains(css, want) {
			t.Errorf("Expected %q in style.css", want)
		}
	}

	rootBlocks := regexp.MustCompile(`(?s):root\s*\{[^}]*\}`)
	stripped := rootBlocks.ReplaceAllString(css, "")
	hexColor := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	if matches := hexColor.FindAllString(stripped, -1); len(matches) > 0 {
		t.Errorf("Unexpected hardcoded hex colors outside :root: %v", matches)
	}
}

func TestFormatSize(t *testing.T) {
	const (
		kib = int64(1024)
		gib = int64(1024 * 1024 * 1024)
		tib = 1024 * gib
		pib = 1024 * tib
		gb  = int64(1000 * 1000 * 1000)
		tb  = 1000 * gb
	)
	for _, tc := range []struct {
		name       string
		size       *int64
		unitSystem string
		maxUnit    string
		precision  int
		want       string
	}{
		{"nil", nil, "iec", "P", 1, "—"},
		{"zero", new(int64(0)), "iec", "P", 1, "0 B"},
		{"999_iec", new(int64(999)), "iec", "P", 1, "999 B"},
		{"999_si", new(int64(999)), "si", "P", 1, "999 B"},
		{"1000_iec", new(int64(1000)), "iec", "P", 1, "1000 B"},
		{"1000_si", new(int64(1000)), "si", "P", 1, "1.0 KB"},
		{"1023_iec", new(int64(1023)), "iec", "P", 1, "1023 B"},
		{"1024_iec", new(kib), "iec", "P", 1, "1.0 KiB"},
		{"1024_si", new(kib), "si", "P", 2, "1.02 KB"},
		{"precision_0", new(int64(1536)), "iec", "P", 0, "2 KiB"},
		{"precision_1", new(int64(1536)), "iec", "P", 1, "1.5 KiB"},
		{"precision_2", new(int64(1536)), "iec", "P", 2, "1.50 KiB"},
		{"2tib_max_G", new(2 * tib), "iec", "G", 1, "2048.0 GiB"},
		{"2tib_max_T", new(2 * tib), "iec", "T", 1, "2.0 TiB"},
		{"2tb_max_G_si", new(2 * tb), "si", "G", 1, "2000.0 GB"},
		{"5pib_max_P", new(5 * pib), "iec", "P", 1, "5.0 PiB"},
		{"2048pib_max_P", new(2048 * pib), "iec", "P", 0, "2048 PiB"},
	} {
		if got := formatSize(tc.size, tc.unitSystem, tc.maxUnit, tc.precision); got != tc.want {
			t.Errorf("%s: formatSize() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUISizeFormattingInHTML(t *testing.T) {
	f1 := object("f1", "sample.bin", "text/plain")
	f1.Size = new(int64(1500))
	f2 := object("f2", "huge.bin", "text/plain")
	f2.Size = new(int64(2 * 1024 * 1024 * 1024 * 1024))
	f3 := object("f3", "massive.bin", "text/plain")
	f3.Size = new(int64(2 * 1024 * 1024 * 1024 * 1024 * 1024))
	d := &fakeDrive{children: map[string][]gdrive.Item{"root": {f1, f2, f3}}}

	defaultHandler := New(d, "Drivebrowser", nil, nil, true, Footer{})
	iecHandler := New(d, "Drivebrowser", nil, nil, true, Footer{}).WithUI(UI{
		SizeUnit:      "iec",
		SizeMaxUnit:   "G",
		SizePrecision: 2,
	})
	siHandler := New(d, "Drivebrowser", nil, nil, true, Footer{}).WithUI(UI{
		SizeUnit:      "si",
		SizeMaxUnit:   "P",
		SizePrecision: 0,
	})

	defaultBody := request(defaultHandler, "/_/", "").Body.String()
	for _, want := range []string{"<td>1.46 KiB</td>", "<td>2.00 TiB</td>", "<td>2048.00 TiB</td>"} {
		if !strings.Contains(defaultBody, want) {
			t.Errorf("Default HTML missing %q:\n%s", want, defaultBody)
		}
	}

	iecBody := request(iecHandler, "/_/", "").Body.String()
	for _, want := range []string{"<td>1.46 KiB</td>", "<td>2048.00 GiB</td>"} {
		if !strings.Contains(iecBody, want) {
			t.Errorf("IEC HTML missing %q:\n%s", want, iecBody)
		}
	}

	siBody := request(siHandler, "/_/", "").Body.String()
	for _, want := range []string{"<td>2 KB</td>", "<td>2 TB</td>"} {
		if !strings.Contains(siBody, want) {
			t.Errorf("SI HTML missing %q:\n%s", want, siBody)
		}
	}
}

func TestUIHomeTitleAndSeparator(t *testing.T) {
	d := fixture()
	const site = "Site <Name>"

	for _, tc := range []struct {
		name          string
		ui            UI
		path          string
		wantPageTitle string
		wantHeading   string
	}{
		{
			name:          "default_home",
			ui:            UI{HomeTitleMode: "default", TitleSeparator: "|"},
			path:          "/_/",
			wantPageTitle: "<title>Team Drive | Site &lt;Name&gt;</title>",
			wantHeading:   "<h1>Team Drive</h1>",
		},
		{
			name:          "site_home",
			ui:            UI{HomeTitleMode: "site_name", TitleSeparator: "|"},
			path:          "/_/",
			wantPageTitle: "<title>Site &lt;Name&gt;</title>",
			wantHeading:   "<h1>Site &lt;Name&gt;</h1>",
		},
		{
			name:          "root_home",
			ui:            UI{HomeTitleMode: "root", TitleSeparator: "|"},
			path:          "/_/",
			wantPageTitle: "<title>Team Drive</title>",
			wantHeading:   "<h1>Team Drive</h1>",
		},
		{
			name:          "subdirectory_escaped_separator",
			ui:            UI{HomeTitleMode: "site_name", TitleSeparator: "& >"},
			path:          "/_/public%20space/",
			wantPageTitle: "<title>public space &amp; &gt; Site &lt;Name&gt;</title>",
			wantHeading:   "<h1>public space</h1>",
		},
		{
			name:          "error_page_escaped_separator",
			ui:            UI{TitleSeparator: "& >"},
			path:          "/_/missing",
			wantPageTitle: "<title>未找到 &amp; &gt; Site &lt;Name&gt;</title>",
			wantHeading:   "<h1>未找到</h1>",
		},
	} {
		h := New(d, site, nil, nil, true, Footer{}).WithUI(tc.ui)
		body := request(h, tc.path, "").Body.String()
		if !strings.Contains(body, tc.wantPageTitle) || !strings.Contains(body, tc.wantHeading) {
			t.Errorf("%s: got body missing %q or %q:\n%s", tc.name, tc.wantPageTitle, tc.wantHeading, body)
		}
	}
}

func TestUIBreadcrumbRootModes(t *testing.T) {
	d := fixture()
	const site = "Team Archive"

	for _, tc := range []struct {
		name      string
		ui        UI
		wantCrumb string
	}{
		{
			name:      "default_custom_home",
			ui:        DefaultUI(),
			wantCrumb: `<a href="/_/">首页</a>`,
		},
		{
			name:      "custom_text",
			ui:        UI{BreadcrumbRootMode: "custom", BreadcrumbRootText: "Files & Docs"},
			wantCrumb: `<a href="/_/">Files &amp; Docs</a>`,
		},
		{
			name:      "site_mode",
			ui:        UI{BreadcrumbRootMode: "site", BreadcrumbRootText: "Ignored"},
			wantCrumb: `<a href="/_/">Team Archive</a>`,
		},
		{
			name:      "root_mode",
			ui:        UI{BreadcrumbRootMode: "root", BreadcrumbRootText: "Ignored"},
			wantCrumb: `<a href="/_/">Team Drive</a>`,
		},
	} {
		h := New(d, site, nil, nil, true, Footer{}).WithUI(tc.ui)
		body := request(h, "/_/public%20space/", "").Body.String()
		if !strings.Contains(body, tc.wantCrumb) {
			t.Errorf("%s: expected breadcrumb %q in:\n%s", tc.name, tc.wantCrumb, body)
		}
	}
}

func TestUIFixedRowHeight(t *testing.T) {
	d := fixture()

	defaultHandler := New(d, "Drivebrowser", nil, nil, true, Footer{})
	defaultBody := request(defaultHandler, "/_/", "").Body.String()
	for _, want := range []string{
		`<div class="directory fixed-rows">`,
		`title="public space"`,
		`<span class="item-name" data-name>public space</span>`,
	} {
		if !strings.Contains(defaultBody, want) {
			t.Errorf("Default fixed-rows HTML missing %q:\n%s", want, defaultBody)
		}
	}

	disabledHandler := New(d, "Drivebrowser", nil, nil, true, Footer{}).WithUI(UI{FixedRowHeight: false})
	disabledBody := request(disabledHandler, "/_/", "").Body.String()
	if strings.Contains(disabledBody, "fixed-rows") || !strings.Contains(disabledBody, `<div class="directory">`) {
		t.Errorf("Expected fixed-rows to be omitted when FixedRowHeight is false:\n%s", disabledBody)
	}
	if !strings.Contains(disabledBody, `title="public space"`) {
		t.Errorf("Expected title attribute to remain present:\n%s", disabledBody)
	}

	css := request(defaultHandler, "/assets/style.css", "").Body.String()
	for _, want := range []string{".directory.fixed-rows", "table-layout: fixed", "text-overflow: ellipsis"} {
		if !strings.Contains(css, want) {
			t.Errorf("CSS missing %q", want)
		}
	}
}

func TestFavicon(t *testing.T) {
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	for _, path := range []string{"/assets/favicon.svg", "/favicon.svg"} {
		w := request(h, path, "")
		if w.Code != http.StatusOK ||
			w.Header().Get("Content-Type") != "image/svg+xml; charset=utf-8" ||
			!strings.Contains(w.Body.String(), "<svg") {
			t.Fatalf("Unexpected %s response: %d, %v", path, w.Code, w.Header())
		}
	}
	for _, page := range []string{"/_/", "/_/missing"} {
		w := request(h, page, "")
		if !strings.Contains(w.Body.String(), `<link rel="icon" href="/assets/favicon.svg" type="image/svg+xml">`) {
			t.Errorf("Missing favicon link on %s", page)
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self'") {
			t.Errorf("CSP on %s does not allow self images: %q", page, csp)
		}
	}
}

func TestEntryIcons(t *testing.T) {
	for _, tc := range []struct {
		kind, name, want string
	}{
		{"folder", "docs", "folder"},
		{"google-docs", "My résumé", "doc"},
		{"google-sheets", "Table.XLSX", "sheet"},
		{"google-slides", "Slides", "slides"},
		{"file", "report.DOCX", "doc"},
		{"file", "budget.xlsx", "sheet"},
		{"file", "deck.pptx", "slides"},
		{"file", "config.yaml", "code"},
		{"file", "data.JSON", "code"},
		{"file", "main.go", "code"},
		{"file", "demo.mp4", "video"},
		{"file", "track.flac", "audio"},
		{"file", "release.tar.gz", "archive"},
		{"file", "backup.7z", "archive"},
		{"file", "readme.txt", "file"},
		{"file", "LICENSE", "file"},
		// Extension-only for non-Workspace files (even if filename looks like docs without extension)
		{"file", "Spreadsheet", "file"},
	} {
		if got := iconForEntry(tc.kind, tc.name); got != tc.want {
			t.Errorf("iconForEntry(%q, %q) = %q, want %q", tc.kind, tc.name, got, tc.want)
		}
	}

	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	html := request(h, "/_/", "").Body.String()
	for _, want := range []string{
		`<symbol id="icon-folder"`,
		`<use href="#icon-folder"></use>`,
		`<use href="#icon-doc"></use>`,
		`<use href="#icon-sheet"></use>`,
		`<use href="#icon-slides"></use>`,
		`<use href="#icon-file"></use>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("Directory HTML missing %s", want)
		}
	}
}

func TestFooterCustomHTMLAndCSP(t *testing.T) {
	custom := template.HTML(`<p class="disclaimer">Demo notice</p><script src="https://stats.example/a.js" defer></script>`)
	strictHandler := New(fixture(), "Drivebrowser", nil, nil, true, Footer{
		CustomHTML: custom,
	})
	for _, target := range []string{"/_/", "/_/missing"} {
		w := request(strictHandler, target, "")
		if got := w.Header().Get("Content-Security-Policy"); got != strictCSP {
			t.Errorf("%s strict CSP = %q, want %q", target, got, strictCSP)
		}
		if !strings.Contains(w.Body.String(), `<div class="footer-custom">`+string(custom)+`</div>`) {
			t.Errorf("%s missing custom footer HTML: %s", target, w.Body.String())
		}
	}

	relaxedHandler := New(fixture(), "Drivebrowser", nil, nil, true, Footer{
		CustomHTML: custom,
	}).WithStrictCSP(false)
	w := request(relaxedHandler, "/_/", "")
	gotCSP := w.Header().Get("Content-Security-Policy")
	if gotCSP != unsafeScriptsCSP || !strings.Contains(gotCSP, "'unsafe-inline'") || !strings.Contains(gotCSP, "frame-ancestors 'none'") {
		t.Errorf("Relaxed CSP = %q, want %q", gotCSP, unsafeScriptsCSP)
	}

	whitespaceHandler := New(fixture(), "Drivebrowser", nil, nil, true, Footer{
		CustomHTML: "   \n\t  ",
	})
	if strings.Contains(request(whitespaceHandler, "/_/", "").Body.String(), "<footer") {
		t.Error("Whitespace-only custom HTML should not render an empty footer")
	}
}

func TestPublicStaticFilesAndFallback(t *testing.T) {
	// Default embedded fallback without configured publicDir.
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{})
	if w := request(h, "/robots.txt", ""); w.Code != http.StatusOK || w.Body.String() != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("Default /robots.txt failed: HTTP %d, %q", w.Code, w.Body.String())
	}
	if w := request(h, "/llms.txt", ""); w.Code != http.StatusNotFound {
		t.Fatalf("Default /llms.txt should not exist, got HTTP %d", w.Code)
	}
	if w := request(h, "/favicon.svg", ""); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("Default /favicon.svg failed: HTTP %d, %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := request(h, "/nonexistent.txt", ""); w.Code != http.StatusNotFound {
		t.Fatalf("Unexpected status for missing public file: %d", w.Code)
	}

	// Runtime override, live reload, fallback, reserved route priority, and traversal protection.
	outer := t.TempDir()
	secretPath := filepath.Join(outer, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	publicDir := filepath.Join(outer, "public")
	for rel, content := range map[string]string{
		"robots.txt":        "User-agent: *\nAllow: /\n",
		"custom.txt":        "hello public",
		"nested/info.txt":   "nested info",
		"assets/style.css":  "/* hijacked */",
		"assets/hijack.txt": "hijack",
		"schema/fs-content": `{"hijack":true}`,
		"schema/other.json": `{"hijack":true}`,
		"healthz":           "hijacked healthz",
		"readyz":            "hijacked readyz",
		"_/hijack.txt":      "hijacked browse",
	} {
		full := filepath.Join(publicDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(secretPath, filepath.Join(publicDir, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	h = New(fixture(), "Drivebrowser", nil, nil, true, Footer{}).WithPublicDir(publicDir)
	if w := request(h, "/robots.txt", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Allow: /") {
		t.Fatalf("External /robots.txt override failed: HTTP %d, %q", w.Code, w.Body.String())
	}
	if w := request(h, "/custom.txt", ""); w.Code != http.StatusOK || w.Body.String() != "hello public" {
		t.Fatalf("External /custom.txt failed: HTTP %d, %q", w.Code, w.Body.String())
	}
	if w := request(h, "/nested/info.txt", ""); w.Code != http.StatusOK || w.Body.String() != "nested info" {
		t.Fatalf("External /nested/info.txt failed: HTTP %d, %q", w.Code, w.Body.String())
	}
	// Fallback for file not overridden in publicDir.
	if w := request(h, "/favicon.svg", ""); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("Fallback /favicon.svg failed: HTTP %d", w.Code)
	}

	// Runtime modification and deletion fallback without recreating Handler.
	if err := os.WriteFile(filepath.Join(publicDir, "robots.txt"), []byte("User-agent: Bot\nDisallow: /_/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if w := request(h, "/robots.txt", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "User-agent: Bot") {
		t.Fatalf("Runtime reload of /robots.txt failed: HTTP %d, %q", w.Code, w.Body.String())
	}
	if err := os.Remove(filepath.Join(publicDir, "robots.txt")); err != nil {
		t.Fatal(err)
	}
	if w := request(h, "/robots.txt", ""); w.Code != http.StatusOK || w.Body.String() != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("Fallback after deleting /robots.txt failed: HTTP %d, %q", w.Code, w.Body.String())
	}

	// Built-in routes take precedence over public files.
	if w := request(h, "/assets/style.css", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "hijacked") {
		t.Fatalf("/assets/style.css was hijacked: HTTP %d", w.Code)
	}
	if w := request(h, "/schema/fs-content", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "hijack") {
		t.Fatalf("/schema/fs-content was hijacked: HTTP %d", w.Code)
	}
	for _, blocked := range []string{
		"/assets/hijack.txt",
		"/schema/other.json",
		"/healthz",
		"/readyz",
		"/_/hijack.txt",
		"/nested/",
		"/nested",
		"/../secret.txt",
		"/%2e%2e/secret.txt",
		"/nested/%2e%2e/%2e%2e/secret.txt",
		"/escape.txt",
	} {
		if w := request(h, blocked, ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "hijack") {
			t.Errorf("%s should be 404 and not leak external files, got HTTP %d: %q", blocked, w.Code, w.Body.String())
		}
	}
}

func TestChecksumMatchingAndIcon(t *testing.T) {
	shouldMatch := []string{
		"SHA1SUM", "SHA1SUMS", "SHA256SUM", "SHA256SUMS", "SHA512SUM", "SHA512SUMS",
		"release.tar.gz.sha1", "release.sha1sum", "release.sha1sums",
		"release.sha256", "release.sha256sum", "release.sha256sums",
		"release.sha512", "release.sha512sum", "release.sha512sums",
		"sha1.txt", "sha1sum.txt", "sha1sums.txt",
		"sha256.txt", "sha256sum.txt", "sha256sums.txt",
		"sha512.txt", "sha512sum.txt", "sha512sums.txt",
		"SHA1.txt", "SHA1SUM.txt", "SHA1SUMS.txt",
		"SHA256.txt", "SHA256SUM.txt", "SHA256SUMS.txt",
		"SHA512.txt", "SHA512SUM.txt", "SHA512SUMS.txt",
	}
	for _, name := range shouldMatch {
		if !isChecksumFilename(name) {
			t.Errorf("isChecksumFilename(%q) = false, want true", name)
		}
		if got := iconForEntry("file", name); got != "checksum" {
			t.Errorf("iconForEntry(file, %q) = %q, want checksum", name, got)
		}
	}

	shouldNotMatch := []string{
		"sha256sum", "sha256sums", "Sha256sums", "SHA256SUMS.TXT", "sha256SUM.txt",
		"SHA256.TXT", "release.SHA256", "release.SHA256SUM", ".sha256",
		"SHA256", "MD5SUMS", "SHA384SUMS", "readme.txt", "release.sha256.txt",
	}
	for _, name := range shouldNotMatch {
		if isChecksumFilename(name) {
			t.Errorf("isChecksumFilename(%q) = true, want false", name)
		}
	}
	if got := iconForEntry("folder", "SHA256SUMS"); got != "folder" {
		t.Errorf("Folder named SHA256SUMS got icon %q, want folder", got)
	}
	if got := iconForEntry("google-docs", "SHA256SUMS"); got != "doc" {
		t.Errorf("Google Doc named SHA256SUMS got icon %q, want doc", got)
	}
}

func TestChecksumDisplayFilteringAndLimits(t *testing.T) {
	oversizedMeta := object("big-meta", "SHA512SUMS", "text/plain")
	oversizedMeta.Size = new(int64(maxChecksumFileBytes + 1))

	d := &fakeDrive{
		children: map[string][]gdrive.Item{
			"root": {
				object("ok-sha", "SHA256SUMS", "text/plain"),
				object("masked-sha", "masked.sha256", "text/plain"),
				object("disallowed-sha", "disallowed.sha256", "text/plain"),
				oversizedMeta,
				object("big-stream", "stream.sha256", "text/plain"),
				object("normal", "archive.tar.gz", "application/gzip"),
			},
		},
	}

	var downloaded []string
	d.transfer = func(_ context.Context, id, _ string) (*http.Response, error) {
		downloaded = append(downloaded, id)
		switch id {
		case "ok-sha":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("deadbeef  <archive.tar.gz>\n")),
			}, nil
		case "big-stream":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(strings.Repeat("a", maxChecksumFileBytes+10))),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("should not be shown")),
			}, nil
		}
	}

	h := New(d, "Drivebrowser", []string{"masked.sha256"}, []string{"disallowed.sha256"}, true, Footer{})

	// JSON listing must not download checksum files.
	if w := request(h, "/_/", listingType); w.Code != http.StatusOK {
		t.Fatalf("JSON listing failed: HTTP %d", w.Code)
	}
	if len(downloaded) != 0 {
		t.Fatalf("JSON listing unexpectedly downloaded files: %v", downloaded)
	}

	// HTML listing loads only allowed, visible, within-limit checksum files.
	w := request(h, "/_/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("HTML listing failed: HTTP %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`<symbol id="icon-checksum"`,
		`<use href="#icon-checksum"></use>`,
		`<script src="/assets/checksum.js" defer></script>`,
		`<pre class="checksum-code"><code data-checksum-content>deadbeef  &lt;archive.tar.gz&gt;</code></pre>`,
		`data-copy-checksum`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Directory HTML missing %s", want)
		}
	}
	if strings.Contains(body, "should not be shown") || strings.Contains(body, "masked.sha256") || strings.Contains(body, "disallowed.sha256") {
		t.Error("Masked or disallowed checksum file was exposed")
	}
	if slices.Contains(downloaded, "masked-sha") || slices.Contains(downloaded, "disallowed-sha") || slices.Contains(downloaded, "big-meta") {
		t.Errorf("Unexpected downloads for filtered or oversized-metadata files: %v", downloaded)
	}
	if w := request(h, "/assets/checksum.js", ""); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("/assets/checksum.js failed: HTTP %d, %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestDownloadDomainSelector(t *testing.T) {
	h := New(fixture(), "Drivebrowser", nil, nil, true, Footer{}).
		WithDownloadDomains([]string{"dl1.example.test", "https://dl2.example.test:8443", "dl1.example.test"})

	// Default visit inserts current host first and selects it; links stay relative.
	r := httptest.NewRequest(http.MethodGet, "https://browse.example.test/_/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Vary") != "Accept, Accept-Language, Cookie" {
		t.Fatalf("Unexpected response: %d, Vary=%q", w.Code, w.Header().Get("Vary"))
	}
	body := w.Body.String()
	for _, want := range []string{
		`<script src="/assets/download-domain.js" defer></script>`,
		`data-download-domain-option="browse.example.test" data-prefix="" aria-selected="true"`,
		`data-download-domain-option="dl1.example.test" data-prefix="//dl1.example.test" aria-selected="false"`,
		`data-download-domain-option="https://dl2.example.test:8443" data-prefix="https://dl2.example.test:8443" aria-selected="false"`,
		`<a class="item" href="/_/zero" data-href="/_/zero" title="zero">`,
		`<a class="item" href="/_/public%20space/" title="public space">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Directory HTML missing %s", want)
		}
	}

	// Cookie selects protocol-relative domain; only file links are rewritten.
	r = httptest.NewRequest(http.MethodGet, "https://browse.example.test/_/", nil)
	r.AddCookie(&http.Cookie{Name: downloadDomainCookie, Value: "dl1.example.test"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	for _, want := range []string{
		`data-download-domain-option="dl1.example.test" data-prefix="//dl1.example.test" aria-selected="true"`,
		`<a class="item" href="//dl1.example.test/_/zero" data-href="/_/zero" title="zero">`,
		`<a class="item" href="/_/public%20space/" title="public space">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Cookie-selected HTML missing %s", want)
		}
	}

	// Cookie selects explicit-scheme domain (URL-encoded).
	r = httptest.NewRequest(http.MethodGet, "https://browse.example.test/_/", nil)
	r.AddCookie(&http.Cookie{Name: downloadDomainCookie, Value: "https%3A%2F%2Fdl2.example.test%3A8443"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	if !strings.Contains(body, `data-download-domain-option="https://dl2.example.test:8443" data-prefix="https://dl2.example.test:8443" aria-selected="true"`) ||
		!strings.Contains(body, `<a class="item" href="https://dl2.example.test:8443/_/zero" data-href="/_/zero" title="zero">`) {
		t.Fatalf("Explicit-scheme cookie selection failed: %s", body)
	}

	// Disallowed cookie value falls back to current host.
	r = httptest.NewRequest(http.MethodGet, "https://browse.example.test/_/", nil)
	r.AddCookie(&http.Cookie{Name: downloadDomainCookie, Value: "evil.example.test"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	if !strings.Contains(body, `data-download-domain-option="browse.example.test" data-prefix="" aria-selected="true"`) ||
		!strings.Contains(body, `<a class="item" href="/_/zero" data-href="/_/zero" title="zero">`) {
		t.Fatalf("Invalid cookie should fall back to current host")
	}

	// Visiting via an already-configured domain keeps configured order without duplicating.
	r = httptest.NewRequest(http.MethodGet, "https://dl1.example.test/_/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	if strings.Count(body, `data-download-domain-option="dl1.example.test"`) != 1 ||
		!strings.Contains(body, `data-download-domain-option="dl1.example.test" data-prefix="" aria-selected="true"`) {
		t.Fatalf("Configured current host was duplicated or not selected")
	}

	// Single configured domain matching current host hides selector completely.
	single := New(fixture(), "Drivebrowser", nil, nil, true, Footer{}).WithDownloadDomains([]string{"dl1.example.test"})
	r = httptest.NewRequest(http.MethodGet, "https://dl1.example.test/_/", nil)
	w = httptest.NewRecorder()
	single.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "data-download-domain") || strings.Contains(w.Body.String(), "/assets/download-domain.js") {
		t.Fatalf("Single effective domain should not render selector")
	}

	if w := request(h, "/assets/download-domain.js", ""); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("/assets/download-domain.js failed: HTTP %d, %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestI18nNegotiationAndRendering(t *testing.T) {
	// Verify every locale catalog is complete.
	for lang, cat := range catalogs {
		for _, status := range []int{400, 404, 405, 406, 409, 416, 500, 502, 503} {
			if cat.HTTPStatus[strconv.Itoa(status)] == "" {
				t.Errorf("Locale %s missing HTTP status %d", lang, status)
			}
		}
		if cat.LanguageLabel == "" || cat.BreadcrumbHome == "" || cat.SearchPlaceholder == "" ||
			cat.DownloadServerLabel == "" || cat.Copy == "" || cat.Copied == "" || cat.CopyFailed == "" ||
			cat.BackToRoot == "" || cat.Errors.NotFound == "" || cat.Errors.ExportFailed == "" {
			t.Errorf("Locale %s has empty required message fields", lang)
		}
	}

	h := New(fixture(), "默认站点", nil, nil, true, Footer{}).
		WithI18n(I18nOverrides{
			EN:     LocaleOverrides{SiteName: "English Drive", BreadcrumbHomeText: "All Files"},
			ZhHant: LocaleOverrides{SiteName: "繁體雲端硬碟"},
		})

	// Fallback language is zh-Hans when no cookie or Accept-Language matches.
	r := httptest.NewRequest(http.MethodGet, "http://internal.test/_/public%20space/", nil)
	r.Header.Set("Accept-Language", "fr-FR, de;q=0.8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	for _, want := range []string{
		`<html lang="zh-Hans">`,
		`<a class="brand" href="/_/">默认站点</a>`,
		`<a href="/_/">首页</a>`,
		`data-sort="name">文件名</button>`,
		`data-lang-option="zh-Hans" aria-selected="true"`,
		`<script src="/assets/lang.js" defer></script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Fallback zh-Hans HTML missing %s", want)
		}
	}

	// Accept-Language selects zh-Hant with site_name override and built-in breadcrumb default.
	r = httptest.NewRequest(http.MethodGet, "http://internal.test/_/public%20space/", nil)
	r.Header.Set("Accept-Language", "en;q=0.5, zh-TW;q=0.9")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	for _, want := range []string{
		`<html lang="zh-Hant">`,
		`<a class="brand" href="/_/">繁體雲端硬碟</a>`,
		`<a href="/_/">首頁</a>`,
		`placeholder="搜尋目前目錄"`,
		`data-sort="name">檔案名稱</button>`,
		`data-lang-option="zh-Hant" aria-selected="true"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("zh-Hant HTML missing %s", want)
		}
	}

	// Cookie overrides Accept-Language to English, including error page IIS status text.
	r = httptest.NewRequest(http.MethodGet, "http://internal.test/_/missing", nil)
	r.Header.Set("Accept-Language", "zh-CN")
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "en"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	for _, want := range []string{
		`<html lang="en">`,
		`<title>Not Found · English Drive</title>`,
		`<h1>Not Found</h1>`,
		`<p>The requested item could not be found.</p>`,
		`<a class="back-link" href="/_/">Back to root</a>`,
		`data-lang-option="en" aria-selected="true"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("English error HTML missing %s", want)
		}
	}

	// Traditional Chinese error page uses IIS-style status text.
	r = httptest.NewRequest(http.MethodGet, "http://internal.test/_/missing", nil)
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "zh-Hant"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body = w.Body.String()
	if !strings.Contains(body, `<h1>找不到</h1>`) || !strings.Contains(body, `找不到請求的資源。`) {
		t.Errorf("Unexpected zh-Hant 404 body: %s", body)
	}

	// English directory uses i18n.en breadcrumb_home_text override.
	r = httptest.NewRequest(http.MethodGet, "http://internal.test/_/public%20space/", nil)
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "en"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `<a href="/_/">All Files</a>`) {
		t.Errorf("English directory missing i18n breadcrumb override")
	}

	if w := request(h, "/assets/lang.js", ""); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("/assets/lang.js failed: HTTP %d, %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestCachedFolderSizesChecksumsAndLiveDownloadLength(t *testing.T) {
	releaseA := object("rel-a", "app.tar.gz", "application/gzip")
	releaseA.Size = new(int64(1500))
	sums := object("sums", "SHA256SUMS", "text/plain")
	sums.Size = new(int64(32))
	subFile := object("sub-f", "sub.bin", "application/octet-stream")
	subFile.Size = new(int64(500))
	maskedFile := object("mask-f", "ignore.tmp", "application/octet-stream")
	maskedFile.Size = new(int64(9000))

	d := &fakeDrive{
		children: map[string][]gdrive.Item{
			"root": {
				object("releases", "releases", gdrive.FolderMIME),
				sums,
				maskedFile,
			},
			"releases": {
				releaseA,
				object("nested", "nested", gdrive.FolderMIME),
			},
			"nested": {
				subFile,
			},
		},
		items: make(map[string]gdrive.Item),
	}
	d.transfer = func(_ context.Context, id, _ string) (*http.Response, error) {
		if id == "sums" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("e3b0c44298fc1c149afbf4c8996fb924  app.tar.gz\n")),
			}, nil
		}
		// Simulate upstream omitting Content-Length (as on large binary files in #24).
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", 2400))),
		}, nil
	}

	noAutoScan := false
	tree := cache.NewTree(t.Context(), d, cache.NewMemoryStore(), cache.Options{
		TTL:       10 * time.Minute,
		Mask:      []string{"**/*.tmp"},
		StartScan: &noAutoScan,
	})
	defer tree.Close()

	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	listCallsAfterScan := d.childrenCalls

	h := New(tree, "Drivebrowser", []string{"**/*.tmp"}, nil, true, Footer{}).WithUI(UI{
		SizeUnit:      "si",
		SizeMaxUnit:   "T",
		SizePrecision: 2,
	})

	// HTML and JSON listings use cached directory tree and aggregated folder size (1500 + 500 = 2000 B = 2.00 KB),
	// and repeated HTML loads do not re-download SHA256SUMS.
	html1 := request(h, "/_/", "").Body.String()
	html2 := request(h, "/_/", "").Body.String()
	if d.childrenCalls != listCallsAfterScan {
		t.Fatalf("Expected 0 upstream Children calls on cached directory listing, got +%d", d.childrenCalls-listCallsAfterScan)
	}
	if d.transferCalls != 1 {
		t.Fatalf("Expected SHA256SUMS to be downloaded once and cached, got %d downloads", d.transferCalls)
	}
	if !strings.Contains(html1, `data-type="folder" data-name="releases" data-size="2000"`) ||
		!strings.Contains(html1, "<td>2.00 KB</td>") ||
		html1 != html2 {
		t.Fatalf("Unexpected cached HTML folder size or checksum output: %s", html1)
	}

	jsonResp := request(h, "/_/", listingType)
	var payload listing
	if err := json.Unmarshal(jsonResp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Entries) != 2 || payload.Entries[0].Name != "releases" || payload.Entries[0].Size == nil || *payload.Entries[0].Size != 2000 {
		t.Fatalf("Unexpected JSON folder size entry: %+v", payload.Entries)
	}

	// Simulate in-place file update on Google Drive from 1500 -> 2400 bytes before download.
	updatedRelease := releaseA
	updatedRelease.Size = new(int64(2400))
	d.items["rel-a"] = updatedRelease

	dlResp := request(h, "/_/releases/app.tar.gz", "")
	if dlResp.Code != http.StatusOK || dlResp.Header().Get("Content-Length") != "2400" || dlResp.Body.Len() != 2400 {
		t.Fatalf("Expected live Content-Length=2400 on download, got status=%d header=%q body=%d",
			dlResp.Code, dlResp.Header().Get("Content-Length"), dlResp.Body.Len())
	}
	if d.childrenCalls != listCallsAfterScan {
		t.Fatalf("Expected path resolution on download to use cached directory tree without Children API calls")
	}

	// The live metadata fetched during download also patched dir:<releases> in cache (2400 + 500 = 2900).
	relJSON := request(h, "/_/releases/", listingType)
	var relPayload listing
	if err := json.Unmarshal(relJSON.Body.Bytes(), &relPayload); err != nil {
		t.Fatal(err)
	}
	for _, e := range relPayload.Entries {
		if e.Name == "app.tar.gz" && (e.Size == nil || *e.Size != 2400) {
			t.Fatalf("Expected cached app.tar.gz size to update to 2400, got %v", e.Size)
		}
	}
}

func TestDownloadStreamsWhenMetadataUnavailableOrRevisionMismatched(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	clock := func() time.Time { return now }

	bigFile := object("big", "model.gguf", "application/octet-stream")
	bigFile.Size = new(int64(999)) // Stale directory-cached size that must not be used on failure.

	versionedFile := object("ver", "weights.bin", "application/octet-stream")
	versionedFile.Size = new(int64(7))
	md5Bytes, _ := hex.DecodeString("5d41402abc4b2a76b9719d911017c592")
	md5B64 := base64.StdEncoding.EncodeToString(md5Bytes)

	unsizedFile := object("unsized", "live-unsized.bin", "application/octet-stream")

	var responseHeader http.Header
	d := &fakeDrive{
		children: map[string][]gdrive.Item{
			"root": {bigFile, versionedFile, unsizedFile},
		},
		items: map[string]gdrive.Item{
			"unsized": unsizedFile,
		},
		itemErr: map[string]error{
			"big": &googleapi.Error{
				Code:   http.StatusForbidden,
				Errors: []googleapi.ErrorItem{{Reason: "userRateLimitExceeded"}},
			},
		},
	}
	d.transfer = func(_ context.Context, id, _ string) (*http.Response, error) {
		hdr := http.Header{}
		if responseHeader != nil {
			hdr = responseHeader.Clone()
		}
		if id == "ver" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader("payload")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(strings.NewReader("streamed-without-length")),
		}, nil
	}

	noAutoScan := false
	tree := cache.NewTree(t.Context(), d, cache.NewMemoryStoreWithClock(clock), cache.Options{
		TTL:       10 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock,
		Jitter:    func(dur time.Duration) time.Duration { return dur },
	})
	defer tree.Close()
	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	h := New(tree, "Drivebrowser", nil, nil, true, Footer{})

	// 1. Metadata rate-limited: download still succeeds (200 OK) via direct streaming without
	// filling stale cached Size=999; subsequent download during 60s backoff also streams while
	// suppressing Files.Get.
	w1 := request(h, "/_/model.gguf", "")
	if w1.Code != http.StatusOK || w1.Header().Get("Content-Length") != "" || w1.Body.String() != "streamed-without-length" {
		t.Fatalf("Expected rate-limited metadata to fall back to streaming 200 OK without Content-Length, got code=%d len=%q body=%q",
			w1.Code, w1.Header().Get("Content-Length"), w1.Body.String())
	}
	getsAfterFirst := d.getCalls
	now = now.Add(30 * time.Second)
	w2 := request(h, "/_/model.gguf", "")
	if w2.Code != http.StatusOK || w2.Header().Get("Content-Length") != "" ||
		w2.Body.String() != "streamed-without-length" || d.getCalls != getsAfterFirst {
		t.Fatalf("Expected backoff to apply only to Files.Get while allowing streaming download, code=%d gets=+%d",
			w2.Code, d.getCalls-getsAfterFirst)
	}

	// 2. Metadata succeeds but reports unknown size (nil): streams directly without Content-Length.
	wUnsized := request(h, "/_/live-unsized.bin", "")
	if wUnsized.Code != http.StatusOK || wUnsized.Header().Get("Content-Length") != "" || wUnsized.Body.String() != "streamed-without-length" {
		t.Fatalf("Expected unknown metadata size to stream without Content-Length, got code=%d len=%q",
			wUnsized.Code, wUnsized.Header().Get("Content-Length"))
	}

	// 3. Revision correspondence check: mismatched X-Goog-Hash MD5 omits Content-Length and streams;
	// matching X-Goog-Hash MD5 writes trustworthy Content-Length.
	freshVer := versionedFile
	freshVer.Size = new(int64(7))
	freshVer.MD5Checksum = "ffffffffffffffffffffffffffffffff"
	d.items["ver"] = freshVer
	responseHeader = http.Header{"X-Goog-Hash": {"crc32c=AAAAAA==, md5=" + md5B64}}

	wMismatch := request(h, "/_/weights.bin", "")
	if wMismatch.Code != http.StatusOK || wMismatch.Header().Get("Content-Length") != "" || wMismatch.Body.String() != "payload" {
		t.Fatalf("Expected mismatched stream MD5 to omit Content-Length and stream safely, got len=%q",
			wMismatch.Header().Get("Content-Length"))
	}

	now = now.Add(6 * time.Second)
	freshVer.MD5Checksum = "5d41402abc4b2a76b9719d911017c592"
	d.items["ver"] = freshVer
	wMatch := request(h, "/_/weights.bin", "")
	if wMatch.Code != http.StatusOK || wMatch.Header().Get("Content-Length") != "7" || wMatch.Body.String() != "payload" {
		t.Fatalf("Expected matching stream MD5 to populate Content-Length=7, got code=%d len=%q",
			wMatch.Code, wMatch.Header().Get("Content-Length"))
	}

	// 4. Direct upstream Download() failure continues to return 502 Bad Gateway.
	d.transfer = func(context.Context, string, string) (*http.Response, error) {
		return nil, errors.New("Direct stream failure")
	}
	wStreamErr := request(h, "/_/weights.bin", "")
	if wStreamErr.Code != http.StatusBadGateway {
		t.Fatalf("Expected 502 on direct Download() error, got %d", wStreamErr.Code)
	}
}

func TestAcceptJSONAndListingTypeErrorResponses(t *testing.T) {
	d := fixture()
	jsonFile := object("manifest", "manifest.json", "application/json")
	jsonFile.Size = new(int64(2))
	d.children["root"] = append(d.children["root"], jsonFile)
	d.transfer = func(_ context.Context, id, _ string) (*http.Response, error) {
		if id == "manifest" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Length": {"2"}, "Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader("{}")),
			}, nil
		}
		return nil, errors.New("Upstream failure")
	}
	h := New(d, "Drivebrowser", nil, nil, true, Footer{})

	sendReq := func(method, target, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://internal.test"+target, nil)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		// Explicitly pass Chinese language preferences to ensure JSON errors remain strictly English.
		r.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		r.AddCookie(&http.Cookie{Name: langCookie, Value: "zh-Hans"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	decodeErrorMessage := func(t *testing.T, w *httptest.ResponseRecorder) string {
		t.Helper()
		if got := w.Header().Get("Content-Type"); got != jsonType {
			t.Fatalf("Content-Type = %q, want %q; body=%s", got, jsonType, w.Body.String())
		}
		if got := w.Header().Get("Vary"); got != "Accept" {
			t.Fatalf("Vary = %q, want Accept", got)
		}
		if strings.Contains(w.Body.String(), "<!doctype html>") || strings.Contains(w.Body.String(), "<html") {
			t.Fatalf("Expected non-HTML response, got %s", w.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("Invalid JSON error body %q: %v", w.Body.String(), err)
		}
		msg, ok := payload["message"].(string)
		if !ok || len(payload) != 1 || msg == "" {
			t.Fatalf("Unexpected JSON error object: %v", payload)
		}
		return msg
	}

	// 1. Primary Accept = application/json must reject directory listing with 406 English JSON
	// instructing the caller to use proper content negotiation (even when */* fallback is present).
	for _, accept := range []string{
		"application/json",
		"application/json, text/plain, */*",
		"application/json, text/html;q=0.8",
		"text/html;q=0.4, application/json;q=0.9",
	} {
		w := sendReq(http.MethodGet, "/_/", accept)
		if w.Code != http.StatusNotAcceptable {
			t.Fatalf("GET /_/ with Accept %q returned %d, want 406", accept, w.Code)
		}
		msg := decodeErrorMessage(t, w)
		if !strings.Contains(msg, listingType) || !strings.Contains(msg, "application/json") {
			t.Fatalf("Expected content negotiation instruction for Accept %q, got %q", accept, msg)
		}
	}

	// Errors on other paths with primary Accept = application/json also return English JSON with negotiation instructions.
	wJSON404 := sendReq(http.MethodGet, "/_/does-not-exist", "application/json")
	if wJSON404.Code != http.StatusNotFound {
		t.Fatalf("Expected 404, got %d", wJSON404.Code)
	}
	if msg := decodeErrorMessage(t, wJSON404); !strings.Contains(msg, "The requested item could not be found.") || !strings.Contains(msg, listingType) {
		t.Fatalf("Unexpected 404 application/json message: %q", msg)
	}

	// Downloading an actual .json file hosted on Drive still succeeds when Accept is application/json.
	wJSONFile := sendReq(http.MethodGet, "/_/manifest.json", "application/json")
	if wJSONFile.Code != http.StatusOK || wJSONFile.Body.String() != "{}" {
		t.Fatalf("Expected .json file download to succeed, got HTTP %d %q", wJSONFile.Code, wJSONFile.Body.String())
	}

	// 2. Primary Accept = listingType returns non-HTML English JSON error messages across error codes.
	for _, tc := range []struct {
		method, path, accept string
		wantStatus           int
		wantMessage          string
	}{
		{http.MethodGet, "/_/missing", listingType, http.StatusNotFound, "The requested item could not be found."},
		{http.MethodGet, "/_/missing", listingType + ", text/html;q=0.8", http.StatusNotFound, "The requested item could not be found."},
		{http.MethodGet, "/_/missing", listingType + ", text/html", http.StatusNotFound, "The requested item could not be found."},
		{http.MethodPost, "/_/", listingType, http.StatusMethodNotAllowed, "This service only supports GET and HEAD requests."},
		{http.MethodGet, "/_/duplicate/", listingType, http.StatusConflict, "Multiple Google Drive items have the same name at this path."},
		{http.MethodGet, "/_/Slides", listingType, http.StatusBadGateway, "Google Drive could not export this document."},
	} {
		w := sendReq(tc.method, tc.path, tc.accept)
		if w.Code != tc.wantStatus {
			t.Fatalf("%s %s (Accept: %s) returned %d, want %d", tc.method, tc.path, tc.accept, w.Code, tc.wantStatus)
		}
		if got := decodeErrorMessage(t, w); got != tc.wantMessage {
			t.Fatalf("%s %s message = %q, want %q", tc.method, tc.path, got, tc.wantMessage)
		}
	}

	// 3. When text/html is primary, HTML localized error rendering continues unchanged.
	wHTML := sendReq(http.MethodGet, "/_/missing", "text/html, "+listingType)
	if wHTML.Code != http.StatusNotFound || wHTML.Header().Get("Content-Type") != htmlType || !strings.Contains(wHTML.Body.String(), "找不到请求的资源。") {
		t.Fatalf("Expected localized HTML error when text/html is primary, got %d %q %s",
			wHTML.Code, wHTML.Header().Get("Content-Type"), wHTML.Body.String())
	}
}

type streamBody struct {
	remaining   int
	largestRead int
	closed      bool
}

func (b *streamBody) Read(buffer []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.EOF
	}
	count := min(len(buffer), b.remaining)
	b.remaining -= count
	b.largestRead = max(b.largestRead, count)
	clear(buffer[:count])
	return count, nil
}

func (b *streamBody) Close() error {
	b.closed = true
	return nil
}

type streamWriter struct {
	header http.Header
	status int
	write  func([]byte) (int, error)
}

func (w *streamWriter) Header() http.Header            { return w.header }
func (w *streamWriter) WriteHeader(status int)         { w.status = status }
func (w *streamWriter) Write(data []byte) (int, error) { return w.write(data) }
