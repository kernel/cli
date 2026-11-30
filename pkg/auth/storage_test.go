package auth

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func storageFixture(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	keyring.MockInit()
	t.Cleanup(func() { setKeyring = keyring.Set })
}

func credentialsFile(t *testing.T) string {
	t.Helper()
	dir, err := getConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "credentials")
}

func TestSaveTokensFallbackReplacesStaleKeyring(t *testing.T) {
	storageFixture(t)
	if err := SaveTokens(&TokenStorage{AccessToken: "old"}); err != nil {
		t.Fatalf("SaveTokens(old) error = %v", err)
	}

	// The keychain refuses the next save, as Windows does above 2,560 bytes.
	setKeyring = func(string, string, string) error { return keyring.ErrSetDataTooBig }
	if err := SaveTokens(&TokenStorage{AccessToken: "new", Projects: []string{"proj_a"}}); err != nil {
		t.Fatalf("SaveTokens(new) error = %v", err)
	}
	if _, err := keyring.Get(KeyringService, KeyringUser); err != keyring.ErrNotFound {
		t.Fatalf("stale keychain entry remains: err = %v", err)
	}
	loaded, err := LoadTokens()
	if err != nil {
		t.Fatalf("LoadTokens() error = %v", err)
	}
	if loaded.AccessToken != "new" {
		t.Fatalf("LoadTokens() = %q, want the credentials saved to disk", loaded.AccessToken)
	}

	// Once the keychain accepts credentials again, the file is removed.
	setKeyring = keyring.Set
	if err := SaveTokens(&TokenStorage{AccessToken: "newest"}); err != nil {
		t.Fatalf("SaveTokens(newest) error = %v", err)
	}
	if _, err := os.Stat(credentialsFile(t)); !os.IsNotExist(err) {
		t.Fatalf("credentials file remains after a keychain save: err = %v", err)
	}
	if loaded, err = LoadTokens(); err != nil || loaded.AccessToken != "newest" {
		t.Fatalf("LoadTokens() = %+v, %v", loaded, err)
	}
}

func TestLoadTokensPrefersNewerCopy(t *testing.T) {
	now := time.Now().UTC()
	write := func(t *testing.T, keyringTokens, fileTokens TokenStorage) {
		t.Helper()
		data, _ := json.Marshal(keyringTokens)
		if err := keyring.Set(KeyringService, KeyringUser, string(data)); err != nil {
			t.Fatal(err)
		}
		data, _ = json.Marshal(fileTokens)
		if err := writeCredentialsFile(credentialsFile(t), data); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                string
		keyringTokens, file TokenStorage
		want                string
	}{
		{"file saved later", TokenStorage{AccessToken: "keyring", SavedAt: now.Add(-time.Hour)}, TokenStorage{AccessToken: "file", SavedAt: now}, "file"},
		{"keychain saved later", TokenStorage{AccessToken: "keyring", SavedAt: now}, TokenStorage{AccessToken: "file", SavedAt: now.Add(-time.Hour)}, "keyring"},
		// An older CLI left a long-lived token for one organization on disk and
		// saved a shorter-lived one for another in the keychain, which it used.
		{"neither stamped keeps the keychain", TokenStorage{AccessToken: "keyring", OrgID: "org_b", ExpiresAt: now}, TokenStorage{AccessToken: "file", OrgID: "org_a", ExpiresAt: now.Add(24 * time.Hour)}, "keyring"},
		{"only the file stamped", TokenStorage{AccessToken: "keyring", ExpiresAt: now.Add(time.Hour)}, TokenStorage{AccessToken: "file", SavedAt: now}, "file"},
		{"only the keychain stamped", TokenStorage{AccessToken: "keyring", SavedAt: now}, TokenStorage{AccessToken: "file", ExpiresAt: now.Add(time.Hour)}, "keyring"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storageFixture(t)
			write(t, tc.keyringTokens, tc.file)
			loaded, err := LoadTokens()
			if err != nil {
				t.Fatalf("LoadTokens() error = %v", err)
			}
			if loaded.AccessToken != tc.want {
				t.Fatalf("LoadTokens() = %q, want %q", loaded.AccessToken, tc.want)
			}
		})
	}
}

