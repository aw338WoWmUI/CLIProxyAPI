package executor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	opencodego "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/opencodego"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/buildinfo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	log "github.com/sirupsen/logrus"
)

// OpenCodeGoExecutor sends subscription traffic to the v2 Go inference endpoints.
type OpenCodeGoExecutor struct {
	cfg *config.Config
}

// NewOpenCodeGoExecutor creates the OpenCode Go executor.
func NewOpenCodeGoExecutor(cfg *config.Config) *OpenCodeGoExecutor {
	return &OpenCodeGoExecutor{cfg: cfg}
}

// Identifier returns the provider key.
func (e *OpenCodeGoExecutor) Identifier() string { return opencodego.ProviderID }

// PrepareRequest injects the Console OAuth token and workspace header.
func (e *OpenCodeGoExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	applyOpenCodeGoHeaders(req, auth, false)
	return nil
}

// HttpRequest executes an already-built upstream request with Go credentials.
func (e *OpenCodeGoExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("opencode-go executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	return helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0).Do(httpReq)
}

// Execute performs a non-streaming Go request.
func (e *OpenCodeGoExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	return e.execute(ctx, auth, req, opts, false)
}

// ExecuteStream performs a streaming Go request and forwards translated chunks.
func (e *OpenCodeGoExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	upstreamModel := opencodego.NormalizeModelID(baseModel)
	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	route := opencodego.RouteFor(ctx, httpClient, upstreamModel)
	from := opts.SourceFormat
	to, responseFormat := openCodeGoFormats(route, from, opts)
	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)

	originalPayload := bytes.Clone(req.Payload)
	if len(opts.OriginalRequest) > 0 {
		originalPayload = bytes.Clone(opts.OriginalRequest)
	}
	body, err := helps.TranslateRequestReturningError(ctx, opts.Headers, e.cfg, from, to, upstreamModel, bytes.Clone(req.Payload), true, false)
	if err != nil {
		reporter.PublishFailure(ctx, err)
		return nil, err
	}
	doc := ojson.NewDoc(body)
	if err = doc.Set("model", upstreamModel); err != nil {
		return nil, fmt.Errorf("opencode-go executor: failed to set model: %w", err)
	}
	_ = doc.Set("stream", true)
	helps.ApplyPayloadConfigWithRequestDoc(e.cfg, baseModel, to.String(), from.String(), "", doc, originalPayload, helps.PayloadRequestedModel(opts, req.Model), helps.PayloadRequestPath(opts), opts.Headers)
	body = doc.Bytes()

	url := strings.TrimRight(route.BaseURL, "/") + route.Path
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	applyOpenCodeGoHeaders(httpReq, auth, true)
	if sessionID := openCodeGoSessionID(opts, req.Payload); sessionID != "" {
		httpReq.Header.Set("x-opencode-session", sessionID)
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, authAttributes(auth))

	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		reporter.PublishFailure(ctx, err)
		return nil, err
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(httpResp.Body)
		_ = httpResp.Body.Close()
		err = statusErr{code: httpResp.StatusCode, msg: string(errBody)}
		reporter.PublishFailure(ctx, err)
		return nil, err
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("opencode-go executor: close response body error: %v", errClose)
			}
		}()
		scanner := bufio.NewScanner(httpResp.Body)
		scanner.Buffer(nil, helps.StreamScannerBuffer)
		var param any
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			chunks := helps.TranslateStreamWithClaudeInputTokens(ctx, to, responseFormat, req.Model, originalPayload, body, line, &param, nil)
			for i := range chunks {
				select {
				case out <- cliproxyexecutor.StreamChunk{Payload: chunks[i]}:
				case <-ctx.Done():
					reporter.PublishFailure(ctx, ctx.Err())
					return
				}
			}
		}
		if errScan := scanner.Err(); errScan != nil {
			reporter.PublishFailure(ctx, errScan)
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: errScan}:
			case <-ctx.Done():
			}
			return
		}
		reporter.Publish(ctx, helps.ParseOpenAIUsage(nil))
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

// Refresh rotates the Console OAuth grant.
func (e *OpenCodeGoExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if refreshed, handled, err := helps.RefreshAuthViaHome(ctx, e.cfg, auth); handled {
		return refreshed, err
	}
	if auth == nil {
		return nil, fmt.Errorf("opencode-go executor: auth is nil")
	}
	client := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	return sdkauth.RefreshOpenCodeGo(ctx, nil, auth, client)
}

// CountTokens is not offered by the Go gateway.
func (e *OpenCodeGoExecutor) CountTokens(context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, statusErr{code: http.StatusNotImplemented, msg: "opencode-go does not expose a token count endpoint"}
}

