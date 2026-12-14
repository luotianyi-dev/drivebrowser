package browser

import (
	"net/http"
	"net/url"
	"strings"

	"drivebrowser/internal/config"
)

const downloadDomainCookie = "drivebrowser_download_domain"

type downloadDomainOption struct {
	Value    string
	Label    string
	Prefix   string
	Selected bool
}

func normalizeConfiguredDomains(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		normalized, ok := config.ParseDownloadDomain(item)
		if !ok {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func resolveDownloadDomains(configured []string, r *http.Request, currentOrigin string) ([]downloadDomainOption, string) {
	if len(configured) == 0 {
		return nil, ""
	}
	currentScheme, currentHost, ok := strings.Cut(currentOrigin, "://")
	if !ok || currentHost == "" {
		return nil, ""
	}
	currentScheme = strings.ToLower(currentScheme)
	currentHost = strings.ToLower(currentHost)

	options := make([]downloadDomainOption, 0, len(configured)+1)
	currentIdx := -1
	for _, item := range configured {
		scheme, host, hasScheme := strings.Cut(item, "://")
		var isCurrent bool
		var prefix string
		if hasScheme {
			isCurrent = scheme == currentScheme && host == currentHost
			prefix = item
		} else {
			isCurrent = item == currentHost
			prefix = "//" + item
		}
		if isCurrent {
			prefix = ""
			if currentIdx == -1 {
				currentIdx = len(options)
			}
		}
		options = append(options, downloadDomainOption{
			Value:  item,
			Label:  item,
			Prefix: prefix,
		})
	}
	if currentIdx == -1 {
		options = append([]downloadDomainOption{{
			Value:  currentHost,
			Label:  currentHost,
			Prefix: "",
		}}, options...)
		currentIdx = 0
	}
	if len(options) <= 1 {
		return nil, ""
	}

	selectedIdx := currentIdx
	if cookie, err := r.Cookie(downloadDomainCookie); err == nil && cookie.Value != "" {
		if decoded, err := url.PathUnescape(cookie.Value); err == nil {
			if normalized, ok := config.ParseDownloadDomain(decoded); ok {
				for i, opt := range options {
					if opt.Value == normalized {
						selectedIdx = i
						break
					}
				}
			}
		}
	}
	options[selectedIdx].Selected = true
	return options, options[selectedIdx].Prefix
}
