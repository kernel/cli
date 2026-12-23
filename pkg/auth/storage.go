package auth

import (
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	KeyringService = "kernel-cli"
	KeyringUser    = "oauth-tokens"
)

// TokenStorage represents stored authentication tokens
type TokenStorage struct {
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token"`
	ExpiresAt     time.Time `json:"expires_at"`
	OrgID         string    `json:"org_id"`
	AccessScope   string    `json:"access_scope,omitempty"`
	ProjectID     string    `json:"project_id,omitempty"`
	AuthBaseURL   string    `json:"auth_base_url,omitempty"`
	OAuthClientID string    `json:"oauth_client_id,omitempty"`
	Projects      []string  `json:"projects,omitempty"` // projects a native grant is limited to; empty means all
	// ScopeRecorded is set by CLI versions that record Projects. Credentials
	// saved without it may be limited to projects the CLI does not know about.
	ScopeRecorded bool `json:"scope_recorded,omitempty"`
	// TokenType is TokenTypeDPoP for a login bound to a proof key, and empty
	// for a Bearer login.
	TokenType string `json:"token_type,omitempty"`
	// DPoPKey is the thumbprint of the proof key of a DPoP login. The key is
	// stored on its own, never with the tokens.
	DPoPKey string `json:"dpop_key,omitempty"`
	// SavedAt tells which of the keyring and the credentials file is current
	// when both hold credentials.
	SavedAt time.Time `json:"saved_at,omitzero"`
	// Source is where LoadTokens found the credentials; it is not stored.
	Source string `json:"-"`
	// dpopKey is a new login's proof key, which SaveTokens stores.
	dpopKey *ecdsa.PrivateKey
}

// IsDPoP reports whether the login's tokens are bound to a proof key.
func (t *TokenStorage) IsDPoP() bool {
	return t.TokenType == TokenTypeDPoP
}

// IsExpired checks if the access token is expired (with 5 minute buffer)
func (t *TokenStorage) IsExpired() bool {
	return time.Now().Add(5 * time.Minute).After(t.ExpiresAt)
}

// loginStore is where the saved login lives.
var loginStore = secretStore{account: KeyringUser, file: "credentials", writeFile: writeCredentialsFile}

// writeCredentialsFile writes the saved login to the file at path in place,
// keeping what the file already has: a symbolic link or a mount it is reached
// through, and access control set on it that a new file would not get.
func writeCredentialsFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write tokens to file: %w", err)
	}
	return nil
}

// Token storage sources, as reported in TokenStorage.Source.
const (
	SourceKeychain = "OS Keychain"
	SourceFile     = "Local file (~/.config/kernel/credentials)"
)

// credentialsLockTimeout bounds how long one CLI process waits while another
// saves or refreshes credentials; a refresh takes at most tokenExchangeTimeout.
const credentialsLockTimeout = tokenExchangeTimeout + 10*time.Second

// credentialsMu serializes credential access within one process; the lock
// file serializes it across processes.
var credentialsMu sync.Mutex

