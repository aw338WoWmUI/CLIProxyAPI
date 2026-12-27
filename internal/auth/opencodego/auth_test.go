package opencodego

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDeviceFlowUsesConsoleV2EndpointsAndOrgScope(t *testing.T) {
	var sawDevice, sawToken, sawUser, sawOrgs bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/auth/device/code":
			sawDevice = true
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("device payload: %v", err)
			}
			if payload["client_id"] != ClientID {
				t.Fatalf("client_id = %#v", payload["client_id"])
			}
			if payload["supports_org_scope"] != true {
				t.Fatalf("supports_org_scope = %#v", payload["supports_org_scope"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "dev-1",
				"user_code":                 "ABCD-EFGH",
				"verification_uri_complete": "/device?user_code=ABCD-EFGH",
				"expires_in":                30,
				"interval":                  1,
			})
		case "/auth/device/token":
			sawToken = true
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("token payload: %v", err)
			}
			if payload["grant_type"] != deviceGrantType {
				t.Fatalf("grant_type = %#v", payload["grant_type"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "oc_at_live",
				"refresh_token": "refresh-1",
				"expires_in":    3600,
				"org_id":        "org-go",
			})
		case "/api/user":
			sawUser = true
			if got := r.Header.Get("Authorization"); got != "Bearer oc_at_live" {
				t.Fatalf("user auth = %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "user-1", "email": "go@example.com"})
		case "/api/orgs":
			sawOrgs = true
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"id": "org-other", "name": "Other"},
				{"id": "org-go", "name": "Go Workspace"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(nil)
	client.SetServer(server.URL)
	device, err := client.StartDeviceFlow(context.Background())
	if err != nil {
		t.Fatalf("StartDeviceFlow: %v", err)
	}
	if device.UserCode != "ABCD-EFGH" {
		t.Fatalf("user code = %q", device.UserCode)
	}
	if !strings.HasPrefix(device.VerificationURIComplete, server.URL+"/device?") {
		t.Fatalf("verification url = %q", device.VerificationURIComplete)
	}
	bundle, err := client.WaitForAuthorization(context.Background(), device)
	if err != nil {
		t.Fatalf("WaitForAuthorization: %v", err)
	}
	if bundle.Token.AccessToken != "oc_at_live" || bundle.Org.ID != "org-go" || bundle.User.Email != "go@example.com" {
		t.Fatalf("bundle = %+v", bundle)
	}
	if !sawDevice || !sawToken || !sawUser || !sawOrgs {
		t.Fatalf("missing calls device=%v token=%v user=%v orgs=%v", sawDevice, sawToken, sawUser, sawOrgs)
	}
}

func TestRefreshRotatesConsoleTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/device/token" {
			http.NotFound(w, r)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("refresh payload: %v", err)
		}
		if payload["grant_type"] != "refresh_token" || payload["refresh_token"] != "refresh-1" {
			t.Fatalf("refresh payload = %#v", payload)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "oc_at_rotated",
			"refresh_token": "refresh-2",
			"expires_in":    1800,
			"org_id":        "org-go",
		})
	}))
	defer server.Close()

	client := NewClient(nil)
	client.SetServer(server.URL)
	token, err := client.Refresh(context.Background(), "refresh-1")
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if token.AccessToken != "oc_at_rotated" || token.RefreshToken != "refresh-2" {
		t.Fatalf("token = %+v", token)
	}
}

func TestCatalogUsesGoV2ModelsAndSkipsNonChatAPIs(t *testing.T) {
	ResetCatalogForTest()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Fatal("catalog request omitted User-Agent")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":              "glm-5.3",
					"name":            "GLM 5.3",
					"recommended_api": "chat-completions",
					"api": map[string]any{
						"chat-completions": map[string]string{"base_url": "https://opencode.ai/inference/go/openai/v1"},
					},
				},
				{
					"id":              "claude-haiku-5-5",
					"name":            "Claude Haiku",
					"recommended_api": "messages",
					"api": map[string]any{
						"messages": map[string]string{"base_url": "https://opencode.ai/inference/go/anthropic/v1"},
					},
				},
				{
					"id":              "text-embedding-3-small",
					"recommended_api": "embeddings",
				},
			},
		})
	}))
	defer server.Close()
	SetCatalogURLForTest(server.URL)

	models := Models(context.Background(), server.Client())
	if len(models) != 2 {
		t.Fatalf("models = %#v", models)
	}
	route := RouteFor(context.Background(), server.Client(), "opencode-go/claude-haiku-5-5")
	if route.Path != "/messages" || route.BaseURL != "https://opencode.ai/inference/go/anthropic/v1" {
		t.Fatalf("route = %+v", route)
	}
	if NormalizeModelID("opencode-go/glm-5.3(high)") != "glm-5.3" {
		t.Fatalf("normalized model = %q", NormalizeModelID("opencode-go/glm-5.3(high)"))
	}
}

func TestNeedsRefreshHonorsLeadTime(t *testing.T) {
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	if NeedsRefresh(now.Add(10*time.Minute).Format(time.RFC3339), now) {
		t.Fatal("token outside the refresh lead should stay valid")
	}
	if !NeedsRefresh(now.Add(2*time.Minute).Format(time.RFC3339), now) {
		t.Fatal("token inside the refresh lead should refresh")
	}
}
