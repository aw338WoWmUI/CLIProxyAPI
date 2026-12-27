// Package opencodego implements OpenCode Console device OAuth and Go subscription access.
package opencodego

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
)

const (
	// ProviderID is the native credential and executor key for OpenCode Go.
	ProviderID = "opencode-go"
	// ClientID is the public Console device-flow client used by OpenCode.
	ClientID = "opencode-cli"
	// DefaultConsoleServer is the current Console origin.
	DefaultConsoleServer = "https://opencode.ai/console"
	// GoModelsURL is the v2 Go catalog endpoint.
	GoModelsURL = "https://opencode.ai/inference/go/v1/models"
	// GoUsageURL is the v2 Go subscription usage endpoint.
	GoUsageURL = "https://opencode.ai/inference/go/v1/usage"
	// GoOpenAIBaseURL is the v2 OpenAI-compatible Go base.
	GoOpenAIBaseURL = "https://opencode.ai/inference/go/openai/v1"
	// GoAnthropicBaseURL is the v2 Anthropic-compatible Go base.
	GoAnthropicBaseURL = "https://opencode.ai/inference/go/anthropic/v1"
	// GoGoogleBaseURL is the v2 Gemini-compatible Go base.
	GoGoogleBaseURL = "https://opencode.ai/inference/go/google/v1beta"

	deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"
	refreshLead     = 5 * time.Minute
)

// DeviceCodeResponse is the Console device authorization payload.
type DeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri,omitempty"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// TokenResponse is a successful Console token or refresh payload.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	OrgID        string `json:"org_id"`
	TokenType    string `json:"token_type"`
}

// UserInfo is the signed-in Console account.
type UserInfo struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// OrgInfo is one Console workspace.
type OrgInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AuthBundle is the completed Console sign-in.
type AuthBundle struct {
	Token     TokenResponse
	User      UserInfo
	Org       OrgInfo
	Server    string
	ExpiresAt time.Time
}

// Client talks to the Console device endpoints.
type Client struct {
	httpClient *http.Client
	server     string
}

// NewClient creates a Console OAuth client.
func NewClient(cfg *config.Config) *Client {
	httpClient := &http.Client{Timeout: 30 * time.Second}
	if cfg != nil {
		httpClient = util.SetProxy(&cfg.SDKConfig, httpClient)
	}
	return &Client{httpClient: httpClient, server: DefaultConsoleServer}
}

// SetHTTPClient replaces the transport, including proxy-aware refresh clients.
func (c *Client) SetHTTPClient(client *http.Client) {
	if c != nil && client != nil {
		c.httpClient = client
	}
}

// SetServer overrides the Console origin. Empty values keep the default.
func (c *Client) SetServer(server string) {
	if c == nil {
		return
	}
	if normalized := NormalizeServer(server); normalized != "" {
		c.server = normalized
	}
}

// Server returns the Console origin used by this client.
func (c *Client) Server() string {
	if c == nil || strings.TrimSpace(c.server) == "" {
		return DefaultConsoleServer
	}
	return c.server
}

// NormalizeServer maps retired Console hosts onto the current origin.
func NormalizeServer(server string) string {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		return DefaultConsoleServer
	}
	return strings.Replace(server, "https://console.opencode.ai", DefaultConsoleServer, 1)
}

// StartDeviceFlow requests a Console device code.
func (c *Client) StartDeviceFlow(ctx context.Context) (*DeviceCodeResponse, error) {
	var device DeviceCodeResponse
	if err := c.postJSON(ctx, c.Server()+"/auth/device/code", map[string]any{
		"client_id":          ClientID,
		"supports_org_scope": true,
	}, &device); err != nil {
		return nil, err
	}
	if strings.TrimSpace(device.DeviceCode) == "" || strings.TrimSpace(device.UserCode) == "" {
		return nil, fmt.Errorf("opencode-go: console returned an incomplete device code")
	}
	device.VerificationURIComplete = resolveURL(c.Server(), device.VerificationURIComplete)
	device.VerificationURI = resolveURL(c.Server(), device.VerificationURI)
	if device.Interval <= 0 {
		device.Interval = 5
	}
	if device.ExpiresIn <= 0 {
		device.ExpiresIn = 600
	}
	return &device, nil
}

// WaitForAuthorization polls until the user approves the device code.
func (c *Client) WaitForAuthorization(ctx context.Context, device *DeviceCodeResponse) (*AuthBundle, error) {
	if device == nil {
		return nil, fmt.Errorf("opencode-go: device code is nil")
	}
	deadline := time.Now().Add(time.Duration(device.ExpiresIn) * time.Second)
	interval := time.Duration(device.Interval) * time.Second
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("opencode-go: device code expired")
		}
		token, pending, err := c.pollToken(ctx, device.DeviceCode)
		if err != nil {
			return nil, err
		}
		if !pending {
			return c.completeBundle(ctx, token)
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Refresh rotates a Console refresh token.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, fmt.Errorf("opencode-go: refresh token is empty")
	}
	var token TokenResponse
	if err := c.postJSON(ctx, c.Server()+"/auth/device/token", map[string]any{
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
		"client_id":     ClientID,
	}, &token); err != nil {
		return nil, err
	}
	if strings.TrimSpace(token.AccessToken) == "" {
		return nil, fmt.Errorf("opencode-go: refresh returned no access token")
	}
	if strings.TrimSpace(token.RefreshToken) == "" {
		token.RefreshToken = refreshToken
	}
	return &token, nil
}

