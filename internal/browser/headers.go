package browser

import (
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const (
	htmlType    = "text/html; charset=utf-8"
	listingType = "application/prs.drivebrowser-fs-content+json"
	jsonMedia   = "application/json"
	jsonType    = "application/json; charset=utf-8"
)

func requestOrigin(r *http.Request) string {
	scheme, host := forwardedOrigin(r.Header.Values("Forwarded"))
	if scheme == "" {
		proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
		scheme = usableScheme(strings.TrimSpace(proto))
	}
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	if host == "" {
		host = usableHost(r.Host)
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func forwardedOrigin(values []string) (scheme, host string) {
	if len(values) == 0 {
		return "", ""
	}
	first, _, _ := cutHeader(values[0], ',')
	seenProto, seenHost := false, false
	for part := range headerParts(first, ';') {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(key) {
		case "proto":
			if seenProto {
				scheme = ""
			} else {
				scheme = usableScheme(forwardedValue(value))
				seenProto = true
			}
		case "host":
			if seenHost {
				host = ""
			} else {
				host = usableHost(forwardedValue(value))
				seenHost = true
			}
		}
	}
	return scheme, host
}

func forwardedValue(value string) string {
	if !strings.HasPrefix(value, `"`) {
		for _, ch := range value {
			if !strings.ContainsRune("!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", ch) {
				return ""
			}
		}
		return value
	}
	if len(value) < 2 || value[len(value)-1] != '"' {
		return ""
	}
	var decoded strings.Builder
	for i := 1; i < len(value)-1; i++ {
		ch := value[i]
		switch ch {
		case '"':
			return ""
		case '\\':
			i++
			if i == len(value)-1 {
				return ""
			}
			ch = value[i]
		}
		if ch < ' ' && ch != '\t' || ch == 0x7f {
			return ""
		}
		decoded.WriteByte(ch)
	}
	return decoded.String()
}

func usableScheme(scheme string) string {
	scheme = strings.ToLower(scheme)
	if scheme == "http" || scheme == "https" {
		return scheme
	}
	return ""
}

func usableHost(host string) string {
	if host == "" || strings.ContainsAny(host, "@/?#\\<>") {
		return ""
	}
	parsed, err := url.Parse("http://" + host)
	if err != nil || parsed.Hostname() == "" || strings.HasSuffix(host, ":") || parsed.Host != host {
		return ""
	}
	if strings.HasPrefix(host, "[") {
		address, err := netip.ParseAddr(parsed.Hostname())
		if err != nil || !address.Is6() {
			return ""
		}
	} else if strings.ContainsAny(parsed.Hostname(), ":[]") {
		return ""
	}
	return host
}

func cutHeader(value string, delimiter byte) (string, string, bool) {
	quoted := false
	for i := 0; i < len(value); i++ {
		switch ch := value[i]; {
		case ch == '"':
			quoted = !quoted
		case quoted && ch == '\\':
			i++
		case !quoted && ch == delimiter:
			return value[:i], value[i+1:], true
		}
	}
	return value, "", false
}

func headerParts(value string, delimiter byte) func(func(string) bool) {
	return func(yield func(string) bool) {
		for {
			part, rest, found := cutHeader(value, delimiter)
			if !yield(part) || !found {
				return
			}
			value = rest
		}
	}
}

type preference struct {
	quality  int
	typeRank int
	params   int
	position int
}

func (p preference) moreSpecific(other preference) bool {
	return p.typeRank > other.typeRank || p.typeRank == other.typeRank && p.params > other.params
}

func primaryAccept(values []string) string {
	bestRange := ""
	bestQuality := 0
	bestSpecificity := -1
	for _, line := range values {
		for raw := range headerParts(line, ',') {
			mediaRange, _, quality := parseMediaRange(raw)
			if mediaRange == "" || quality <= 0 {
				continue
			}
			specificity := mediaSpecificity(mediaRange)
			if quality > bestQuality || (quality == bestQuality && specificity > bestSpecificity) {
				bestRange = mediaRange
				bestQuality = quality
				bestSpecificity = specificity
			}
		}
	}
	return bestRange
}

func mediaSpecificity(mediaRange string) int {
	if mediaRange == "*/*" {
		return 0
	}
	if strings.HasSuffix(mediaRange, "/*") {
		return 1
	}
	return 2
}

func negotiate(values []string) string {
	if len(values) == 0 {
		return htmlType
	}
	if primaryAccept(values) == jsonMedia {
		return ""
	}
	html := preference{typeRank: -1}
	data := preference{typeRank: -1}
	position := 0
	for _, line := range values {
		for raw := range headerParts(line, ',') {
			mediaRange, params, quality := parseMediaRange(raw)
			updatePreference(&html, "text/html", "utf-8", mediaRange, params, quality, position)
			updatePreference(&data, listingType, "", mediaRange, params, quality, position)
			position++
		}
	}
	switch {
	case html.quality == 0 && data.quality == 0:
		return ""
	case data.quality > html.quality:
		return listingType
	case data.quality < html.quality:
		return htmlType
	case data.moreSpecific(html):
		return listingType
	case html.moreSpecific(data):
		return htmlType
	case data.typeRank == 2 && data.position < html.position:
		return listingType
	default:
		return htmlType
	}
}

func parseMediaRange(raw string) (string, map[string]string, int) {
	mediaAndParams := strings.TrimSpace(raw)
	quality := 1000
	offset := 0
	for part := range headerParts(mediaAndParams, ';') {
		if offset != 0 {
			key, value, ok := strings.Cut(part, "=")
			if strings.EqualFold(strings.TrimSpace(key), "q") {
				quality = -1
				if ok {
					quality = parseQuality(strings.TrimSpace(value))
				}
				mediaAndParams = mediaAndParams[:offset-1]
				break
			}
		}
		offset += len(part) + 1
	}
	mediaRange, params, err := mime.ParseMediaType(mediaAndParams)
	if err != nil || quality < 0 {
		return "", nil, 0
	}
	return mediaRange, params, quality
}

func parseQuality(value string) int {
	whole, fraction, _ := strings.Cut(value, ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return -1
	}
	for _, digit := range fraction {
		if digit < '0' || digit > '9' || whole == "1" && digit != '0' {
			return -1
		}
	}
	if whole == "1" {
		return 1000
	}
	quality, _ := strconv.Atoi(fraction + strings.Repeat("0", 3-len(fraction)))
	return quality
}

func updatePreference(current *preference, representation, charset, mediaRange string, params map[string]string, quality, position int) {
	for key, value := range params {
		if key != "charset" || charset == "" || !strings.EqualFold(value, charset) {
			return
		}
	}
	mediaType, _, _ := strings.Cut(representation, "/")
	var rank int
	switch mediaRange {
	case representation:
		rank = 2
	case mediaType + "/*":
		rank = 1
	case "*/*":
		rank = 0
	default:
		return
	}
	candidate := preference{quality, rank, len(params), position}
	if candidate.moreSpecific(*current) || rank == current.typeRank && candidate.params == current.params && quality > current.quality {
		*current = candidate
	}
}
