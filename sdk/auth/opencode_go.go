package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	opencodego "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/opencodego"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/browser"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

var opencodeGoRefreshLead = 5 * time.Minute

// OpenCodeGoAuthenticator signs in to OpenCode Console for Go subscription usage.
type OpenCodeGoAuthenticator struct{}

// NewOpenCodeGoAuthenticator constructs the OpenCode Go device authenticator.
func NewOpenCodeGoAuthenticator() Authenticator {
	return OpenCodeGoAuthenticator{}
}

// Provider returns the OpenCode Go provider key.
func (OpenCodeGoAuthenticator) Provider() string { return opencodego.ProviderID }

// RefreshLead returns how early the Console access token should rotate.
func (OpenCodeGoAuthenticator) RefreshLead() *time.Duration { return &opencodeGoRefreshLead }

// Login runs the Console device flow and stores an OAuth credential.
func (OpenCodeGoAuthenticator) Login(ctx context.Context, cfg *config.Config, opts *LoginOptions) (*coreauth.Auth, error) {
	if cfg == nil {
		return nil, fmt.Errorf("cliproxy auth: configuration is required")
	}
	if opts == nil {
		opts = &LoginOptions{}
	}
	client := opencodego.NewClient(cfg)
	device, err := client.StartDeviceFlow(ctx)
	if err != nil {
		return nil, fmt.Errorf("opencode-go: failed to start device flow: %w", err)
	}
	verificationURL := device.VerificationURIComplete
	if verificationURL == "" {
		verificationURL = device.VerificationURI
	}
	fmt.Printf("\nTo authenticate OpenCode Go, please visit:\n%s\n\n", verificationURL)
	if device.UserCode != "" {
		fmt.Printf("User code: %s\n\n", device.UserCode)
	}
	if !opts.NoBrowser {
		if browser.IsAvailable() {
			if errOpen := browser.OpenURL(verificationURL); errOpen != nil {
				log.Warnf("Failed to open browser automatically: %v", errOpen)
			}
		}
	}
	bundle, err := client.WaitForAuthorization(ctx, device)
	if err != nil {
		return nil, err
	}
	return AuthFromOpenCodeGoBundle(bundle), nil
}

// AuthFromOpenCodeGoBundle builds a persisted auth record from a Console sign-in.
func AuthFromOpenCodeGoBundle(bundle *opencodego.AuthBundle) *coreauth.Auth {
	storage := opencodego.StorageFromBundle(bundle)
	fileName := fmt.Sprintf("opencode-go-%d.json", time.Now().UnixMilli())
	label := "OpenCode Go"
	if bundle != nil && strings.TrimSpace(bundle.User.Email) != "" {
		label = bundle.User.Email
	}
	metadata := map[string]any{
		"type":          opencodego.ProviderID,
		"access_token":  storage.AccessToken,
		"refresh_token": storage.RefreshToken,
		"token_type":    storage.TokenType,
		"email":         storage.Email,
		"account_id":    storage.AccountID,
		"org_id":        storage.OrgID,
		"org_name":      storage.OrgName,
		"server":        storage.Server,
		"expired":       storage.Expired,
		"auth_kind":     "oauth",
	}
	return &coreauth.Auth{
		ID:       fileName,
		Provider: opencodego.ProviderID,
		FileName: fileName,
		Label:    label,
		Storage:  storage,
		Metadata: metadata,
		Attributes: map[string]string{
			"auth_kind": "oauth",
			"org_id":    storage.OrgID,
			"base_url":  opencodego.GoOpenAIBaseURL,
		},
	}
}
