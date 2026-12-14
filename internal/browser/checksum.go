package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	maxChecksumFileBytes   = 64 * 1024
	maxChecksumFilesPerDir = 16
)

var exactChecksumFilenames = map[string]struct{}{
	// SHA{1,256,512}{SUM,SUMS}
	"SHA1SUM":    {},
	"SHA1SUMS":   {},
	"SHA256SUM":  {},
	"SHA256SUMS": {},
	"SHA512SUM":  {},
	"SHA512SUMS": {},

	// sha{1,256,512}{,sum,sums}.txt
	"sha1.txt":       {},
	"sha1sum.txt":    {},
	"sha1sums.txt":   {},
	"sha256.txt":     {},
	"sha256sum.txt":  {},
	"sha256sums.txt": {},
	"sha512.txt":     {},
	"sha512sum.txt":  {},
	"sha512sums.txt": {},

	// SHA{1,256,512}{,SUM,SUMS}.txt
	"SHA1.txt":       {},
	"SHA1SUM.txt":    {},
	"SHA1SUMS.txt":   {},
	"SHA256.txt":     {},
	"SHA256SUM.txt":  {},
	"SHA256SUMS.txt": {},
	"SHA512.txt":     {},
	"SHA512SUM.txt":  {},
	"SHA512SUMS.txt": {},
}

var checksumFileSuffixes = []string{
	".sha1", ".sha1sum", ".sha1sums",
	".sha256", ".sha256sum", ".sha256sums",
	".sha512", ".sha512sum", ".sha512sums",
}

// isChecksumFilename reports whether name matches a recognized checksum file pattern.
// Matching is intentionally case-sensitive and hardcoded:
//   - SHA{1,256,512}{SUM,SUMS}
//   - *.sha{1,256,512}{,sum,sums}
//   - sha{1,256,512}{,sum,sums}.txt
//   - SHA{1,256,512}{,SUM,SUMS}.txt
func isChecksumFilename(name string) bool {
	if _, ok := exactChecksumFilenames[name]; ok {
		return true
	}
	for _, suffix := range checksumFileSuffixes {
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

type checksumBlock struct {
	Name         string
	Href         string
	DownloadHref string
	Content      string
}

func (h *Handler) loadChecksums(ctx context.Context, entries []entry) []checksumBlock {
	cd, hasCache := h.drive.(cachedDrive)
	var blocks []checksumBlock
	for _, item := range entries {
		if len(blocks) >= maxChecksumFilesPerDir {
			break
		}
		if item.Type != "file" || item.id == "" || !isChecksumFilename(item.Name) {
			continue
		}
		if item.Size != nil && *item.Size > maxChecksumFileBytes {
			continue
		}
		var content string
		var ok bool
		if hasCache {
			content, ok = cd.ReadChecksum(ctx, item.id, item.modifiedTime, func(c context.Context) (string, bool, error) {
				return h.readChecksumFile(c, item.id)
			})
		} else {
			content, ok, _ = h.readChecksumFile(ctx, item.id)
		}
		if !ok {
			continue
		}
		blocks = append(blocks, checksumBlock{
			Name:         item.Name,
			Href:         item.Href,
			DownloadHref: item.DownloadHref,
			Content:      content,
		})
	}
	return blocks
}

func (h *Handler) readChecksumFile(ctx context.Context, id string) (string, bool, error) {
	resp, err := h.drive.Download(ctx, id, "")
	if err != nil {
		return "", false, err
	}
	if resp == nil {
		return "", false, errors.New("Empty upstream checksum response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("Upstream checksum status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumFileBytes+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > maxChecksumFileBytes || !utf8.Valid(data) {
		return "", false, nil
	}
	content := strings.TrimRight(string(data), "\r\n")
	if strings.TrimSpace(content) == "" {
		return "", false, nil
	}
	return content, true, nil
}
