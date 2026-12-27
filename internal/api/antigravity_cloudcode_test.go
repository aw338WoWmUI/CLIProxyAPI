package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