func (c *Client) pollToken(ctx context.Context, deviceCode string) (*TokenResponse, bool, error) {
	body, status, err := c.postRaw(ctx, c.Server()+"/auth/device/token", map[string]any{
		"grant_type":  deviceGrantType,
		"device_code": deviceCode,
		"client_id":   ClientID,
	})
	if err != nil {
		return nil, false, err
	}
	var pending struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &pending)
	switch strings.TrimSpace(pending.Error) {
	case "authorization_pending":
		return nil, true, nil
	case "slow_down":
		return nil, true, nil
	case "expired_token":
		return nil, false, fmt.Errorf("opencode-go: device code expired")
	case "access_denied":
		return nil, false, fmt.Errorf("opencode-go: sign-in was denied")
	}
	if status < 200 || status >= 300 {
		return nil, false, fmt.Errorf("opencode-go: token exchange failed (%d)", status)
	}
	var token TokenResponse
	if err := json.Unmarshal(body, &token); err != nil {
		return nil, false, fmt.Errorf("opencode-go: decode token: %w", err)
	}
	if strings.TrimSpace(token.AccessToken) == "" || strings.TrimSpace(token.RefreshToken) == "" {
		return nil, false, fmt.Errorf("opencode-go: token exchange returned incomplete credentials")
	}
	return &token, false, nil
}

func (c *Client) completeBundle(ctx context.Context, token *TokenResponse) (*AuthBundle, error) {
	user, err := c.fetchUser(ctx, token.AccessToken)
	if err != nil {
		return nil, err
	}
	orgs, err := c.fetchOrgs(ctx, token.AccessToken)
	if err != nil {
		return nil, err
	}
	org := selectOrg(orgs, token.OrgID)
	expires := time.Now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)
	if token.ExpiresIn <= 0 {
		expires = time.Now().UTC().Add(30 * 24 * time.Hour)
	}
	return &AuthBundle{
		Token:     *token,
		User:      user,
		Org:       org,
		Server:    c.Server(),
		ExpiresAt: expires,
	}, nil
}

func (c *Client) fetchUser(ctx context.Context, accessToken string) (UserInfo, error) {
	var user UserInfo
	if err := c.getJSON(ctx, c.Server()+"/api/user", accessToken, "", &user); err != nil {
		return UserInfo{}, err
	}
	if strings.TrimSpace(user.ID) == "" || strings.TrimSpace(user.Email) == "" {
		return UserInfo{}, fmt.Errorf("opencode-go: console returned incomplete account information")
	}
	return user, nil
}

func (c *Client) fetchOrgs(ctx context.Context, accessToken string) ([]OrgInfo, error) {
	var orgs []OrgInfo
	if err := c.getJSON(ctx, c.Server()+"/api/orgs", accessToken, "", &orgs); err != nil {
		return nil, err
	}
	return orgs, nil
}

func selectOrg(orgs []OrgInfo, grantedID string) OrgInfo {
	grantedID = strings.TrimSpace(grantedID)
	if grantedID != "" {
		for _, org := range orgs {
			if org.ID == grantedID {
				return org
			}
		}
	}
	if len(orgs) == 1 {
		return orgs[0]
	}
	if len(orgs) == 0 {
		return OrgInfo{}
	}
	selected := orgs[0]
	for _, org := range orgs[1:] {
		if org.Name < selected.Name || (org.Name == selected.Name && org.ID < selected.ID) {
			selected = org
		}
	}
	return selected
}

func (c *Client) postJSON(ctx context.Context, endpoint string, payload any, dest any) error {
	body, status, err := c.postRaw(ctx, endpoint, payload)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("opencode-go: request failed (%d)", status)
	}
	if dest == nil {
		return nil
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("opencode-go: decode response: %w", err)
	}
	return nil
}

func (c *Client) postRaw(ctx context.Context, endpoint string, payload any) ([]byte, int, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "CLIProxyAPI")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("opencode-go: close response body error: %v", errClose)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func (c *Client) getJSON(ctx context.Context, endpoint, accessToken, orgID string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", "CLIProxyAPI")
	if strings.TrimSpace(orgID) != "" {
		req.Header.Set("x-org-id", orgID)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("opencode-go: close response body error: %v", errClose)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("opencode-go: request failed (%d)", resp.StatusCode)
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("opencode-go: decode response: %w", err)
	}
	return nil
}

func resolveURL(server, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	base, err := url.Parse(strings.TrimRight(server, "/") + "/")
	if err != nil {
		return raw
	}
	return base.ResolveReference(parsed).String()
}

// NeedsRefresh reports whether the access token should be rotated.
func NeedsRefresh(expired string, now time.Time) bool {
	expired = strings.TrimSpace(expired)
	if expired == "" {
		return false
	}
	parsed, err := time.Parse(time.RFC3339, expired)
	if err != nil {
		return true
	}
	return !parsed.After(now.Add(refreshLead))
}
