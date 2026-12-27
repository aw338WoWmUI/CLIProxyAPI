package opencodego

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
)

// TokenStorage is the on-disk OpenCode Go OAuth credential.
type TokenStorage struct {
	AccessToken  string         `json:"access_token"`
	RefreshToken string         `json:"refresh_token"`
	TokenType    string         `json:"token_type,omitempty"`
	Expired      string         `json:"expired,omitempty"`
	Email        string         `json:"email,omitempty"`
	AccountID    string         `json:"account_id,omitempty"`
	OrgID        string         `json:"org_id,omitempty"`
	OrgName      string         `json:"org_name,omitempty"`
	Server       string         `json:"server,omitempty"`
	Type         string         `json:"type"`
	Metadata     map[string]any `json:"-"`
}

// SetMetadata stores extra fields that are flattened into the auth file.
func (ts *TokenStorage) SetMetadata(meta map[string]any) {
	ts.Metadata = meta
}

// SaveTokenToFile writes the credential atomically.
func (ts *TokenStorage) SaveTokenToFile(authFilePath string) error {
	misc.LogSavingCredentials(authFilePath)
	if ts.Type == "" {
		ts.Type = ProviderID
	}
	if ts.Server == "" {
		ts.Server = DefaultConsoleServer
	}
	if ts.TokenType == "" {
		ts.TokenType = "Bearer"
	}
	if err := os.MkdirAll(filepath.Dir(authFilePath), 0o700); err != nil {
		return fmt.Errorf("failed to create directory: %v", err)
	}
	data, errMerge := misc.MergeMetadata(ts, ts.Metadata)
	if errMerge != nil {
		return fmt.Errorf("failed to merge metadata: %w", errMerge)
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetIndent("", "  ")
	if errEncode := encoder.Encode(data); errEncode != nil {
		return fmt.Errorf("failed to encode token data: %w", errEncode)
	}
	if errWrite := misc.WriteFileAtomic(authFilePath, buf.Bytes(), 0o600); errWrite != nil {
		return fmt.Errorf("failed to write token to file: %w", errWrite)
	}
	return nil
}

// StorageFromBundle builds a token file from a completed sign-in.
func StorageFromBundle(bundle *AuthBundle) *TokenStorage {
	storage := &TokenStorage{
		Type:   ProviderID,
		Server: DefaultConsoleServer,
	}
	if bundle == nil {
		return storage
	}
	storage.AccessToken = bundle.Token.AccessToken
	storage.RefreshToken = bundle.Token.RefreshToken
	storage.TokenType = bundle.Token.TokenType
	storage.Email = bundle.User.Email
	storage.AccountID = bundle.User.ID
	storage.OrgID = bundle.Org.ID
	storage.OrgName = bundle.Org.Name
	storage.Server = NormalizeServer(bundle.Server)
	if !bundle.ExpiresAt.IsZero() {
		storage.Expired = bundle.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return storage
}