func TestConcurrentSavesKeepOneCopy(t *testing.T) {
	storageFixture(t)
	// The keychain refuses large credentials and accepts small ones, so the
	// two saves below take different paths and each cleans up the other store.
	setKeyring = func(service, user, data string) error {
		if strings.Contains(data, "large") {
			return keyring.ErrSetDataTooBig
		}
		return keyring.Set(service, user, data)
	}
	for round := range 25 {
		var wg sync.WaitGroup
		for _, token := range []string{"large", "small"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := SaveTokens(&TokenStorage{AccessToken: token}); err != nil {
					t.Errorf("SaveTokens(%s) error = %v", token, err)
				}
			}()
		}
		wg.Wait()
		loaded, err := LoadTokens()
		if err != nil {
			t.Fatalf("round %d: LoadTokens() error = %v", round, err)
		}
		if loaded.AccessToken != "large" && loaded.AccessToken != "small" {
			t.Fatalf("round %d: LoadTokens() = %q", round, loaded.AccessToken)
		}
	}
}

func TestConcurrentCommandsRefreshOnce(t *testing.T) {
	storageFixture(t)
	t.Setenv("KERNEL_API_KEY", "")
	var mu sync.Mutex
	valid, generation, requests := "refresh-0", 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		requests++
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("refresh_token") != valid {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		generation++
		valid = fmt.Sprintf("refresh-%d", generation)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": fmt.Sprintf("access-%d", generation), "refresh_token": valid,
			"token_type": "Bearer", "expires_in": 600, "access_scope": "organization",
		})
	}))
	defer server.Close()
	if err := SaveTokens(&TokenStorage{
		AccessToken: "access-0", RefreshToken: "refresh-0", ExpiresAt: time.Now().Add(-time.Minute),
		AuthBaseURL: server.URL, OAuthClientID: "client-id",
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := GetAuthenticatedClient(); err != nil {
				t.Errorf("GetAuthenticatedClient() error = %v", err)
			}
		}()
	}
	wg.Wait()
	if requests != 1 {
		t.Fatalf("token requests = %d, want 1: commands that start together refresh once", requests)
	}
	loaded, err := LoadTokens()
	if err != nil || loaded.RefreshToken != "refresh-1" {
		t.Fatalf("LoadTokens() = %+v, %v", loaded, err)
	}
}

// TestCredentialsLockExcludesOtherProcesses holds the lock in a child process
// and checks that this process waits for it.
func TestCredentialsLockExcludesOtherProcesses(t *testing.T) {
	if os.Getenv("KERNEL_TEST_HOLD_CREDENTIALS_LOCK") == "1" {
		_ = withCredentialsLock(func() error {
			fmt.Println("locked")
			time.Sleep(500 * time.Millisecond)
			return nil
		})
		return
	}
	storageFixture(t)
	child := exec.Command(os.Args[0], "-test.run=^TestCredentialsLockExcludesOtherProcesses$")
	child.Env = append(os.Environ(), "KERNEL_TEST_HOLD_CREDENTIALS_LOCK=1")
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("child did not take the lock: %q, %v", line, err)
	}
	start := time.Now()
	if err := withCredentialsLock(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Fatalf("took the lock after %s while another process held it", waited)
	}
}

// saveToFile saves a login whose access token is accessToken while the
// keychain refuses it.
func saveToFile(t *testing.T, accessToken string) {
	t.Helper()
	setKeyring = func(string, string, string) error { return keyring.ErrSetDataTooBig }
	if err := SaveTokens(&TokenStorage{AccessToken: accessToken}); err != nil {
		t.Fatalf("SaveTokens(%s) error = %v", accessToken, err)
	}
}

// requireLoginIn checks that the file at path holds the login whose access
// token is accessToken.
func requireLoginIn(t *testing.T, path, accessToken string) {
	t.Helper()
	var tokens TokenStorage
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &tokens) != nil || tokens.AccessToken != accessToken {
		t.Fatalf("%s holds %q, %v, want the login %q", path, data, err, accessToken)
	}
}

// TestCredentialsFileOnDisk covers what a user whose keychain refuses the
// login has on disk: one owner-only file at the path older CLI versions used,
// written in place.
func TestCredentialsFileOnDisk(t *testing.T) {
	storageFixture(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "kernel")
	path := filepath.Join(dir, "credentials")

	saveToFile(t, "first")
	// A second name for the file shows the next save only if that save writes
	// into the same file. A symbolic link, a file mounted from elsewhere and
	// access control set on the file all depend on that.
	sameFile := filepath.Join(t.TempDir(), "same-file")
	if err := os.Link(path, sameFile); err != nil {
		t.Fatalf("the first save left no credentials file at %s: %v", path, err)
	}
	saveToFile(t, "second")
	requireLoginIn(t, sameFile, "second")
	loaded, err := LoadTokens()
	if err != nil || loaded.AccessToken != "second" || loaded.Source != SourceFile {
		t.Fatalf("LoadTokens() = %+v, %v, want the second save from the file", loaded, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"credentials", "credentials.lock"}; !slices.Equal(names, want) {
		t.Fatalf("config directory holds %q, want %q", names, want)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{path: 0600, dir: 0700} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
				t.Fatalf("%s mode = %v, %v, want %v", name, info.Mode().Perm(), err, want)
			}
		}
	}
}

