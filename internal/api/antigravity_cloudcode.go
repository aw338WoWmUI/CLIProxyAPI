package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/antigravity"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/auth/antigravityhttp"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const antigravityCloudCodeUserInfoTimeout = 10 * time.Second

type antigravityCloudCodeEmailCacheEntry struct {
	email     string
	expiresAt time.Time
}

var (
	antigravityCloudCodeEmailMu     sync.Mutex
	antigravityCloudCodeEmailCache  = map[string]antigravityCloudCodeEmailCacheEntry{}
	antigravityCloudCodeHTTPClient  = &http.Client{}
	antigravityCloudCodeUserInfoURL = antigravity.UserInfoEndpoint
)

func (s *Server) handleAntigravityCloudCode(c *gin.Context) {
	method := strings.TrimPrefix(c.Param("method"), ":")
	method = strings.TrimSpace(method)
	if method == "" || strings.ContainsAny(method, "/?#") {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown cloud code method"})
		return
	}

	auth, status, message := s.authorizeAntigravityCloudCode(c)
	if auth == nil {
		c.JSON(status, gin.H{"error": message})
		return
	}

	token, auth, errToken := s.antigravityCloudCodeAccessToken(c.Request.Context(), auth)
	if errToken != nil {
		log.Warnf("antigravity cloud code: credential token unavailable: %v", errToken)
		c.JSON(http.StatusBadGateway, gin.H{"error": "antigravity credential is unavailable"})
		return
	}

	body, errBody := io.ReadAll(c.Request.Body)
	if errBody != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
		return
	}

	upstreamURL := antigravityCloudCodeUpstreamURL(auth, method, c.Request.URL.RawQuery)
	resp, errDo := s.doAntigravityCloudCodeRequest(c.Request.Context(), c.Request, auth, upstreamURL, token, body)
	if errDo != nil {
		log.Warnf("antigravity cloud code: upstream %s failed: %v", method, errDo)
		c.JSON(http.StatusBadGateway, gin.H{"error": "antigravity upstream request failed"})
		return
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		refreshed, errRefresh := s.forceRefreshAntigravityCloudCode(c.Request.Context(), auth)
		if errRefresh != nil {
			log.Warnf("antigravity cloud code: refresh after 401 failed: %v", errRefresh)
			c.JSON(http.StatusBadGateway, gin.H{"error": "antigravity credential refresh failed"})
			return
		}
		token, auth, errToken = s.antigravityCloudCodeAccessToken(c.Request.Context(), refreshed)
		if errToken != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "antigravity credential is unavailable"})
			return
		}
		resp, errDo = s.doAntigravityCloudCodeRequest(c.Request.Context(), c.Request, auth, upstreamURL, token, body)
		if errDo != nil {
			log.Warnf("antigravity cloud code: upstream %s retry failed: %v", method, errDo)
			c.JSON(http.StatusBadGateway, gin.H{"error": "antigravity upstream request failed"})
			return
		}
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Warnf("antigravity cloud code: close upstream body: %v", errClose)
		}
	}()

	copyAntigravityCloudCodeHeaders(c.Writer.Header(), resp.Header)
	c.Status(resp.StatusCode)
	if errCopy := copyAntigravityCloudCodeBody(c.Writer, resp.Body); errCopy != nil {
		log.Warnf("antigravity cloud code: stream %s response: %v", method, errCopy)
	}
}

func (s *Server) authorizeAntigravityCloudCode(c *gin.Context) (*coreauth.Auth, int, string) {
	if s == nil || s.handlers == nil || s.handlers.AuthManager == nil {
		return nil, http.StatusServiceUnavailable, "antigravity credentials are unavailable"
	}
	bearer := antigravityCloudCodeBearer(c.Request)
	if bearer == "" {
		return nil, http.StatusUnauthorized, "missing credentials"
	}
	if s.accessManager != nil {
		if result, errAuth := s.accessManager.Authenticate(c.Request.Context(), c.Request); errAuth == nil && result != nil {
			auth := selectAntigravityCloudCodeAuth(s.handlers.AuthManager, "")
			if auth == nil {
				return nil, http.StatusBadGateway, "no antigravity credential is available"
			}
			return auth, 0, ""
		}
	}
	email, errEmail := lookupAntigravityCloudCodeEmail(c.Request.Context(), bearer)
	if errEmail != nil || email == "" {
		return nil, http.StatusUnauthorized, "invalid credentials"
	}
	auth := selectAntigravityCloudCodeAuth(s.handlers.AuthManager, email)
	if auth == nil {
		return nil, http.StatusForbidden, "no antigravity credential matches this account"
	}
	return auth, 0, ""
}

func (s *Server) antigravityCloudCodeAccessToken(ctx context.Context, auth *coreauth.Auth) (string, *coreauth.Auth, error) {
	if auth == nil {
		return "", nil, fmt.Errorf("missing auth")
	}
	if !auth.HasValidAccessToken(time.Now()) {
		refreshed, errRefresh := s.forceRefreshAntigravityCloudCode(ctx, auth)
		if errRefresh != nil {
			return "", auth, errRefresh
		}
		auth = refreshed
	}
	token := antigravityCloudCodeStoredToken(auth)
	if token == "" {
		return "", auth, fmt.Errorf("antigravity access token is empty")
	}
	return token, auth, nil
}

func (s *Server) forceRefreshAntigravityCloudCode(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	if s == nil || s.handlers == nil || s.handlers.AuthManager == nil || auth == nil {
		return nil, fmt.Errorf("auth manager is unavailable")
	}
	return s.handlers.AuthManager.ForceRefreshAuth(ctx, auth.ID)
}

