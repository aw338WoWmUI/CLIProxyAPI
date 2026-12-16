package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestClaudeExecutor_ClientCacheTTLOverride_ChatCompletions(t *testing.T) {
	const (
		prAgentKey = "sk-pr-agent-5m-key"
		lanKey     = "sk-lan-gateway-1h-key"
	)

	tests := []struct {
		name        string
		stream      bool
		clientKey   string
		reqHeaders  http.Header
		wantTTL     string
		wantBeta1h  bool
	}{
		{
			name:       "non-stream PR-Agent key uses 5m ephemeral cache and omits 1h beta",
			stream:     false,
			clientKey:  prAgentKey,
			wantTTL:    "",
			wantBeta1h: false,
		},
		{
			name:       "stream PR-Agent key uses 5m ephemeral cache and omits 1h beta",
			stream:     true,
			clientKey:  prAgentKey,
			wantTTL:    "",
			wantBeta1h: false,
		},
		{
			name:       "non-stream LAN gateway key keeps 1h cache and 1h beta",
			stream:     false,
			clientKey:  lanKey,
			wantTTL:    "1h",
			wantBeta1h: true,
		},
		{
			name:       "stream LAN gateway key keeps 1h cache and 1h beta",
			stream:     true,
			clientKey:  lanKey,
			wantTTL:    "1h",
			wantBeta1h: true,
		},
		{
			name:       "X-Claude-Cache-TTL 5m header overrides LAN key to 5m",
			stream:     true,
			clientKey:  lanKey,
			reqHeaders: http.Header{"X-Claude-Cache-TTL": {"5m"}},
			wantTTL:    "",
			wantBeta1h: false,
		},
		{
			name:       "X-Claude-Cache-TTL 1h header overrides 5m key back to 1h",
			stream:     false,
			clientKey:  prAgentKey,
			reqHeaders: http.Header{"X-Claude-Cache-TTL": {"1h"}},
			wantTTL:    "1h",
			wantBeta1h: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seenBody []byte
			var seenHeaders http.Header
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seenBody, _ = io.ReadAll(r.Body)
				seenHeaders = r.Header.Clone()
				if tc.stream || ojson.GetBytes(seenBody, "stream").Bool() {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(
						"event: message_start\n" +
							"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-opus-5-5\",\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
							"event: content_block_start\n" +
							"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
							"event: content_block_delta\n" +
							"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
							"event: content_block_stop\n" +
							"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
							"event: message_delta\n" +
							"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":1}}\n\n" +
							"event: message_stop\n" +
							"data: {\"type\":\"message_stop\"}\n\n",
					))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":1}}`))
			}))
			defer server.Close()

			cfg := &config.Config{
				Claude: config.ClaudeConfig{
					Cloak: config.ClaudeCloakDefaults{
						ClientCacheTTL: map[string]string{
							prAgentKey: config.ClaudeCloakCacheTTL5m,
						},
					},
				},
			}
			executor := NewClaudeExecutor(cfg)
			auth := &cliproxyauth.Auth{
				ID: "claude-oauth-client-ttl-test",
				Attributes: map[string]string{
					"api_key":  "sk-ant-oat-client-cache-ttl-test",
					"base_url": server.URL,
				},
				Metadata: claudeOAuthTestMetadata(),
			}

			ctx := coreusage.WithAPIKey(context.Background(), tc.clientKey)
			chatPayload := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"You are a code reviewer."},{"role":"user","content":"Review this diff."}]}`)
			opts := cliproxyexecutor.Options{
				SourceFormat: sdktranslator.FormatOpenAI,
				Stream:       tc.stream,
				Headers:      tc.reqHeaders,
			}

			if tc.stream {
				res, err := executor.ExecuteStream(ctx, auth, cliproxyexecutor.Request{
					Model:   "claude-opus-5-5",
					Payload: chatPayload,
				}, opts)
				if err != nil {
					t.Fatalf("ExecuteStream() error = %v", err)
				}
				for chunk := range res.Chunks {
					if chunk.Err != nil {
						t.Fatalf("ExecuteStream chunk error = %v", chunk.Err)
					}
				}
			} else {
				_, err := executor.Execute(ctx, auth, cliproxyexecutor.Request{
					Model:   "claude-opus-5-5",
					Payload: chatPayload,
				}, opts)
				if err != nil {
					t.Fatalf("Execute() error = %v", err)
				}
			}

			// Verify cache_control breakpoints exist and carry the expected TTL.
			foundCacheControl := false
			doc := ojson.NewDoc(seenBody)
			forEachClaudeCacheControlPathDoc(doc, func(path string, cc ojson.Result) bool {
				if isValidClaudeCacheControl(cc) {
					foundCacheControl = true
					gotTTL := cc.Get("ttl").String()
					if gotTTL != tc.wantTTL {
						t.Errorf("cache_control at %q has ttl=%q, want %q (body=%s)", path, gotTTL, tc.wantTTL, seenBody)
					}
				}
				return true
			})
			if !foundCacheControl {
				t.Fatalf("expected at least one cache_control breakpoint in upstream body: %s", seenBody)
			}

			gotBeta := strings.Contains(seenHeaders.Get("Anthropic-Beta"), claudeExtendedCacheTTLBeta)
			if gotBeta != tc.wantBeta1h {
				t.Fatalf("Anthropic-Beta contains %s = %v, want %v (header=%q)", claudeExtendedCacheTTLBeta, gotBeta, tc.wantBeta1h, seenHeaders.Get("Anthropic-Beta"))
			}
			if leaked := seenHeaders.Get("X-Claude-Cache-TTL"); leaked != "" {
				t.Fatalf("X-Claude-Cache-TTL leaked to upstream headers: %q", leaked)
			}
		})
	}
}
