package browser

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"drivebrowser/internal/cache"
	"drivebrowser/internal/gdrive"
	"github.com/bmatcuk/doublestar/v4"
)

const browsePrefix = "/_"

var (
	errNotFound = errors.New("Item not found")
	errConflict = errors.New("Multiple Google Drive items have the same name at this path")
)

type Drive interface {
	Root() gdrive.Item
	Children(ctx context.Context, parentID, exactName string) ([]gdrive.Item, error)
	Download(ctx context.Context, id, byteRange string) (*http.Response, error)
	Export(ctx context.Context, id, format string) (*http.Response, error)
}

type cachedDrive interface {
	Directory(ctx context.Context, folderID, relPath string) (cache.CachedDir, error)
	ReadChecksum(ctx context.Context, fileID string, modifiedTime time.Time, loader func(context.Context) (string, bool, error)) (string, bool)
	CheckFileDownloadBlock(ctx context.Context, fileID string) (bool, int)
	MarkFileDownloadBlocked(ctx context.Context, fileID string) int
	StartFileRefresh(parentID, parentRelPath, fileID string) *cache.FileRefresh
}

type resolvedPath struct {
	item          gdrive.Item
	parentID      string
	parentRelPath string
	kind          resourceType
}

type resourceType struct {
	kind      string
	format    string
	extension string
}

