package opencodego

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	log "github.com/sirupsen/logrus"
)

// ModelRoute is the upstream protocol and URL for one Go model.
type ModelRoute struct {
	ID             string
	Name           string
	RecommendedAPI string
	BaseURL        string
	Path           string
}

type catalogCache struct {
	mu        sync.Mutex
	fetchedAt time.Time
	models    []*registry.ModelInfo
	routes    map[string]ModelRoute
}

var liveCatalog catalogCache

var catalogURL = GoModelsURL

const catalogTTL = 15 * time.Minute

type catalogResponse struct {
	Data []catalogModel `json:"data"`
}

type catalogModel struct {
	ID             string                    `json:"id"`
	Name           string                    `json:"name"`
	RecommendedAPI string                    `json:"recommended_api"`
	API            map[string]catalogAPIDesc `json:"api"`
}

type catalogAPIDesc struct {
	BaseURL string `json:"base_url"`
}

// Models returns the cached Go catalog, refreshing it when stale.
func Models(ctx context.Context, client *http.Client) []*registry.ModelInfo {
	models, _ := loadCatalog(ctx, client)
	out := make([]*registry.ModelInfo, len(models))
	copy(out, models)
	return out
}

// RouteFor returns the upstream route for a Go model ID.
func RouteFor(ctx context.Context, client *http.Client, modelID string) ModelRoute {
	_, routes := loadCatalog(ctx, client)
	modelID = NormalizeModelID(modelID)
	if route, ok := routes[modelID]; ok {
		return route
	}
	return defaultRoute(modelID)
}

// NormalizeModelID strips the opencode-go prefix and thinking suffix host.
func NormalizeModelID(modelID string) string {
	modelID = strings.TrimSpace(modelID)
	modelID = strings.TrimPrefix(modelID, ProviderID+"/")
	if idx := strings.Index(modelID, "("); idx > 0 {
		modelID = modelID[:idx]
	}
	return strings.TrimSpace(modelID)
}

func loadCatalog(ctx context.Context, client *http.Client) ([]*registry.ModelInfo, map[string]ModelRoute) {
	liveCatalog.mu.Lock()
	defer liveCatalog.mu.Unlock()
	if time.Since(liveCatalog.fetchedAt) < catalogTTL && len(liveCatalog.models) > 0 {
		return liveCatalog.models, liveCatalog.routes
	}
	models, routes, err := fetchCatalog(ctx, client)
	if err != nil {
		log.Warnf("opencode-go: catalog refresh failed: %v", err)
		if len(liveCatalog.models) > 0 {
			return liveCatalog.models, liveCatalog.routes
		}
		return nil, map[string]ModelRoute{}
	}
	liveCatalog.models = models
	liveCatalog.routes = routes
	liveCatalog.fetchedAt = time.Now()
	return models, routes
}

func fetchCatalog(ctx context.Context, client *http.Client) ([]*registry.ModelInfo, map[string]ModelRoute, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CLIProxyAPI")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("opencode-go: close catalog body error: %v", errClose)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("catalog status %d", resp.StatusCode)
	}
	var parsed catalogResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, nil, err
	}
	models := make([]*registry.ModelInfo, 0, len(parsed.Data))
	routes := make(map[string]ModelRoute, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		recommended := strings.TrimSpace(item.RecommendedAPI)
		if recommended == "embeddings" || recommended == "systemone" {
			continue
		}
		route := routeFromCatalog(item)
		routes[id] = route
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = id
		}
		models = append(models, &registry.ModelInfo{
			ID:          id,
			Object:      "model",
			Type:        ProviderID,
			OwnedBy:     ProviderID,
			DisplayName: name,
		})
	}
	return models, routes, nil
}

func routeFromCatalog(item catalogModel) ModelRoute {
	api := strings.TrimSpace(item.RecommendedAPI)
	if api == "" {
		api = "chat-completions"
	}
	route := defaultRoute(item.ID)
	route.Name = item.Name
	route.RecommendedAPI = api
	if desc, ok := item.API[api]; ok && strings.TrimSpace(desc.BaseURL) != "" {
		route.BaseURL = strings.TrimRight(desc.BaseURL, "/")
	}
	switch api {
	case "responses":
		route.Path = "/responses"
		if route.BaseURL == "" {
			route.BaseURL = GoOpenAIBaseURL
		}
	case "messages":
		route.Path = "/messages"
		if route.BaseURL == "" {
			route.BaseURL = GoAnthropicBaseURL
		}
	case "interactions", "generate-content":
		route.Path = "/models/" + item.ID + ":generateContent"
		if route.BaseURL == "" {
			route.BaseURL = GoGoogleBaseURL
		}
	default:
		route.RecommendedAPI = "chat-completions"
		route.Path = "/chat/completions"
		if route.BaseURL == "" {
			route.BaseURL = GoOpenAIBaseURL
		}
	}
	return route
}

func defaultRoute(modelID string) ModelRoute {
	return ModelRoute{
		ID:             modelID,
		RecommendedAPI: "chat-completions",
		BaseURL:        GoOpenAIBaseURL,
		Path:           "/chat/completions",
	}
}

// ResetCatalogForTest clears the in-memory catalog cache.
func ResetCatalogForTest() {
	liveCatalog.mu.Lock()
	defer liveCatalog.mu.Unlock()
	liveCatalog.fetchedAt = time.Time{}
	liveCatalog.models = nil
	liveCatalog.routes = nil
	catalogURL = GoModelsURL
}

// SetCatalogURLForTest points catalog fetches at a test server.
func SetCatalogURLForTest(rawURL string) {
	catalogURL = rawURL
}
