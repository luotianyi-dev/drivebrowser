package gdrive

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/oauth2/google"
	"golang.org/x/oauth2/jws"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testServiceAccount(t *testing.T) ([]byte, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "service@example.test",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return credentials, key
}

func TestAuthenticatedDriveRequests(t *testing.T) {
	credentials, key := testServiceAccount(t)
	for _, tc := range []struct {
		name     string
		subject  string
		sharedID string
		corpus   string
		root     string
	}{
		{"Direct My Drive", "", "", "user", "folder"},
		{"Direct Shared Drive root", "", "shared", "drive", "shared"},
		{"Delegated Shared Drive subfolder", "user@example.test", "shared", "drive", "folder"},
		{"Delegated My Drive", "user@example.test", "", "user", "folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotToken, gotRoot, gotDownload, gotExport bool
			var listPages int
			transport := transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == google.Endpoint.TokenURL {
					gotToken = true
					if r.Method != http.MethodPost || r.ParseForm() != nil {
						t.Fatal("Invalid OAuth token request")
					}
					assertion := r.Form.Get("assertion")
					claim, err := jws.Decode(assertion)
					if err != nil || jws.Verify(assertion, &key.PublicKey) != nil || claim.Iss != "service@example.test" ||
						claim.Sub != tc.subject || claim.Scope != drive.DriveReadonlyScope || claim.Aud != google.Endpoint.TokenURL {
						t.Fatal("Incorrect Service Account assertion")
					}
					return testResponse(200, `{"access_token":"mock-token","token_type":"Bearer","expires_in":3600}`), nil
				}
				if r.URL.Host != "www.googleapis.com" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer mock-token" {
					t.Fatal("Incorrect Drive API request")
				}
				query := r.URL.Query()
				switch r.URL.Path {
				case "/drive/v3/files/configured":
					gotRoot = true
					if query.Get("supportsAllDrives") != "true" || !strings.Contains(query.Get("fields"), "driveId") {
						t.Errorf("Root request missing Shared Drive support: %v", query)
					}
					return testResponse(200, `{"id":"`+tc.root+`","name":"Root","mimeType":"`+FolderMIME+`","driveId":"`+tc.sharedID+`"}`), nil
				case "/drive/v3/files":
					listPages++
					if query.Get("driveId") != tc.sharedID || query.Get("corpora") != tc.corpus || query.Get("supportsAllDrives") != "true" ||
						(query.Get("includeItemsFromAllDrives") == "true") != (tc.sharedID != "") ||
						query.Get("q") != "'"+tc.root+`' in parents and trashed = false and name = 'it\'s\\here'` {
						t.Errorf("Incorrect children query: %v", query)
					}
					if query.Get("pageToken") == "" {
						return testResponse(200, `{"files":[],"nextPageToken":"next"}`), nil
					}
					if query.Get("pageToken") != "next" {
						t.Fatal("Incorrect continuation token")
					}
					return testResponse(200, `{"files":[{"id":"file","name":"it's\\here","size":"0","modifiedTime":"2026-11-27T12:00:00.999Z","capabilities":{"canDownload":false}},{"id":"second","name":"it's\\here"},{"id":"gone","name":"it's\\here","trashed":true}]}`), nil
				case "/drive/v3/files/file":
					gotDownload = true
					if query.Get("alt") != "media" || query.Get("supportsAllDrives") != "true" || r.Header.Get("Range") != "bytes=1-2" {
						t.Errorf("Incorrect download query: %v, range %q", query, r.Header.Get("Range"))
					}
					return testResponse(206, "ok"), nil
				case "/drive/v3/files/second/export":
					gotExport = true
					if query.Get("mimeType") != "application/test" || r.Header.Get("Range") != "" {
						t.Errorf("Incorrect export query: %v", query)
					}
					return testResponse(200, "export"), nil
				default:
					t.Fatalf("Unexpected endpoint: %v", r.URL)
					return nil, nil
				}
			})
			startup, cancel := context.WithCancel(t.Context())
			client, err := newClient(startup, credentials, tc.subject, "configured", transport)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			if client.Root().ID != tc.root {
				t.Fatalf("Unexpected root: %+v", client.Root())
			}
			items, err := client.Children(t.Context(), client.Root().ID, `it's\here`)
			if err != nil || len(items) != 2 || items[0].Size == nil || *items[0].Size != 0 || items[1].Size != nil ||
				items[0].Capabilities.CanDownload == nil || *items[0].Capabilities.CanDownload || items[1].Capabilities.CanDownload != nil {
				t.Fatalf("Incorrectly decoded paginated metadata: %+v, %v", items, err)
			}
			for _, tc := range []struct {
				call   func() (*http.Response, error)
				status int
				body   string
			}{
				{func() (*http.Response, error) { return client.Download(t.Context(), "file", "bytes=1-2") }, 206, "ok"},
				{func() (*http.Response, error) { return client.Export(t.Context(), "second", "application/test") }, 200, "export"},
			} {
				response, err := tc.call()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || response.StatusCode != tc.status || string(body) != tc.body {
					t.Errorf("Unexpected transfer: %d %q %v", response.StatusCode, body, err)
				}
			}
			if !gotToken || !gotRoot || !gotDownload || !gotExport || listPages != 2 {
				t.Fatal("Missing upstream requests")
			}
		})
	}
}