var officeTypes = map[string]resourceType{
	"application/vnd.google-apps.document":     {"google-docs", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx"},
	"application/vnd.google-apps.spreadsheet":  {"google-sheets", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xlsx"},
	"application/vnd.google-apps.presentation": {"google-slides", "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".pptx"},
}

func (h *Handler) classify(item gdrive.Item) resourceType {
	if item.Trashed || !addressable(item.Name) {
		return resourceType{}
	}
	if item.MIMEType == gdrive.FolderMIME {
		return resourceType{kind: "folder"}
	}
	if canDownload := item.Capabilities.CanDownload; canDownload != nil && !*canDownload {
		return resourceType{}
	}
	if strings.HasPrefix(item.MIMEType, "application/vnd.google-apps.") {
		if h.officeExport {
			return officeTypes[item.MIMEType]
		}
		return resourceType{}
	}
	return resourceType{kind: "file"}
}

func (h *Handler) resolve(ctx context.Context, names []string) (resolvedPath, error) {
	item := h.drive.Root()
	kind := resourceType{kind: "folder"}
	cd, hasCache := h.drive.(cachedDrive)
	var parentID, parentRelPath string
	for i, name := range names {
		childRelPath := strings.Join(names[:i+1], "/")
		if kind.kind != "folder" || matches(h.disallow, childRelPath) {
			return resolvedPath{}, errNotFound
		}
		parentID = item.ID
		parentRelPath = strings.Join(names[:i], "/")

		var items []gdrive.Item
		if hasCache {
			dir, err := cd.Directory(ctx, parentID, parentRelPath)
			if err != nil {
				return resolvedPath{}, err
			}
			for _, child := range dir.Children {
				if !child.Item.Trashed && child.Item.Name == name {
					items = append(items, child.Item)
				}
			}
		} else {
			var err error
			items, err = h.drive.Children(ctx, parentID, name)
			if err != nil {
				return resolvedPath{}, err
			}
		}
		switch len(items) {
		case 0:
			return resolvedPath{}, errNotFound
		case 1:
			item = items[0]
		default:
			return resolvedPath{}, errConflict
		}
		kind = h.classify(item)
		if kind.kind == "" {
			return resolvedPath{}, errNotFound
		}
	}
	return resolvedPath{
		item:          item,
		parentID:      parentID,
		parentRelPath: parentRelPath,
		kind:          kind,
	}, nil
}

type entry struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	Size       *int64 `json:"size"`
	ModifiedAt int64  `json:"modifiedAt"`
	Path       string `json:"path"`
	URL        string `json:"url"`

	Href         string `json:"-"`
	DownloadHref string `json:"-"`
	Icon         string `json:"-"`
	id           string
	modifiedTime time.Time
}

var extensionIcons = map[string]string{
	// Office documents
	".doc":  "doc",
	".docx": "doc",
	".odt":  "doc",
	".rtf":  "doc",

	// Spreadsheets
	".xls":  "sheet",
	".xlsx": "sheet",
	".ods":  "sheet",
	".csv":  "sheet",
	".tsv":  "sheet",

	// Presentations
	".ppt":  "slides",
	".pptx": "slides",
	".odp":  "slides",
	".key":  "slides",

	// Code & configuration
	".json":       "code",
	".jsonc":      "code",
	".yaml":       "code",
	".yml":        "code",
	".toml":       "code",
	".xml":        "code",
	".ini":        "code",
	".conf":       "code",
	".cfg":        "code",
	".env":        "code",
	".properties": "code",
	".go":         "code",
	".py":         "code",
	".js":         "code",
	".mjs":        "code",
	".cjs":        "code",
	".ts":         "code",
	".mts":        "code",
	".cts":        "code",
	".jsx":        "code",
	".tsx":        "code",
	".html":       "code",
	".htm":        "code",
	".css":        "code",
	".scss":       "code",
	".sass":       "code",
	".less":       "code",
	".sh":         "code",
	".bash":       "code",
	".zsh":        "code",
	".fish":       "code",
	".ps1":        "code",
	".bat":        "code",
	".cmd":        "code",
	".c":          "code",
	".h":          "code",
	".cc":         "code",
	".cpp":        "code",
	".cxx":        "code",
	".hpp":        "code",
	".rs":         "code",
	".java":       "code",
	".kt":         "code",
	".kts":        "code",
	".swift":      "code",
	".rb":         "code",
	".php":        "code",
	".lua":        "code",
	".pl":         "code",
	".r":          "code",
	".scala":      "code",
	".dart":       "code",
	".zig":        "code",
	".sql":        "code",
	".graphql":    "code",
	".gql":        "code",
	".proto":      "code",
	".dockerfile": "code",
	".tf":         "code",
	".hcl":        "code",
	".nix":        "code",
	".vue":        "code",
	".svelte":     "code",
	".astro":      "code",

	// Video
	".mp4":  "video",
	".mkv":  "video",
	".mov":  "video",
	".avi":  "video",
	".webm": "video",
	".flv":  "video",
	".wmv":  "video",
	".m4v":  "video",
	".mpg":  "video",
	".mpeg": "video",
	".3gp":  "video",
	".ogv":  "video",

	// Audio
	".mp3":  "audio",
	".wav":  "audio",
	".flac": "audio",
	".aac":  "audio",
	".ogg":  "audio",
	".oga":  "audio",
	".m4a":  "audio",
	".opus": "audio",
	".wma":  "audio",
	".aiff": "audio",
	".aif":  "audio",
	".mid":  "audio",
	".midi": "audio",

	// Archives
	".zip":  "archive",
	".tar":  "archive",
	".gz":   "archive",
	".tgz":  "archive",
	".bz2":  "archive",
	".tbz2": "archive",
	".xz":   "archive",
	".txz":  "archive",
	".7z":   "archive",
	".rar":  "archive",
	".zst":  "archive",
	".lz4":  "archive",
	".lz":   "archive",
	".cab":  "archive",
	".jar":  "archive",
	".war":  "archive",
	".apk":  "archive",
	".deb":  "archive",
	".rpm":  "archive",
	".dmg":  "archive",
	".iso":  "archive",
}

func iconForEntry(kind, name string) string {
	switch kind {
	case "folder":
		return "folder"
	case "google-docs":
		return "doc"
	case "google-sheets":
		return "sheet"
	case "google-slides":
		return "slides"
	}
	if kind == "file" && isChecksumFilename(name) {
		return "checksum"
	}
	if icon, ok := extensionIcons[strings.ToLower(path.Ext(name))]; ok {
		return icon
	}
	return "file"
}

func (e entry) SizeAttr() string {
	if e.Size == nil {
		return ""
	}
	return strconv.FormatInt(*e.Size, 10)
}

func (h *Handler) entries(ctx context.Context, parentID string, names []string, origin string) ([]entry, error) {
	relPath := strings.Join(names, "/")
	var children []cache.CachedChild
	if cd, ok := h.drive.(cachedDrive); ok {
		dir, err := cd.Directory(ctx, parentID, relPath)
		if err != nil {
			return nil, err
		}
		children = dir.Children
	} else {
		items, err := h.drive.Children(ctx, parentID, "")
		if err != nil {
			return nil, err
		}
		children = make([]cache.CachedChild, len(items))
		for i, item := range items {
			children[i] = cache.CachedChild{Item: item}
		}
	}

	entries := make([]entry, 0, len(children))
	parentPath := relPath
	if parentPath != "" {
		parentPath += "/"
	}
	parentURL := browseURL(names, true)
	for _, child := range children {
		item := child.Item
		itemPath := parentPath + item.Name
		kind := h.classify(item).kind
		if kind == "" || matches(h.disallow, itemPath) || matches(h.mask, itemPath) {
			continue
		}
		href := parentURL + url.PathEscape(item.Name)
		size := item.Size
		switch {
		case kind == "folder":
			itemPath += "/"
			href += "/"
			size = child.TotalSize
		case strings.HasPrefix(item.MIMEType, "application/vnd.google-apps."):
			size = nil
		}
		if size != nil && *size < 0 {
			size = nil
		}
		entries = append(entries, entry{
			Type:         kind,
			Name:         item.Name,
			Size:         size,
			ModifiedAt:   item.ModifiedTime.Unix(),
			Path:         "/" + itemPath,
			URL:          origin + href,
			Href:         href,
			DownloadHref: href,
			Icon:         iconForEntry(kind, item.Name),
			id:           item.ID,
			modifiedTime: item.ModifiedTime,
		})
	}
	return entries, nil
}

func browseURL(names []string, folder bool) string {
	var path strings.Builder
	path.WriteString(browsePrefix)
	for _, name := range names {
		path.WriteByte('/')
		path.WriteString(url.PathEscape(name))
	}
	if folder {
		path.WriteByte('/')
	}
	return path.String()
}

func parseNames(escapedPath string) ([]string, error) {
	remainder := strings.TrimPrefix(escapedPath, browsePrefix+"/")
	if remainder == "" {
		return nil, nil
	}
	names := strings.Split(strings.TrimSuffix(remainder, "/"), "/")
	for i, name := range names {
		decoded, err := url.PathUnescape(name)
		if err != nil || !addressable(decoded) {
			return nil, errNotFound
		}
		names[i] = decoded
	}
	return names, nil
}

func addressable(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, 0)
}

func matches(patterns []string, path string) bool {
	for _, pattern := range patterns {
		if doublestar.MatchUnvalidated(pattern, path) {
			return true
		}
	}
	return false
}
