package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	opencodego "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/opencodego"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestOpenCodeGoSessionIDPrefersClientHeader(t *testing.T) {
	got := openCodeGoSessionID(cliproxyexecutor.Options{
		Headers: http.Header{"x-opencode-session": []string{"ses_test_1"}},
	}, []byte(`{"messages":[{"role":"user","content":"hi"}]}`))
	if got != "ses_test_1" {
		t.Fatalf("session = %q", got)
	}
}

func TestOpenCodeGoExecutorUsesOAuthTokenAndV2ChatEndpoint(t *testing.T) {
	opencodego.ResetCatalogForTest()
	var gotAuth, gotOrg, gotSession, gotPath, gotUA string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{
					"id":              "glm-5.3",
					"name":            "GLM 5.3",
					"recommended_api": "chat-completions",
					"api": map[string]any{
						"chat-completions": map[string]string{"base_url": "http://" + r.Host + "/openai/v1"},
					},
				}},
			})
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotOrg = r.Header.Get("x-org-id")
		gotSession = r.Header.Get("x-opencode-session")
		gotPath = r.URL.Path
		gotUA = r.Header.Get("User-Agent")
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"model":"glm-5.3"`) {
			t.Errorf("upstream body = %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	opencodego.SetCatalogURLForTest(upstream.URL + "/models")

	executor := NewOpenCodeGoExecutor(nil)
	auth := &cliproxyauth.Auth{
		ID:       "opencode-go.json",
		Provider: "opencode-go",
		Metadata: map[string]any{
			"access_token": "oc_at_test",
			"org_id":       "org-go",
		},
		Attributes: map[string]string{"org_id": "org-go"},
	}
	resp, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "opencode-go/glm-5.3",
		Payload: []byte(`{"model":"opencode-go/glm-5.3","messages":[{"role":"user","content":"hi"}]}`),
	}, cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FormatOpenAI,
		Headers:      http.Header{"x-opencode-session": []string{"ses_test_1"}},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if gotAuth != "Bearer oc_at_test" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotOrg != "org-go" {
		t.Fatalf("x-org-id = %q", gotOrg)
	}
	if gotSession != "ses_test_1" {
		t.Fatalf("x-opencode-session = %q", gotSession)
	}
	if gotPath != "/openai/v1/chat/completions" {
		t.Fatalf("path = %q", gotPath)
	}
	if !strings.HasPrefix(gotUA, "CLIProxyAPI/") {
		t.Fatalf("User-Agent = %q", gotUA)
	}
	if !strings.Contains(string(resp.Payload), "ok") {
		t.Fatalf("payload = %s", resp.Payload)
	}
}