// TestSavedLoginKeepsItsKeychainEntry pins the keychain entry by value: a
// login saved by an earlier CLI version is found only under these names.
func TestSavedLoginKeepsItsKeychainEntry(t *testing.T) {
	storageFixture(t)
	if err := keyring.Set("kernel-cli", "oauth-tokens", `{"access_token":"from-an-earlier-version"}`); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadTokens()
	if err != nil || loaded.AccessToken != "from-an-earlier-version" || loaded.Source != SourceKeychain {
		t.Fatalf("LoadTokens() = %+v, %v, want the login an earlier version saved", loaded, err)
	}
	if err := SaveTokens(&TokenStorage{AccessToken: "new"}); err != nil {
		t.Fatal(err)
	}
	data, err := keyring.Get("kernel-cli", "oauth-tokens")
	if err != nil || !strings.Contains(data, `"access_token":"new"`) {
		t.Fatalf("keychain entry = %q, %v, want the new login", data, err)
	}
}

func TestLoadTokensWithoutALogin(t *testing.T) {
	storageFixture(t)
	if _, err := LoadTokens(); err == nil || err.Error() != "no stored credentials found" {
		t.Fatalf("LoadTokens() error = %v, want no stored credentials found", err)
	}
}

// A copy that cannot be decoded is passed over for the other one, and a
// credentials file that is the only copy says what is wrong with it.
func TestLoadTokensWithAnUnreadableCopy(t *testing.T) {
	const valid, corrupt = `{"access_token":"valid"}`, `{"access_token":`
	for _, tc := range []struct {
		name           string
		keychain, file string
		want, wantErr  string
	}{
		{"corrupt keychain entry beside a file", corrupt, valid, "valid", ""},
		{"corrupt file beside a keychain entry", valid, corrupt, "valid", ""},
		{"corrupt keychain entry alone", corrupt, "", "", "no stored credentials found"},
		{"corrupt file alone", "", corrupt, "", "failed to unmarshal tokens from file: unexpected end of JSON input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storageFixture(t)
			if tc.keychain != "" {
				if err := keyring.Set(KeyringService, KeyringUser, tc.keychain); err != nil {
					t.Fatal(err)
				}
			}
			if tc.file != "" {
				if err := os.WriteFile(credentialsFile(t), []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			loaded, err := LoadTokens()
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("LoadTokens() error = %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || loaded.AccessToken != tc.want {
				t.Fatalf("LoadTokens() = %+v, %v, want the copy that can be read", loaded, err)
			}
		})
	}
}

func TestDeleteTokens(t *testing.T) {
	t.Run("removes both copies", func(t *testing.T) {
		storageFixture(t)
		if err := SaveTokens(&TokenStorage{AccessToken: "keychain"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(credentialsFile(t), []byte(`{"access_token":"file"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := DeleteTokens(); err != nil {
			t.Fatalf("DeleteTokens() error = %v", err)
		}
		if _, err := LoadTokens(); err == nil {
			t.Fatal("LoadTokens() found a login after DeleteTokens")
		}
	})
	t.Run("nothing in the keychain is not an error", func(t *testing.T) {
		storageFixture(t)
		if err := os.WriteFile(credentialsFile(t), []byte(`{"access_token":"file"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := DeleteTokens(); err != nil {
			t.Fatalf("DeleteTokens() error = %v", err)
		}
		if _, err := os.Stat(credentialsFile(t)); !os.IsNotExist(err) {
			t.Fatalf("credentials file remains: err = %v", err)
		}
	})
	t.Run("a keychain failure is returned", func(t *testing.T) {
		storageFixture(t)
		if err := os.WriteFile(credentialsFile(t), []byte(`{"access_token":"file"}`), 0600); err != nil {
			t.Fatal(err)
		}
		locked := errors.New("keychain is locked")
		keyring.MockInitWithError(locked)
		t.Cleanup(keyring.MockInit)
		if err := DeleteTokens(); !errors.Is(err, locked) {
			t.Fatalf("DeleteTokens() error = %v, want the keychain failure", err)
		}
		if _, err := os.Stat(credentialsFile(t)); !os.IsNotExist(err) {
			t.Fatalf("credentials file remains: err = %v", err)
		}
	})
}