func (e *OpenCodeGoExecutor) execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, stream bool) (resp cliproxyexecutor.Response, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	upstreamModel := opencodego.NormalizeModelID(baseModel)
	httpClient := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	route := opencodego.RouteFor(ctx, httpClient, upstreamModel)
	from := opts.SourceFormat
	to, responseFormat := openCodeGoFormats(route, from, opts)
	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	originalPayload := bytes.Clone(req.Payload)
	if len(opts.OriginalRequest) > 0 {
		originalPayload = bytes.Clone(opts.OriginalRequest)
	}
	body, err := helps.TranslateRequestReturningError(ctx, opts.Headers, e.cfg, from, to, upstreamModel, bytes.Clone(req.Payload), stream, false)
	if err != nil {
		return resp, err
	}
	doc := ojson.NewDoc(body)
	if err = doc.Set("model", upstreamModel); err != nil {
		return resp, fmt.Errorf("opencode-go executor: failed to set model: %w", err)
	}
	if stream && to == sdktranslator.FormatOpenAI {
		_ = doc.Set("stream", true)
	}
	helps.ApplyPayloadConfigWithRequestDoc(e.cfg, baseModel, to.String(), from.String(), "", doc, originalPayload, helps.PayloadRequestedModel(opts, req.Model), helps.PayloadRequestPath(opts), opts.Headers)
	body = doc.Bytes()

	url := strings.TrimRight(route.BaseURL, "/") + route.Path
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	applyOpenCodeGoHeaders(httpReq, auth, stream)
	if sessionID := openCodeGoSessionID(opts, req.Payload); sessionID != "" {
		httpReq.Header.Set("x-opencode-session", sessionID)
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, authAttributes(auth))

	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("opencode-go executor: close response body error: %v", errClose)
		}
	}()
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(httpResp.Body)
		err = statusErr{code: httpResp.StatusCode, msg: string(errBody)}
		return resp, err
	}

	var data []byte
	if stream {
		data, err = readOpenCodeGoStream(httpResp.Body)
	} else {
		data, err = io.ReadAll(httpResp.Body)
	}
	if err != nil {
		return resp, err
	}
	var param any
	out := sdktranslator.TranslateNonStream(ctx, to, responseFormat, req.Model, originalPayload, body, data, &param)
	if len(out) == 0 {
		out = data
	}
	reporter.Publish(ctx, helps.ParseOpenAIUsage(data))
	return cliproxyexecutor.Response{Payload: out, Headers: httpResp.Header.Clone()}, nil
}

func openCodeGoFormats(route opencodego.ModelRoute, from sdktranslator.Format, opts cliproxyexecutor.Options) (sdktranslator.Format, sdktranslator.Format) {
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	switch route.RecommendedAPI {
	case "messages":
		return sdktranslator.FormatClaude, responseFormat
	case "responses":
		return sdktranslator.FormatOpenAIResponse, responseFormat
	case "interactions", "generate-content":
		return sdktranslator.FormatGemini, responseFormat
	default:
		if from == sdktranslator.FormatClaude {
			return sdktranslator.FormatClaude, responseFormat
		}
		return sdktranslator.FormatOpenAI, responseFormat
	}
}

func applyOpenCodeGoHeaders(req *http.Request, auth *cliproxyauth.Auth, stream bool) {
	token := openCodeGoAccessToken(auth)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if orgID := openCodeGoOrgID(auth); orgID != "" {
		req.Header.Set("x-org-id", orgID)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "CLIProxyAPI/"+buildinfo.Version)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
}

func openCodeGoAccessToken(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Metadata != nil {
		if token, _ := auth.Metadata["access_token"].(string); strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token)
		}
	}
	if storage, ok := auth.Storage.(*opencodego.TokenStorage); ok && storage != nil {
		return strings.TrimSpace(storage.AccessToken)
	}
	return ""
}

func openCodeGoOrgID(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Attributes != nil {
		if orgID := strings.TrimSpace(auth.Attributes["org_id"]); orgID != "" {
			return orgID
		}
	}
	if auth.Metadata != nil {
		if orgID, _ := auth.Metadata["org_id"].(string); strings.TrimSpace(orgID) != "" {
			return strings.TrimSpace(orgID)
		}
	}
	return ""
}

func openCodeGoSessionID(opts cliproxyexecutor.Options, payload []byte) string {
	if sessionID := headerValueFold(opts.Headers, "x-opencode-session"); sessionID != "" {
		return sessionID
	}
	if sessionID := cliproxyauth.ExtractSessionID(opts.Headers, payload, opts.Metadata); sessionID != "" {
		return sessionID
	}
	return ""
}

func headerValueFold(headers http.Header, name string) string {
	if headers == nil {
		return ""
	}
	if value := strings.TrimSpace(headers.Get(name)); value != "" {
		return value
	}
	for key, values := range headers {
		if strings.EqualFold(key, name) && len(values) > 0 {
			return strings.TrimSpace(values[0])
		}
	}
	return ""
}

func authAttributes(auth *cliproxyauth.Auth) map[string]string {
	if auth == nil {
		return nil
	}
	return auth.Attributes
}

func readOpenCodeGoStream(body io.Reader) ([]byte, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, helps.StreamScannerBuffer)
	var last []byte
	var combined bytes.Buffer
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		combined.Write(line)
		combined.WriteByte('\n')
		if bytes.HasPrefix(line, []byte("data:")) {
			payload := bytes.TrimSpace(line[5:])
			if !bytes.Equal(payload, []byte("[DONE]")) {
				last = bytes.Clone(payload)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(last) > 0 {
		return last, nil
	}
	return combined.Bytes(), nil
}