func (s *Server) doAntigravityCloudCodeRequest(ctx context.Context, incoming *http.Request, auth *coreauth.Auth, upstreamURL, token string, body []byte) (*http.Response, error) {
	req, errReq := http.NewRequestWithContext(ctx, http.MethodPost, upstreamURL, strings.NewReader(string(body)))
	if errReq != nil {
		return nil, errReq
	}
	if contentType := strings.TrimSpace(incoming.Header.Get("Content-Type")); contentType != "" {
		req.Header.Set("Content-Type", contentType)
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if ua := strings.TrimSpace(incoming.Header.Get("User-Agent")); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if accept := strings.TrimSpace(incoming.Header.Get("Accept")); accept != "" {
		req.Header.Set("Accept", accept)
	}
	if encoding := strings.TrimSpace(incoming.Header.Get("Accept-Encoding")); encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	for _, name := range []string{"X-Goog-User-Project", "X-Goog-Api-Client", "X-Goog-Request-Reason"} {
		if value := strings.TrimSpace(incoming.Header.Get(name)); value != "" {
			req.Header.Set(name, value)
		}
	}
	// The account track belongs to the server credential that signs this
	// request, so it is derived from that credential and never copied inbound.
	client := antigravityCloudCodeHTTPClient
	if auth != nil && antigravityhttp.ApplyAccountTrack(req, antigravity.AccountTrackForMetadata(auth.Metadata)) {
		guarded := *client
		guarded.CheckRedirect = antigravityhttp.AccountTrackRedirectPolicy(client.CheckRedirect)
		client = &guarded
	}
	return client.Do(req)
}

func antigravityCloudCodeUpstreamURL(auth *coreauth.Auth, method, rawQuery string) string {
	base := antigravity.DailyAPIEndpoint
	if auth != nil {
		if override := strings.TrimSpace(auth.Attributes["base_url"]); override != "" {
			base = override
		}
	}
	url := strings.TrimSuffix(base, "/") + "/v1internal:" + method
	if rawQuery != "" {
		url += "?" + rawQuery
	}
	return url
}

func selectAntigravityCloudCodeAuth(manager *coreauth.Manager, email string) *coreauth.Auth {
	if manager == nil {
		return nil
	}
	email = strings.TrimSpace(email)
	var fallback *coreauth.Auth
	for _, auth := range manager.List() {
		if auth == nil || !strings.EqualFold(auth.Provider, "antigravity") || auth.Disabled || auth.Status == coreauth.StatusDisabled {
			continue
		}
		if fallback == nil {
			fallback = auth
		}
		if email == "" {
			continue
		}
		_, authEmail := auth.AccountInfo()
		if strings.EqualFold(strings.TrimSpace(authEmail), email) {
			return auth
		}
	}
	if email == "" {
		return fallback
	}
	return nil
}

func antigravityCloudCodeBearer(r *http.Request) string {
	if r == nil {
		return ""
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(header) < 8 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

func antigravityCloudCodeStoredToken(auth *coreauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	token, _ := auth.Metadata["access_token"].(string)
	return strings.TrimSpace(token)
}

func lookupAntigravityCloudCodeEmail(ctx context.Context, token string) (string, error) {
	sum := sha256.Sum256([]byte(token))
	key := hex.EncodeToString(sum[:])
	now := time.Now()
	antigravityCloudCodeEmailMu.Lock()
	if entry, ok := antigravityCloudCodeEmailCache[key]; ok && now.Before(entry.expiresAt) {
		antigravityCloudCodeEmailMu.Unlock()
		return entry.email, nil
	}
	antigravityCloudCodeEmailMu.Unlock()

	lookupCtx, cancel := context.WithTimeout(ctx, antigravityCloudCodeUserInfoTimeout)
	defer cancel()
	req, errReq := http.NewRequestWithContext(lookupCtx, http.MethodGet, antigravityCloudCodeUserInfoURL, nil)
	if errReq != nil {
		return "", errReq
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, errDo := antigravityCloudCodeHTTPClient.Do(req)
	if errDo != nil {
		return "", errDo
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Warnf("antigravity cloud code: close userinfo body: %v", errClose)
		}
	}()
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if errRead != nil {
		return "", errRead
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("userinfo status %d", resp.StatusCode)
	}
	email := strings.TrimSpace(ojson.GetBytes(body, "email").String())
	if email == "" {
		return "", fmt.Errorf("userinfo email is empty")
	}
	antigravityCloudCodeEmailMu.Lock()
	antigravityCloudCodeEmailCache[key] = antigravityCloudCodeEmailCacheEntry{email: email, expiresAt: now.Add(2 * time.Minute)}
	antigravityCloudCodeEmailMu.Unlock()
	return email, nil
}

func copyAntigravityCloudCodeHeaders(dst, src http.Header) {
	for _, name := range []string{"Content-Type", "Content-Encoding", "Cache-Control", "X-Request-Id"} {
		if values := src.Values(name); len(values) > 0 {
			dst[name] = append([]string(nil), values...)
		}
	}
}

func copyAntigravityCloudCodeBody(dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	flusher, _ := dst.(http.Flusher)
	for {
		n, errRead := src.Read(buf)
		if n > 0 {
			if _, errWrite := dst.Write(buf[:n]); errWrite != nil {
				return errWrite
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if errRead == io.EOF {
			return nil
		}
		if errRead != nil {
			return errRead
		}
	}
}
