package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

const (
	FolderMIME      = "application/vnd.google-apps.folder"
	fileFields      = "id,name,mimeType,size,md5Checksum,modifiedTime,trashed,capabilities(canDownload)"
	rateLimitHeader = "X-Drivebrowser-Rate-Limit-Reason"
)

type Item struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	MIMEType     string    `json:"mimeType"`
	Size         *int64    `json:"size,string"`
	MD5Checksum  string    `json:"md5Checksum,omitempty"`
	ModifiedTime time.Time `json:"modifiedTime"`
	Trashed      bool      `json:"trashed"`
	Capabilities struct {
		CanDownload *bool `json:"canDownload"`
	} `json:"capabilities"`
}

type Client struct {
	service  *drive.Service
	http     *http.Client
	root     Item
	sharedID string
}

func New(ctx context.Context, credentials []byte, subject, rootID string) (*Client, error) {
	return newClient(ctx, credentials, subject, rootID, http.DefaultTransport)
}

func newClient(ctx context.Context, credentials []byte, subject, rootID string, transport http.RoundTripper) (*Client, error) {
	config, err := google.JWTConfigFromJSON(credentials, drive.DriveReadonlyScope)
	if err != nil || config.Email == "" || len(config.PrivateKey) == 0 {
		return nil, errors.New("Invalid Google Service Account JSON credentials")
	}
	config.Subject = subject
	config.TokenURL = google.Endpoint.TokenURL

	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	tokenClient := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: noRedirect}
	authContext := context.WithValue(ctx, oauth2.HTTPClient, tokenClient)
	token, err := config.TokenSource(authContext).Token()
	if rejectedScope(err) {
		config.Scopes = []string{drive.DriveScope}
		token, err = config.TokenSource(authContext).Token()
		if err == nil && token.Valid() {
			slog.Info("Using the full Google Drive OAuth scope after the read-only scope was rejected")
		}
	}
	if err != nil || !token.Valid() {
		return nil, errors.New("Could not authenticate to Google Drive")
	}

	// The token source must outlive the startup request so it can refresh credentials.
	source := oauth2.ReuseTokenSource(token, config.TokenSource(context.WithoutCancel(authContext)))
	httpClient := &http.Client{
		Transport:     &oauth2.Transport{Source: source, Base: driveTransport{transport}},
		CheckRedirect: noRedirect,
	}
	service, err := drive.NewService(ctx, option.WithHTTPClient(httpClient))
	if err != nil {
		return nil, errors.New("Could not initialize the Google Drive client")
	}
	root, err := service.Files.Get(rootID).SupportsAllDrives(true).
		Fields("id,name,mimeType,trashed,driveId").Context(ctx).Do()
	if err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) {
			return nil, fmt.Errorf("Could not verify the configured Google Drive root (upstream HTTP %d)", apiErr.Code)
		}
		return nil, errors.New("Could not verify the configured Google Drive root")
	}
	if root.Id == "" || root.MimeType != FolderMIME || root.Trashed {
		return nil, errors.New("The configured Google Drive root must be an accessible, non-trashed folder")
	}
	return &Client{
		service:  service,
		http:     httpClient,
		root:     Item{ID: root.Id, Name: root.Name, MIMEType: root.MimeType},
		sharedID: root.DriveId,
	}, nil
}

func rejectedScope(err error) bool {
	var response *oauth2.RetrieveError
	if !errors.As(err, &response) || response.Response == nil {
		return false
	}
	switch response.Response.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
	default:
		return false
	}
	code := response.ErrorCode
	if code == "" {
		// The JWT token source can leave the OAuth error code in the response body.
		var body struct {
			Code string `json:"error"`
		}
		if err := json.Unmarshal(response.Body, &body); err != nil {
			return false
		}
		code = body.Code
	}
	return code == "unauthorized_client" || code == "invalid_scope" || code == "access_denied"
}

type driveTransport struct{ http.RoundTripper }

func (t driveTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.RoundTripper.RoundTrip(request)
	if err == nil && (response.StatusCode < 200 || response.StatusCode >= 300) {
		if response.StatusCode == http.StatusForbidden && response.Body != nil {
			if reason := readRateLimitReason(response.Body); reason != "" {
				if response.Header == nil {
					response.Header = make(http.Header)
				}
				response.Header.Set(rateLimitHeader, reason)
			}
		}
		// The generated client buffers error bodies. Only the status and headers are needed.
		if response.Body != nil {
			response.Body.Close()
		}
		response.Body = http.NoBody
		response.ContentLength = 0
	}
	return response, err
}

