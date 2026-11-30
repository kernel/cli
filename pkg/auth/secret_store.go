package auth

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

// setKeyring is keyring.Set, replaceable in tests that need it to fail.
var setKeyring = keyring.Set

// secretStore keeps one small document in the OS keychain, or in a file only
// its owner can read when the keychain refuses it (for example when it is too
// large) or is not used. A save leaves the document in one of the two; which
// copy is current when both exist is for the caller to decide.
type secretStore struct {
	// account is the keychain account the document is stored under.
	account string
	// file is the name of the file the document falls back to.
	file string
	// dir holds the file when set, and the document is then kept out of the
	// keychain. When empty the file is in the CLI configuration directory.
	dir string
	// writeFile writes the document to the file at path.
	writeFile func(path string, data []byte) error
}

// path returns the file the document falls back to.
func (s secretStore) path() (string, error) {
	dir := s.dir
	if dir == "" {
		var err error
		if dir, err = getConfigDir(); err != nil {
			return "", fmt.Errorf("failed to get config directory: %w", err)
		}
	}
	return filepath.Join(dir, s.file), nil
}

// readKeychain returns the copy in the keychain and whether there is one.
func (s secretStore) readKeychain() ([]byte, bool) {
	if s.dir != "" {
		return nil, false
	}
	data, err := keyring.Get(KeyringService, s.account)
	return []byte(data), err == nil
}

// readFile returns the copy in the file. The error is why it could not be
// read, including when it does not exist.
func (s secretStore) readFile() ([]byte, error) {
	path, err := s.path()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// save stores the document in the keychain, or in the file when the keychain
// refuses it, and removes the copy it did not write.
func (s secretStore) save(data []byte) error {
	path, pathErr := s.path()
	if s.dir == "" {
		if err := setKeyring(KeyringService, s.account, string(data)); err == nil {
			if pathErr == nil {
				_ = os.Remove(path)
			}
			return nil
		}
	}
	if pathErr != nil {
		return pathErr
	}
	if err := s.writeFile(path, data); err != nil {
		return err
	}
	// The keychain may still hold an older copy. Callers prefer the newer one
	// even if this delete fails.
	_ = s.deleteFromKeychain()
	return nil
}

func (s secretStore) deleteFromKeychain() error {
	if s.dir != "" {
		return nil
	}
	return keyring.Delete(KeyringService, s.account)
}

func (s secretStore) deleteFile() error {
	path, err := s.path()
	if err != nil {
		return err
	}
	return os.Remove(path)
}
