package auth

import (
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
	// SavedAt tells which of the keyring and the credentials file is current
	// when both hold credentials.
	SavedAt time.Time `json:"saved_at,omitzero"`
	// Source is where LoadTokens found the credentials; it is not stored.
	Source string `json:"-"`
}

// IsExpired checks if the access token is expired (with 5 minute buffer)
func (t *TokenStorage) IsExpired() bool {
	return time.Now().Add(5 * time.Minute).After(t.ExpiresAt)
}

// loginStore is where the saved login lives.
var loginStore = secretStore{account: KeyringUser, writeFile: writeCredentialsFile, path: func() (string, error) {
	configDir, err := getConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to get config directory: %w", err)
	}
	return filepath.Join(configDir, "credentials"), nil
}}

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
func SaveTokens(tokens *TokenStorage) error {
	return withCredentialsLock(func() error { return saveTokens(tokens) })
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
	keychainData, fileData, fileErr := loginStore.read()
	fromKeyring, keyringErr := parseTokens(keychainData, "keychain", SourceKeychain)
	var fromFile *TokenStorage
	switch {
	case os.IsNotExist(fileErr):
		fileErr = fmt.Errorf("no stored credentials found")
	case fileErr != nil:
		fileErr = fmt.Errorf("failed to read tokens from file: %w", fileErr)
	default:
		fromFile, fileErr = parseTokens(fileData, "file", SourceFile)
	}
	switch {
	case keyringErr == nil && fileErr == nil && preferFile(fromFile, fromKeyring):
		return fromFile, nil
	case keyringErr == nil:
		return fromKeyring, nil
	case fileErr == nil:
		return fromFile, nil
	default:
		return nil, fileErr
	}
}

// parseTokens decodes a stored login. A store that holds nothing is an error.
func parseTokens(data []byte, store, source string) (*TokenStorage, error) {
	if data == nil {
		return nil, keyring.ErrNotFound
	}
	var tokens TokenStorage
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokens from %s: %w", store, err)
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
