package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestAntigravityCloudCodeForwardsSubscriptionCatalog(t *testing.T) {
	var sawAuth string
	var sawPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path
		if r.URL.Path != "/v1internal:fetchAvailableModels" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":{"gemini-helium-high":{"displayName":"Gemini Helium (High)"},"gemini-pro-orchestrator":{"displayName":"Orchestrator (Carbon)"},"claude-opus-5-5-high":{"displayName":"Claude Opus 5.5 (High)"}}}`)
	}))
	t.Cleanup(upstream.Close)

	server := newTestServer(t)
	_, errReg := server.handlers.AuthManager.Register(t.Context(), &coreauth.Auth{
		ID:       "ag-jp",
		Provider: "antigravity",
		Attributes: map[string]string{
			"base_url": upstream.URL,
		},
		Metadata: map[string]any{
			"email":        "jp@example.com",
			"access_token": "pooled-token",
			"expired":      time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	})
	if errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1internal:fetchAvailableModels", strings.NewReader(`{"project":"client-project"}`))
	req.Header.Set("Authorization", "Bearer test-key")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if sawPath != "/v1internal:fetchAvailableModels" {
		t.Fatalf("upstream path = %q", sawPath)
	}
	if sawAuth != "Bearer pooled-token" {
		t.Fatalf("upstream authorization = %q, want pooled credential", sawAuth)
	}
	var payload struct {
		Models map[string]struct {
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	for _, id := range []string{"gemini-helium-high", "gemini-pro-orchestrator", "claude-opus-5-5-high"} {
		if payload.Models[id].DisplayName == "" {
			t.Fatalf("catalog missing subscription model %s: %s", id, rec.Body.String())
		}
	}
}

func TestAntigravityCloudCodeRejectsMissingCredentials(t *testing.T) {
	server := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:loadCodeAssist", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body = %s", rec.Code, rec.Body.String())
	}
}

func TestAntigravityCloudCodeAcceptsMatchingGoogleAccount(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pooled-token" {
			t.Errorf("upstream authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"cloudaicompanionProject":"project-1"}`)
	}))
	t.Cleanup(upstream.Close)

	userinfo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer google-user-token" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"email":"jp@example.com"}`)
	}))
	t.Cleanup(userinfo.Close)

	previous := antigravityCloudCodeUserInfoURL
	antigravityCloudCodeUserInfoURL = userinfo.URL
	t.Cleanup(func() { antigravityCloudCodeUserInfoURL = previous })

	server := newTestServer(t)
	_, errReg := server.handlers.AuthManager.Register(t.Context(), &coreauth.Auth{
		ID:         "ag-jp",
		Provider:   "antigravity",
		Attributes: map[string]string{"base_url": upstream.URL},
		Metadata: map[string]any{
			"email":        "jp@example.com",
			"access_token": "pooled-token",
			"expired":      time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	})
	if errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1internal:loadCodeAssist", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer google-user-token")
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "project-1") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestAntigravityCloudCodeStreamsGenerateContent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1internal:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[]}}\n\n")
	}))
	t.Cleanup(upstream.Close)

	server := newTestServer(t)
	_, errReg := server.handlers.AuthManager.Register(t.Context(), &coreauth.Auth{
		ID:         "ag-jp",
		Provider:   "antigravity",
		Attributes: map[string]string{"base_url": upstream.URL},
		Metadata: map[string]any{
			"email":        "jp@example.com",
			"access_token": "pooled-token",
			"expired":      time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	})
	if errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"gemini-helium-high"}`))
	req.Header.Set("Authorization", "Bearer test-key")
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "data:") {
		t.Fatalf("stream body = %s", rec.Body.String())
	}
}

const testCloudCodeTrackHeader = "X-Aicode-Account-Track"

type cloudCodeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cloudCodeRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// routeCloudCodeToTestServer keeps the production Cloud Code URL on each
// outbound request, so host trust checks run, and delivers it to upstream.
func routeCloudCodeToTestServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	target, errParse := url.Parse(upstream.URL)
	if errParse != nil {
		t.Fatalf("parse upstream url: %v", errParse)
	}
	previous := antigravityCloudCodeHTTPClient
	antigravityCloudCodeHTTPClient = &http.Client{Transport: cloudCodeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		forwarded := r.Clone(r.Context())
		forwarded.Host = r.URL.Host
		forwarded.URL.Scheme = target.Scheme
		forwarded.URL.Host = target.Host
		resp, errTrip := http.DefaultTransport.RoundTrip(forwarded)
		if resp != nil {
			resp.Request = r
		}
		return resp, errTrip
	})}
	t.Cleanup(func() { antigravityCloudCodeHTTPClient = previous })
}

type cloudCodeRefreshExecutor struct {
	codexSearchCaptureExecutor
	mutate func(map[string]any)
}

func (e *cloudCodeRefreshExecutor) Identifier() string { return "antigravity" }

func (e *cloudCodeRefreshExecutor) Refresh(_ context.Context, a *coreauth.Auth) (*coreauth.Auth, error) {
	updated := a.Clone()
	updated.Metadata["access_token"] = "refreshed-token"
	updated.Metadata["expired"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if e.mutate != nil {
		e.mutate(updated.Metadata)
	}
	return updated, nil
}

func newCloudCodeTrackServer(t *testing.T, extra map[string]any, executor *cloudCodeRefreshExecutor) *Server {
	t.Helper()
	server := newTestServer(t)
	if executor != nil {
		server.handlers.AuthManager.RegisterExecutor(executor)
	}
	metadata := map[string]any{
		"type":          "antigravity",
		"email":         "jp@example.com",
		"access_token":  "pooled-token",
		"refresh_token": "refresh-token",
		"expired":       time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	for k, v := range extra {
		metadata[k] = v
	}
	if _, errReg := server.handlers.AuthManager.Register(t.Context(), &coreauth.Auth{
		ID:       "ag-track",
		Provider: "antigravity",
		Metadata: metadata,
	}); errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}
	return server
}

func postCloudCodeTrackRequest(server *Server, inboundTrack string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"gemini-4-carbon-high"}`))
	req.Header.Set("Authorization", "Bearer test-key")
	if inboundTrack != "" {
		req.Header.Set(testCloudCodeTrackHeader, inboundTrack)
	}
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	return rec
}