func TestScopeFallbackRefresh(t *testing.T) {
	credentials, _ := testServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		const subject = "user@example.test"
		var scopes []string
		transport := transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == google.Endpoint.TokenURL {
				if err := r.ParseForm(); err != nil {
					t.Fatal("Invalid OAuth request")
				}
				claim, err := jws.Decode(r.Form.Get("assertion"))
				if err != nil || claim.Sub != subject {
					t.Fatal("Invalid delegated assertion")
				}
				scopes = append(scopes, claim.Scope)
				if claim.Scope == drive.DriveReadonlyScope {
					return testResponse(http.StatusUnauthorized, `{"error":"unauthorized_client"}`), nil
				}
				return testResponse(http.StatusOK, `{"access_token":"mock-token","expires_in":60}`), nil
			}
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer mock-token" {
				t.Fatal("Unexpected Drive API request")
			}
			if r.URL.Path == "/drive/v3/files/root" {
				return testResponse(http.StatusOK, `{"id":"root","mimeType":"`+FolderMIME+`"}`), nil
			}
			return testResponse(http.StatusOK, `{"files":[]}`), nil
		})
		startup, cancel := context.WithCancel(t.Context())
		client, err := newClient(startup, credentials, subject, "root", transport)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if _, err := client.Children(t.Context(), "root", ""); err != nil {
			t.Fatal(err)
		}
		want := []string{drive.DriveReadonlyScope, drive.DriveScope, drive.DriveScope}
		if !slices.Equal(scopes, want) {
			t.Errorf("Got token scopes %v, want %v", scopes, want)
		}
	})
}

func TestScopeFallbackStopsAfterAuthorizationErrors(t *testing.T) {
	credentials, _ := testServiceAccount(t)
	const sentinel = "MOCK_CREDENTIAL_VALUE"
	for _, tc := range []struct {
		name          string
		tokenStatus   int
		tokenBody     string
		tokenRequests int
		rootRequests  int
	}{
		{"Network error", 0, "", 1, 0},
		{"Invalid grant", http.StatusBadRequest, `{"error":"invalid_grant","error_description":"` + sentinel + `"}`, 1, 0},
		{"Both scopes denied", http.StatusUnauthorized, `{"error":"unauthorized_client","error_description":"` + sentinel + `"}`, 2, 0},
		{"Drive permission denied", http.StatusOK, `{"access_token":"mock-token","expires_in":3600}`, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tokenRequests, rootRequests int
			transport := transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == google.Endpoint.TokenURL {
					tokenRequests++
					if tc.tokenStatus == 0 {
						return nil, errors.New(sentinel)
					}
					return testResponse(tc.tokenStatus, tc.tokenBody), nil
				}
				rootRequests++
				return testResponse(http.StatusForbidden, sentinel), nil
			})
			_, err := newClient(t.Context(), credentials, "user@example.test", "root", transport)
			if err == nil || strings.Contains(err.Error(), sentinel) {
				t.Fatalf("Expected a sanitized startup error, got %v", err)
			}
			if tokenRequests != tc.tokenRequests || rootRequests != tc.rootRequests {
				t.Errorf("Unexpected requests: %d OAuth, %d Drive", tokenRequests, rootRequests)
			}
		})
	}
}

func testResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDriveErrorsDoNotExposeCredentials(t *testing.T) {
	const sentinel = "MOCK_CREDENTIAL_VALUE"
	if _, err := newClient(t.Context(), []byte(sentinel), "", "root", nil); err == nil || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("Expected a redacted startup error, got %v", err)
	}
	client := &Client{
		service: &drive.Service{BasePath: "https://drive.example.test/"},
		http: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(sentinel))}, nil
		})},
	}
	_, err := client.Children(t.Context(), "root", "")
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != 403 || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("Expected a redacted upstream error, got %v", err)
	}
}

func TestClientGetSingleItemMetadata(t *testing.T) {
	client := &Client{
		service: &drive.Service{BasePath: "https://drive.example.test/"},
		http: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/files/zero-file":
				if r.URL.Query().Get("supportsAllDrives") != "true" || !strings.Contains(r.URL.Query().Get("fields"), "size") {
					t.Fatalf("Unexpected query on Get: %v", r.URL.Query())
				}
				return testResponse(200, `{"id":"zero-file","name":"empty.bin","mimeType":"application/octet-stream","size":"0"}`), nil
			case "/files/native-doc":
				return testResponse(200, `{"id":"native-doc","name":"Doc","mimeType":"application/vnd.google-apps.document"}`), nil
			default:
				return testResponse(404, `{"error":{"code":404}}`), nil
			}
		})},
	}

	zeroItem, err := client.Get(t.Context(), "zero-file")
	if err != nil || zeroItem.Size == nil || *zeroItem.Size != 0 {
		t.Fatalf("Expected zero-byte size pointer, got %+v, %v", zeroItem, err)
	}
	docItem, err := client.Get(t.Context(), "native-doc")
	if err != nil || docItem.Size != nil {
		t.Fatalf("Expected nil size on native document, got %+v, %v", docItem, err)
	}
	_, err = client.Get(t.Context(), "missing")
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Fatalf("Expected 404 googleapi.Error, got %v", err)
	}
}

func TestRateLimitErrorDetectionRedactsPayload(t *testing.T) {
	const sentinel = "SECRET_UPSTREAM_DIAGNOSTIC"
	base := transportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/files/rl-403":
			return testResponse(http.StatusForbidden, `{"error":{"code":403,"message":"`+sentinel+`","errors":[{"reason":"userRateLimitExceeded"}]}}`), nil
		case "/files/perm-403":
			return testResponse(http.StatusForbidden, `{"error":{"code":403,"message":"`+sentinel+`","errors":[{"reason":"insufficientFilePermissions"}]}}`), nil
		default:
			return testResponse(http.StatusTooManyRequests, sentinel), nil
		}
	})
	client := &Client{
		service: &drive.Service{BasePath: "https://drive.example.test/"},
		http:    &http.Client{Transport: driveTransport{base}},
	}

	_, errRL := client.Get(t.Context(), "rl-403")
	if !IsRateLimitError(errRL) || strings.Contains(errRL.Error(), sentinel) {
		t.Fatalf("Expected redacted rate-limit 403 error, got %v", errRL)
	}
	_, errPerm := client.Get(t.Context(), "perm-403")
	if IsRateLimitError(errPerm) || strings.Contains(errPerm.Error(), sentinel) {
		t.Fatalf("Expected non-rate-limit 403 error to remain redacted, got %v", errPerm)
	}
	_, err429 := client.Get(t.Context(), "rl-429")
	if !IsRateLimitError(err429) || strings.Contains(err429.Error(), sentinel) {
		t.Fatalf("Expected redacted 429 rate-limit error, got %v", err429)
	}
}
