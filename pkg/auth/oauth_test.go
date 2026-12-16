package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTokenRefreshConfigPrefersStoredValues(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	tokens := &TokenStorage{
		AuthBaseURL:   "https://auth.saved.onkernel.com/",
		OAuthClientID: "saved-client-id",
	}

	if got, want := tokenAuthBaseURL(tokens), "https://auth.saved.onkernel.com"; got != want {
		t.Fatalf("tokenAuthBaseURL = %q, want %q", got, want)
	}
	if got, want := tokenOAuthClientID(tokens), "saved-client-id"; got != want {
		t.Fatalf("tokenOAuthClientID = %q, want %q", got, want)
	}
}

func TestRefreshRequestNamesNoScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		if r.Form.Has("scope") {
			t.Fatalf("refresh request names scope %q", r.Form.Get("scope"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer server.Close()

	if _, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	}); err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
}

func TestRefreshTokensPreservesProjectScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		if got, want := r.Form.Get("refresh_token"), "refresh-old"; got != want {
			t.Fatalf("refresh_token = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"org_id":        "org_1",
			"access_scope":  "project",
			"project_id":    "proj_1",
		})
	}))
	defer server.Close()

	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		ExpiresAt:     time.Now().Add(-time.Hour),
		OrgID:         "org_1",
		AccessScope:   "project",
		ProjectID:     "proj_1",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if tokens.AccessScope != "project" || tokens.ProjectID != "proj_1" {
		t.Fatalf("RefreshTokens() scope = %q project = %q", tokens.AccessScope, tokens.ProjectID)
	}
}

func TestRefreshLegacyTokensRemainOrganizationWide(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer server.Close()

	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		OrgID:         "org_legacy",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if got, want := tokens.AccessScope, "organization"; got != want {
		t.Fatalf("AccessScope = %q, want %q", got, want)
	}
	if tokens.ProjectID != "" {
		t.Fatalf("ProjectID = %q, want empty", tokens.ProjectID)
	}
	if tokens.ScopeRecorded {
		t.Fatal("ScopeRecorded = true for a response that does not state the scope")
	}
}

func TestLegacyTokenRefreshConfigUsesProdDefaults(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	tokens := &TokenStorage{}

	if got, want := tokenAuthBaseURL(tokens), DefaultAuthBaseURL; got != want {
		t.Fatalf("tokenAuthBaseURL = %q, want %q", got, want)
	}
	if got, want := tokenOAuthClientID(tokens), DefaultClientID; got != want {
		t.Fatalf("tokenOAuthClientID = %q, want %q", got, want)
	}
}

func TestRefreshRecordsScopeForOlderCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    600,
			"access_scope":  "organization",
			"projects":      []string{"proj_a"},
		})
	}))
	defer server.Close()

	// Saved by a CLI that did not record projects or ScopeRecorded.
	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		OrgID:         "org_1",
		AccessScope:   "organization",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if !tokens.ScopeRecorded || strings.Join(tokens.Projects, ",") != "proj_a" {
		t.Fatalf("after refresh: ScopeRecorded = %v, Projects = %v", tokens.ScopeRecorded, tokens.Projects)
	}
}