type cloudCodeTrackCall struct {
	Host  string
	Auth  string
	Track []string
}

func TestAntigravityCloudCodeAccountTrackFollowsServerCredential(t *testing.T) {
	unified := map[string]any{"oauth_client": "unified", "aicode_scope_granted": true}
	tests := []struct {
		name    string
		extra   map[string]any
		inbound string
		want    []string
	}{
		{name: "unified without inbound header", extra: unified, want: []string{"consumer"}},
		{name: "unified ignores inbound override", extra: unified, inbound: "business", want: []string{"consumer"}},
		{name: "unified business track", extra: map[string]any{"oauth_client": "unified", "account_track": "business"}, want: []string{"business"}},
		{name: "legacy without inbound header"},
		{name: "legacy drops inbound header", inbound: "consumer"},
		{name: "explicit consumer client drops inbound header", extra: map[string]any{"oauth_client": "consumer"}, inbound: "consumer"},
	}
	for _, tt := range tests {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/retry=%t", tt.name, retry), func(t *testing.T) {
				var mu sync.Mutex
				var calls []cloudCodeTrackCall
				routeCloudCodeToTestServer(t, func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					calls = append(calls, cloudCodeTrackCall{Host: r.Host, Auth: r.Header.Get("Authorization"), Track: r.Header.Values(testCloudCodeTrackHeader)})
					attempt := len(calls)
					mu.Unlock()
					if retry && attempt == 1 {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					if !reflect.DeepEqual(r.Header.Values(testCloudCodeTrackHeader), tt.want) {
						http.Error(w, `{"error":{"code":403,"status":"PERMISSION_DENIED"}}`, http.StatusForbidden)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[]}}\n\n")
				})
				server := newCloudCodeTrackServer(t, tt.extra, &cloudCodeRefreshExecutor{})

				rec := postCloudCodeTrackRequest(server, tt.inbound)
				want := []cloudCodeTrackCall{{Host: "daily-cloudcode-pa.googleapis.com", Auth: "Bearer pooled-token", Track: tt.want}}
				if retry {
					want = append(want, cloudCodeTrackCall{Host: "daily-cloudcode-pa.googleapis.com", Auth: "Bearer refreshed-token", Track: tt.want})
				}
				mu.Lock()
				got := append([]cloudCodeTrackCall(nil), calls...)
				mu.Unlock()
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("upstream calls = %+v, want %+v", got, want)
				}
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data:") {
					t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
				}
			})
		}
	}
}

func TestAntigravityCloudCodeRetryUsesRefreshedAccountTrack(t *testing.T) {
	var mu sync.Mutex
	var tracks []string
	routeCloudCodeToTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tracks = append(tracks, r.Header.Get(testCloudCodeTrackHeader))
		mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer pooled-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "data: {}\n\n")
	})
	server := newCloudCodeTrackServer(t, map[string]any{"oauth_client": "unified"}, &cloudCodeRefreshExecutor{
		mutate: func(m map[string]any) { m["account_track"] = "business" },
	})
	rec := postCloudCodeTrackRequest(server, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"consumer", "business"}; !reflect.DeepEqual(tracks, want) {
		t.Fatalf("tracks = %v, want %v", tracks, want)
	}
}

func TestAntigravityCloudCodeStripsAccountTrackOnUntrustedRedirect(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	routeCloudCodeToTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Host] = r.Header.Get(testCloudCodeTrackHeader)
		mu.Unlock()
		if r.Host == "daily-cloudcode-pa.googleapis.com" {
			http.Redirect(w, r, "https://redirect.example.com/v1internal:streamGenerateContent", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, "data: {}\n\n")
	})
	server := newCloudCodeTrackServer(t, map[string]any{"oauth_client": "unified"}, nil)
	rec := postCloudCodeTrackRequest(server, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	want := map[string]string{"daily-cloudcode-pa.googleapis.com": "consumer", "redirect.example.com": ""}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("tracks by host = %v, want %v", seen, want)
	}
	if antigravityCloudCodeHTTPClient.CheckRedirect != nil {
		t.Fatal("shared Cloud Code client was mutated")
	}
}
