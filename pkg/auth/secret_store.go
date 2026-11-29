package auth

import (
	"os"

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
	// path returns the file the document falls back to.
	path func() (string, error)
	// fileOnly keeps the document out of the keychain.
	fileOnly bool
	// writeFile writes the document to the file at path.
	writeFile func(path string, data []byte) error
}

// read returns the document from each place that holds one. fileErr is why
// the file could not be read, including when it does not exist.
func (s secretStore) read() (fromKeychain, fromFile []byte, fileErr error) {
	if !s.fileOnly {
		if data, err := keyring.Get(KeyringService, s.account); err == nil {
			fromKeychain = []byte(data)
		}
	}
	path, err := s.path()
	if err != nil {
		return fromKeychain, nil, err
	}
	fromFile, fileErr = os.ReadFile(path)
	return fromKeychain, fromFile, fileErr
}

// save stores the document in the keychain, or in the file when the keychain
// refuses it, and removes the copy it did not write.
func (s secretStore) save(data []byte) error {
	path, pathErr := s.path()
	if !s.fileOnly {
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
	if s.fileOnly {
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
