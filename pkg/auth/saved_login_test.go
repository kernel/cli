package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/lib/credentials"
	"github.com/kernel/kernel-go-sdk/option"
)

// A long-running command (such as `kernel browsers attach`) must keep authenticating after
// the access token it started with expires, by refreshing the saved login on demand.
func TestSavedLoginRefreshesDuringLongRunningCommand(t *testing.T) {
	storageFixture(t)
	t.Setenv("KERNEL_API_KEY", "")
	t.Setenv(credentials.EnvFederationRuleID, "")

	var refreshes atomic.Int32
	authServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600,
		})
	}))
	t.Cleanup(authServer.Close)

	var mu sync.Mutex
	var seen []string
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s"}`))
	}))
	t.Cleanup(apiServer.Close)

	// Valid now (IsExpired refreshes 5 minutes early), expired a moment later.
	if err := SaveTokens(&TokenStorage{
		AccessToken: "access-0", RefreshToken: "refresh-0", ExpiresAt: time.Now().Add(5*time.Minute + 300*time.Millisecond),
		OrgID: "org", AuthBaseURL: authServer.URL, OAuthClientID: "client-id",
	}); err != nil {
		t.Fatal(err)
	}
	client, err := GetAuthenticatedClient(option.WithBaseURL(apiServer.URL), option.WithMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	get := func(opts ...option.RequestOption) {
		t.Helper()
		if _, err := client.Browsers.Get(ctx, "s", kernel.BrowserGetParams{}, opts...); err != nil {
			t.Fatalf("Browsers.Get: %v", err)
		}
	}

	get()
	time.Sleep(400 * time.Millisecond)
	get()
	get()
	get(option.WithHeader("Authorization", "Bearer caller-supplied"))

	mu.Lock()
	defer mu.Unlock()
	want := []string{"Bearer access-0", "Bearer access-1", "Bearer access-1", "Bearer caller-supplied"}
	if len(seen) != len(want) {
		t.Fatalf("Authorization headers = %q, want %q", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("Authorization headers = %q, want %q", seen, want)
		}
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
	saved, err := LoadTokens()
	if err != nil {
		t.Fatal(err)
	}
	if saved.AccessToken != "access-1" {
		t.Fatalf("saved access token = %q, want the refreshed one persisted", saved.AccessToken)
	}
}