func readRateLimitReason(body io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil || len(data) == 0 {
		return ""
	}
	var payload struct {
		Error struct {
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return ""
	}
	for _, item := range payload.Error.Errors {
		if canonical := canonicalRateLimitReason(item.Reason); canonical != "" {
			return canonical
		}
	}
	return ""
}

func canonicalRateLimitReason(reason string) string {
	switch reason {
	case "rateLimitExceeded":
		return "rateLimitExceeded"
	case "userRateLimitExceeded":
		return "userRateLimitExceeded"
	case "downloadQuotaExceeded":
		return "downloadQuotaExceeded"
	case "sharingRateLimitExceeded":
		return "sharingRateLimitExceeded"
	case "quotaExceeded":
		return "quotaExceeded"
	default:
		return ""
	}
}

func upstreamAPIError(response *http.Response) error {
	apiErr := &googleapi.Error{Code: response.StatusCode}
	if response.StatusCode == http.StatusForbidden {
		reason := canonicalRateLimitReason(response.Header.Get(rateLimitHeader))
		if reason == "" && response.Body != nil && response.Body != http.NoBody {
			reason = readRateLimitReason(response.Body)
		}
		if reason != "" {
			apiErr.Errors = []googleapi.ErrorItem{{Reason: reason}}
		}
	}
	return apiErr
}

// IsRateLimitError reports whether err represents an upstream Google Drive
// HTTP 429 or quota/rate-limit HTTP 403 response.
func IsRateLimitError(err error) bool {
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.Code == http.StatusTooManyRequests {
		return true
	}
	if apiErr.Code == http.StatusForbidden {
		for _, item := range apiErr.Errors {
			if canonicalRateLimitReason(item.Reason) != "" {
				return true
			}
		}
	}
	return false
}

func (c *Client) Root() Item { return c.root }

func (c *Client) Children(ctx context.Context, parentID, exactName string) ([]Item, error) {
	pageSize := "1000"
	if exactName != "" {
		pageSize = "100"
	}
	query := url.Values{
		"q":                 {"'" + quoteQuery(parentID) + "' in parents and trashed = false"},
		"fields":            {"nextPageToken,incompleteSearch,files(" + fileFields + ")"},
		"spaces":            {"drive"},
		"corpora":           {"user"},
		"supportsAllDrives": {"true"},
		"pageSize":          {pageSize},
	}
	if c.sharedID != "" {
		query.Set("corpora", "drive")
		query.Set("driveId", c.sharedID)
		query.Set("includeItemsFromAllDrives", "true")
	}
	if exactName != "" {
		query.Set("q", query.Get("q")+" and name = '"+quoteQuery(exactName)+"'")
	}

	var items []Item
	for {
		page, err := c.listPage(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Files {
			if !item.Trashed && (exactName == "" || item.Name == exactName) {
				items = append(items, item)
			}
		}
		if page.NextPageToken == "" {
			return items, nil
		}
		query.Set("pageToken", page.NextPageToken)
	}
}

var queryEscaper = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

func quoteQuery(value string) string { return queryEscaper.Replace(value) }

type listPage struct {
	Files            []Item `json:"files"`
	NextPageToken    string `json:"nextPageToken"`
	IncompleteSearch bool   `json:"incompleteSearch"`
}

func (c *Client) listPage(ctx context.Context, query url.Values) (listPage, error) {
	// The generated File struct collapses missing size and a known zero to the same value.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.service.BasePath+"files?"+query.Encode(), nil)
	if err != nil {
		return listPage{}, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return listPage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return listPage{}, upstreamAPIError(response)
	}
	var page listPage
	if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
		return listPage{}, err
	}
	if page.IncompleteSearch {
		return listPage{}, errors.New("Google Drive returned an incomplete search")
	}
	return page, nil
}

func (c *Client) Get(ctx context.Context, id string) (Item, error) {
	query := url.Values{
		"fields":            {fileFields},
		"supportsAllDrives": {"true"},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.service.BasePath+"files/"+url.PathEscape(id)+"?"+query.Encode(), nil)
	if err != nil {
		return Item{}, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return Item{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Item{}, upstreamAPIError(response)
	}
	var item Item
	if err := json.NewDecoder(response.Body).Decode(&item); err != nil {
		return Item{}, err
	}
	return item, nil
}

func (c *Client) Download(ctx context.Context, id, byteRange string) (*http.Response, error) {
	call := c.service.Files.Get(id).SupportsAllDrives(true).Context(ctx)
	if byteRange != "" {
		call.Header().Set("Range", byteRange)
	}
	return call.Download()
}

func (c *Client) Export(ctx context.Context, id, format string) (*http.Response, error) {
	return c.service.Files.Export(id, format).Context(ctx).Download()
}
