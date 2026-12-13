package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"

	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/lib/credentials"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/pterm/pterm"
)

// Credential is a way commands authenticate to the Kernel API.
type Credential int

const (
	// CredentialAPIKey is the key in KERNEL_API_KEY.
	CredentialAPIKey Credential = iota
	// CredentialFederation is workload identity federation through the rule
	// in KERNEL_FEDERATION_RULE_ID.
	CredentialFederation
	// CredentialSavedLogin is the login saved by "kernel login", if any.
	CredentialSavedLogin
)

// ActiveCredential reports which credential commands authenticate with. An
// API key comes first, then workload identity federation, then a saved login.
// The first one configured is used even when it then fails: a later one is
// never tried in its place.
func ActiveCredential() Credential {
	switch {
	case os.Getenv("KERNEL_API_KEY") != "":
		return CredentialAPIKey
	case os.Getenv(credentials.EnvFederationRuleID) != "":
		return CredentialFederation
	default:
		return CredentialSavedLogin
	}
}

// GetAuthenticatedClient returns a Kernel client with appropriate authentication
func GetAuthenticatedClient(opts ...option.RequestOption) (*kernel.Client, error) {
	switch ActiveCredential() {
	case CredentialAPIKey:
		pterm.Debug.Println("Using API key authentication")

		authOpts := append(opts, option.WithHeader("Authorization", "Bearer "+os.Getenv("KERNEL_API_KEY")))
		client := kernel.NewClient(authOpts...)
		return &client, nil
	case CredentialFederation:
		pterm.Debug.Println("Using workload identity federation")
		federation, err := newFederation()
		if err != nil {
			return nil, err
		}
		if _, err := federation.tokens.Token(context.Background()); err != nil {
			return nil, err
		}
		authOpts := append(opts,
			option.WithHeader("Authorization", federationPlaceholder),
			option.WithMiddleware(federation.middleware),
		)
		client := kernel.NewClient(authOpts...)
		return &client, nil
	}

	tokens, err := LoadTokens()
	if err == nil {
		// Check if access token is expired and refresh if needed
		if tokens.IsExpired() {
			if tokens.RefreshToken == "" {
				return nil, errSessionEnded
			}
			refreshed, refreshErr := refreshStoredTokens(context.Background())
			if refreshErr != nil {
				pterm.Warning.Printf("Failed to refresh tokens: %v\n", refreshErr)
				pterm.Info.Println("Please run 'kernel login' to re-authenticate")
				return nil, fmt.Errorf("expired credentials, please re-authenticate: %w", refreshErr)
			}
			tokens = refreshed
		}

		// Authenticate each request with the current saved access token, refreshing it when it
		// expires, so long-running commands (e.g. `kernel browsers attach`) keep working past the
		// access token's short lifetime instead of failing every later request with 401.
		login := &savedLogin{tokens: tokens}
		authOpts := append(opts,
			option.WithHeader("Authorization", savedLoginPlaceholder),
			option.WithMiddleware(login.middleware),
		)
		client := kernel.NewClient(authOpts...)
		return &client, nil
	}

	// No authentication available
	return nil, fmt.Errorf("no authentication available. Please run 'kernel login' or set KERNEL_API_KEY environment variable")
}

// errSessionEnded is returned when the saved access token has expired and
// there is no refresh token to renew it.
var errSessionEnded = errors.New("session ended, please run 'kernel login' to sign in again")

// refreshStoredTokens refreshes the stored credentials while holding the
// credentials lock. It re-reads them first, so when another CLI process has
// already refreshed, its tokens are used and the consumed refresh token is
// never presented again.
func refreshStoredTokens(ctx context.Context) (*TokenStorage, error) {
	var tokens *TokenStorage
	err := withCredentialsLock(func() error {
		current, err := loadTokens()
		if err != nil {
			return err
		}
		if !current.IsExpired() {
			tokens = current
			return nil
		}
		if current.RefreshToken == "" {
			return errSessionEnded
		}
		pterm.Debug.Println("Access token expired, attempting refresh...")
		refreshed, err := RefreshTokens(ctx, current)
		if errors.Is(err, errRefreshTokenRejected) {
			forgetRefreshToken(current.RefreshToken)
		}
		if err != nil {
			return err
		}
		if err := saveTokens(refreshed); err != nil {
			pterm.Warning.Printf("Failed to save refreshed tokens: %v\n", err)
		}
		pterm.Debug.Println("Successfully refreshed access token")
		tokens = refreshed
		return nil
	})
	return tokens, err
}

// forgetRefreshToken removes a refresh token the auth server rejected from the
// saved credentials, so later commands ask the user to sign in instead of
// presenting it again. The caller holds the credentials lock. Credentials that
// another process has since replaced are left alone.
func forgetRefreshToken(rejected string) {
	current, err := loadTokens()
	if err != nil || current.RefreshToken != rejected {
		return
	}
	current.RefreshToken = ""
	if err := saveTokens(current); err != nil {
		pterm.Warning.Printf("Failed to save credentials: %v\n", err)
	}
}

// savedLoginPlaceholder is the Authorization header requests start with when
// authenticating with the saved login. savedLogin.middleware replaces it with
// the current access token; requests that set their own Authorization keep it.
const savedLoginPlaceholder = "Bearer saved-login"

// savedLogin authenticates requests with the login saved by "kernel login",
// refreshing the access token whenever it expires during the process's life.
type savedLogin struct {
	mu     sync.Mutex
	tokens *TokenStorage
}

// current returns a usable access token, refreshing the saved login first when
// the one in hand has expired. Another process may already have refreshed it.
func (s *savedLogin) current(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.tokens.IsExpired() {
		return s.tokens.AccessToken, nil
	}
	refreshed, err := refreshStoredTokens(ctx)
	if err != nil {
		return "", err
	}
	s.tokens = refreshed
	return refreshed.AccessToken, nil
}

func (s *savedLogin) middleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	if req.Header.Get("Authorization") != savedLoginPlaceholder {
		return next(req)
	}
	token, err := s.current(req.Context())
	if err != nil {
		return unauthenticated(req, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return next(req)
}
