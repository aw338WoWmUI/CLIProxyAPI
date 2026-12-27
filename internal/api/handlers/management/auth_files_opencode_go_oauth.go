package management

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	opencodego "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/opencodego"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	log "github.com/sirupsen/logrus"
)

// RequestOpenCodeGoToken starts the Console device flow for OpenCode Go.
func (h *Handler) RequestOpenCodeGoToken(c *gin.Context) {
	ctx := context.Background()
	ctx = PopulateAuthContext(ctx, c)
	sessionProxyURL := oauthSessionProxyURLFromContext(c)
	cfg := h.oauthConfigWithProxy(sessionProxyURL)
	client := opencodego.NewClient(cfg)
	state := fmt.Sprintf("ocg-%d", time.Now().UnixNano())

	device, errStart := client.StartDeviceFlow(ctx)
	if errStart != nil {
		log.Errorf("Failed to start OpenCode Go device flow: %s", redactSessionProxyInString(errStart.Error(), sessionProxyURL))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate authorization url"})
		return
	}
	authURL := device.VerificationURIComplete
	if authURL == "" {
		authURL = device.VerificationURI
	}
	RegisterOAuthSessionWithProxy(state, opencodego.ProviderID, sessionProxyURL)
	response := gin.H{"status": "ok", "url": authURL, "state": state, "flow": "device"}
	if userCode := strings.TrimSpace(device.UserCode); userCode != "" {
		response["user_code"] = userCode
	}
	if device.ExpiresIn > 0 {
		response["expires_in"] = device.ExpiresIn
	}
	bindOAuthSessionTarget(c, state, response)

	go func() {
		pollCtx, cancelPoll := context.WithCancel(ctx)
		defer cancelPoll()
		go watchOAuthSessionCancel(pollCtx, cancelPoll, state, opencodego.ProviderID)

		bundle, errWait := client.WaitForAuthorization(pollCtx, device)
		if errWait != nil {
			if !IsOAuthSessionPending(state, opencodego.ProviderID) {
				return
			}
			SetOAuthSessionError(state, redactSessionProxyInString(oauthSessionErrorWithCause("Authentication failed", errWait), sessionProxyURL))
			return
		}
		if !IsOAuthSessionPending(state, opencodego.ProviderID) {
			return
		}
		record := sdkAuth.AuthFromOpenCodeGoBundle(bundle)
		_, _ = h.commitAndCompleteBuiltinOAuthSession(ctx, state, opencodego.ProviderID, sessionProxyURL, record, "Failed to save authentication tokens", false)
	}()

	c.JSON(http.StatusOK, response)
}