// withCredentialsLock runs fn while holding a lock file in the config
// directory, so CLI processes read, save, and refresh credentials one at a
// time.
func withCredentialsLock(fn func() error) error {
	credentialsMu.Lock()
	defer credentialsMu.Unlock()
	configDir, err := getConfigDir()
	if err != nil {
		return fmt.Errorf("failed to get config directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(configDir, "credentials.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("failed to open credentials lock: %w", err)
	}
	defer f.Close()
	deadline := time.Now().Add(credentialsLockTimeout)
	for {
		locked, err := tryLockFile(f)
		if err != nil {
			return fmt.Errorf("failed to lock credentials: %w", err)
		}
		if locked {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for another kernel process to update credentials")
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = unlockFile(f) }()
	return fn()
}

// SaveTokens stores authentication tokens in the OS keychain, or in the
// credentials file when the keychain refuses them (for example when they are
// too large). Whichever store is written becomes the one LoadTokens reads.
// A new DPoP login's key is stored first; the login it replaces keeps its
// tokens and key unless the new one is saved.
func SaveTokens(tokens *TokenStorage) error {
	return withCredentialsLock(func() error {
		previous := savedDPoPKeys()
		if tokens.dpopKey != nil {
			if err := saveDPoPKey(tokens.dpopKey); err != nil {
				return err
			}
		}
		if err := saveTokens(tokens); err != nil {
			if tokens.dpopKey != nil {
				deleteDPoPKey(tokens.DPoPKey)
			}
			return err
		}
		for _, thumbprint := range previous {
			if thumbprint != tokens.DPoPKey {
				deleteDPoPKey(thumbprint)
			}
		}
		return nil
	})
}

// savedDPoPKeys returns the keys the logins in the keychain and the
// credentials file are bound to. The caller holds the credentials lock.
func savedDPoPKeys() []string {
	var keys []string
	if data, ok := loginStore.readKeychain(); ok {
		if tokens, err := decodeTokens(data, SourceKeychain); err == nil && tokens.DPoPKey != "" {
			keys = append(keys, tokens.DPoPKey)
		}
	}
	if tokens, err := loadTokensFromFile(); err == nil && tokens.DPoPKey != "" {
		keys = append(keys, tokens.DPoPKey)
	}
	return keys
}

func saveTokens(tokens *TokenStorage) error {
	stamped := *tokens
	stamped.SavedAt = time.Now().UTC()
	data, err := json.Marshal(stamped)
	if err != nil {
		return fmt.Errorf("failed to marshal tokens: %w", err)
	}

	return loginStore.save(data)
}

// LoadTokens retrieves authentication tokens from the keychain or the
// credentials file. When both hold credentials, the newer copy wins.
func LoadTokens() (*TokenStorage, error) {
	var tokens *TokenStorage
	err := withCredentialsLock(func() error {
		var err error
		tokens, err = loadTokens()
		return err
	})
	return tokens, err
}

func loadTokens() (*TokenStorage, error) {
	var fromKeyring *TokenStorage
	if data, ok := loginStore.readKeychain(); ok {
		fromKeyring, _ = decodeTokens(data, SourceKeychain)
	}
	fromFile, fileErr := loadTokensFromFile()
	switch {
	case fromKeyring != nil && fileErr == nil && preferFile(fromFile, fromKeyring):
		return fromFile, nil
	case fromKeyring != nil:
		return fromKeyring, nil
	default:
		return fromFile, fileErr
	}
}

// loadTokensFromFile loads the login from the credentials file.
func loadTokensFromFile() (*TokenStorage, error) {
	data, err := loginStore.readFile()
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("no stored credentials found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read tokens from file: %w", err)
	}
	tokens, err := decodeTokens(data, SourceFile)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokens from file: %w", err)
	}
	return tokens, nil
}

// decodeTokens decodes a stored login that LoadTokens found in source.
func decodeTokens(data []byte, source string) (*TokenStorage, error) {
	var tokens TokenStorage
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, err
	}
	tokens.Source = source
	return &tokens, nil
}

// preferFile reports whether the credentials file is newer than the keychain
// entry. Only copies stamped by SaveTokens can be compared; when neither is
// stamped the keychain wins, as it did before SavedAt existed.
func preferFile(file, keychain *TokenStorage) bool {
	if file.SavedAt.IsZero() || keychain.SavedAt.IsZero() {
		return !file.SavedAt.IsZero()
	}
	return file.SavedAt.After(keychain.SavedAt)
}

// DeleteTokens removes stored authentication tokens
func DeleteTokens() error {
	return withCredentialsLock(func() error {
		for _, thumbprint := range savedDPoPKeys() {
			deleteDPoPKey(thumbprint)
		}

		// Try to delete from keychain
		err := loginStore.deleteFromKeychain()

		// Also try to delete file storage (ignore errors)
		_ = loginStore.deleteFile()

		// Return keychain error if it exists and it's not "not found"
		if err != nil && err != keyring.ErrNotFound {
			return fmt.Errorf("failed to delete tokens from keychain: %w", err)
		}

		return nil
	})
}

// getConfigDir returns the CLI configuration directory
func getConfigDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	configDir := filepath.Join(homeDir, ".config", "kernel")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return "", err
	}

	return configDir, nil
}
