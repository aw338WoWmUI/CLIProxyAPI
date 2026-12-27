package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	opencodego "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/opencodego"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// RefreshOpenCodeGo rotates the Console OAuth grant.
func RefreshOpenCodeGo(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, httpClient *http.Client) (*cliproxyauth.Auth, error) {
	if auth == nil {
		return nil, nil
	}
	refreshToken := grantString(auth.Metadata, "refresh_token")
	if refreshToken == "" {
		return auth, nil
	}
	client := opencodego.NewClient(nil)
	if httpClient != nil {
		client.SetHTTPClient(httpClient)
	}
	if server := grantString(auth.Metadata, "server"); server != "" {
		client.SetServer(server)
	}
	token, err := client.Refresh(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	auth.Metadata["access_token"] = token.AccessToken
	auth.Metadata["refresh_token"] = token.RefreshToken
	if token.ExpiresIn > 0 {
		auth.Metadata["expired"] = time.Now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second).Format(time.RFC3339)
	}
	if strings.TrimSpace(token.OrgID) != "" {
		auth.Metadata["org_id"] = token.OrgID
		if auth.Attributes == nil {
			auth.Attributes = make(map[string]string)
		}
		auth.Attributes["org_id"] = token.OrgID
	}
	auth.Metadata["last_refresh"] = time.Now().UTC().Format(time.RFC3339)
	if storage, ok := auth.Storage.(*opencodego.TokenStorage); ok && storage != nil {
		updated := *storage
		updated.AccessToken = token.AccessToken
		updated.RefreshToken = token.RefreshToken
		if expired, _ := auth.Metadata["expired"].(string); expired != "" {
			updated.Expired = expired
		}
		if token.OrgID != "" {
			updated.OrgID = token.OrgID
		}
		auth.Storage = &updated
	}
	return auth, nil
}
