package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	// DefaultAuthBaseURL is Kernel's authorization server.
	DefaultAuthBaseURL = "https://auth.onkernel.com"

	// OAuth client configuration
	DefaultClientID = "hmFrJn9hKDV2N02M"

	// tokenExchangeTimeout bounds the token/refresh HTTP calls so a stalled auth
	// server surfaces as an error instead of hanging the CLI indefinitely.
	tokenExchangeTimeout = 30 * time.Second
)

// TokenResponse represents the OAuth token response
type TokenResponse struct {
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token"`
	ExpiresIn    int      `json:"expires_in"`
	TokenType    string   `json:"token_type"`
	OrgID        string   `json:"org_id"`
	AccessScope  string   `json:"access_scope"`
	ProjectID    string   `json:"project_id"`
	Projects     []string `json:"projects"` // projects a native grant is limited to
}

// oauthError is an OAuth error response (RFC 6749 section 5.2).
type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	description := stripControlChars(e.Description)
	if description == "" {
		return e.Code
	}
	return e.Code + ": " + description
}

func stripControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, s)
}

// parseOAuthError returns the OAuth error a response body carries, or nil
// when the body is not a JSON OAuth error object with a printable-ASCII code.
func parseOAuthError(body []byte) *oauthError {
	var oauthErr oauthError
	if err := json.Unmarshal(body, &oauthErr); err != nil || !isPrintableASCIIString(oauthErr.Code) {
		return nil
	}
	return &oauthErr
}

func isPrintableASCIIString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// CurrentAuthBaseURL returns the OAuth server base URL for new login flows.
func CurrentAuthBaseURL() string {
	return authBaseURLFromEnv()
}

// CurrentOAuthClientID returns the OAuth client ID for new login flows.
func CurrentOAuthClientID() string {
	if clientID := strings.TrimSpace(os.Getenv("KERNEL_OAUTH_CLIENT_ID")); clientID != "" {
		return clientID
	}
	return DefaultClientID
}

// AllowLoopbackHTTPFromEnv reports whether KERNEL_AUTH_ALLOW_LOOPBACK_HTTP
// opts in to plain HTTP against a loopback authorization server.
func AllowLoopbackHTTPFromEnv() bool {
	allow, _ := strconv.ParseBool(os.Getenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP"))
	return allow
}

func authBaseURLFromEnv() string {
	return normalizeAuthBaseURL(os.Getenv("KERNEL_AUTH_BASE_URL"))
}

func normalizeAuthBaseURL(raw string) string {
	if baseURL := strings.TrimRight(strings.TrimSpace(raw), "/"); baseURL != "" {
		return baseURL
	}
	return DefaultAuthBaseURL
}

func tokenURL(authBaseURL string) string {
	return strings.TrimRight(authBaseURL, "/") + "/token"
}

func tokenAuthBaseURL(tokens *TokenStorage) string {
	if tokens != nil && tokens.AuthBaseURL != "" {
		return normalizeAuthBaseURL(tokens.AuthBaseURL)
	}
	return DefaultAuthBaseURL
}

func tokenOAuthClientID(tokens *TokenStorage) string {
	if tokens != nil && tokens.OAuthClientID != "" {
		return tokens.OAuthClientID
	}
	return DefaultClientID
}

// errRefreshTokenRejected means the auth server refused the refresh token
// with invalid_grant: it is revoked or expired and will never work again.
var errRefreshTokenRejected = errors.New("refresh token rejected")

// RefreshTokens refreshes the access token using the refresh token
func RefreshTokens(ctx context.Context, tokens *TokenStorage) (*TokenStorage, error) {
	if tokens.RefreshToken == "" {
		return nil, fmt.Errorf("no refresh token available")
	}

	values := url.Values{}
	values.Set("grant_type", "refresh_token")
	values.Set("refresh_token", tokens.RefreshToken)
	values.Set("client_id", tokenOAuthClientID(tokens))
	if tokens.OrgID != "" {
		values.Set("org_id", tokens.OrgID)
	}

	// Make the token request manually to ensure client_id is included
	req, err := http.NewRequestWithContext(ctx, "POST", tokenURL(tokenAuthBaseURL(tokens)), strings.NewReader(values.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create refresh request: %w", err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: tokenExchangeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send refresh request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		err := fmt.Errorf("refresh request failed with status %d: %s", resp.StatusCode, string(body))
		if oauthErr := parseOAuthError(body); resp.StatusCode == http.StatusBadRequest && oauthErr != nil && oauthErr.Code == "invalid_grant" {
			return nil, fmt.Errorf("%w: %w", errRefreshTokenRejected, err)
		}
		return nil, err
	}

	// Parse the response
	var tokenResponse map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResponse); err != nil {
		return nil, fmt.Errorf("failed to decode refresh response: %w", err)
	}

	// Create oauth2.Token from response for compatibility
	newToken := &oauth2.Token{}
	if accessToken, ok := tokenResponse["access_token"].(string); ok {
		newToken.AccessToken = accessToken
	}
	if refreshToken, ok := tokenResponse["refresh_token"].(string); ok {
		newToken.RefreshToken = refreshToken
	}
	if expiresIn, ok := tokenResponse["expires_in"].(float64); ok {
		newToken.Expiry = time.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	// Add extra fields
	newToken = newToken.WithExtra(tokenResponse)

	orgID := tokens.OrgID
	if value, ok := tokenResponse["org_id"].(string); ok && value != "" {
		orgID = value
	}
	accessScope := tokens.AccessScope
	scopeRecorded := tokens.ScopeRecorded
	if value, ok := tokenResponse["access_scope"].(string); ok && value != "" {
		accessScope = value
		scopeRecorded = true
	}
	if accessScope == "" {
		accessScope = "organization"
	}
	projectID := tokens.ProjectID
	if value, ok := tokenResponse["project_id"].(string); ok {
		projectID = value
	}
	if accessScope == "organization" {
		projectID = ""
	}
	projects := tokens.Projects
	if value, ok := projectsFromResponse(tokenResponse["projects"]); ok {
		projects = value
	}

	return &TokenStorage{
		AccessToken:   newToken.AccessToken,
		RefreshToken:  newToken.RefreshToken,
		ExpiresAt:     newToken.Expiry,
		OrgID:         orgID,
		AccessScope:   accessScope,
		ProjectID:     projectID,
		Projects:      projects,
		ScopeRecorded: scopeRecorded,
		AuthBaseURL:   tokenAuthBaseURL(tokens),
		OAuthClientID: tokenOAuthClientID(tokens),
	}, nil
}

// projectsFromResponse reads the projects a token response limits the grant
// to. ok reports whether the response carried the field at all.
func projectsFromResponse(value interface{}) (projects []string, ok bool) {
	items, ok := value.([]interface{})
	if !ok {
		return nil, false
	}
	raw := make([]string, 0, len(items))
	for _, item := range items {
		if id, isString := item.(string); isString {
			raw = append(raw, id)
		}
	}
	return filterNonEmptyStrings(raw), true
}

func filterNonEmptyStrings(values []string) []string {
	var out []string
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}
