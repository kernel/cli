package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/ssestream"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type FakeAuthConnectionService struct {
	NewFunc             func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error)
	GetFunc             func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error)
	UpdateFunc          func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error)
	ListFunc            func(ctx context.Context, query kernel.AuthConnectionListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuth], error)
	DeleteFunc          func(ctx context.Context, id string, opts ...option.RequestOption) error
	LoginFunc           func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error)
	SubmitFunc          func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error)
	TimelineFunc        func(ctx context.Context, id string, query kernel.AuthConnectionTimelineParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent], error)
	FollowStreamingFunc func(ctx context.Context, id string, opts ...option.RequestOption) *ssestream.Stream[kernel.AuthConnectionFollowResponseUnion]
}

func (f *FakeAuthConnectionService) Timeline(ctx context.Context, id string, query kernel.AuthConnectionTimelineParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent], error) {
	if f.TimelineFunc != nil {
		return f.TimelineFunc(ctx, id, query, opts...)
	}
	return &pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent]{}, nil
}

func (f *FakeAuthConnectionService) New(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, body, opts...)
	}
	return &kernel.ManagedAuth{}, nil
}

func (f *FakeAuthConnectionService) Get(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, opts...)
	}
	return nil, errors.New("not found")
}

func (f *FakeAuthConnectionService) Update(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	return &kernel.ManagedAuth{ID: id}, nil
}

func (f *FakeAuthConnectionService) List(ctx context.Context, query kernel.AuthConnectionListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuth], error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, query, opts...)
	}
	return &pagination.OffsetPagination[kernel.ManagedAuth]{Items: []kernel.ManagedAuth{}}, nil
}

func (f *FakeAuthConnectionService) Delete(ctx context.Context, id string, opts ...option.RequestOption) error {
	if f.DeleteFunc != nil {
		return f.DeleteFunc(ctx, id, opts...)
	}
	return nil
}

func (f *FakeAuthConnectionService) Login(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
	if f.LoginFunc != nil {
		return f.LoginFunc(ctx, id, body, opts...)
	}
	return &kernel.LoginResponse{}, nil
}

func (f *FakeAuthConnectionService) Submit(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
	if f.SubmitFunc != nil {
		return f.SubmitFunc(ctx, id, body, opts...)
	}
	return &kernel.SubmitFieldsResponse{Accepted: true}, nil
}

func (f *FakeAuthConnectionService) FollowStreaming(ctx context.Context, id string, opts ...option.RequestOption) *ssestream.Stream[kernel.AuthConnectionFollowResponseUnion] {
	if f.FollowStreamingFunc != nil {
		return f.FollowStreamingFunc(ctx, id, opts...)
	}
	return nil
}

func TestAuthConnectionsGet_PrintsSubmissionHints(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{
				ID:          id,
				Domain:      "auth.leaseweb.com",
				Hitl:        true,
				ProfileName: "raf-leaseweb",
				Status:      kernel.ManagedAuthStatusNeedsAuth,
				FlowStatus:  kernel.ManagedAuthFlowStatusInProgress,
				FlowStep:    kernel.ManagedAuthFlowStepAwaitingInput,
				DiscoveredFields: []kernel.ManagedAuthDiscoveredField{
					{Name: "username", Type: "text", Required: true},
					{Name: "password", Type: "password", Required: true},
				},
				MfaOptions: []kernel.ManagedAuthMfaOption{
					{Label: "Text message", Type: "sms"},
				},
				PendingSSOButtons: []kernel.ManagedAuthPendingSSOButton{
					{Label: "Continue with Google", Provider: "google"},
				},
			}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	err := c.Get(context.Background(), AuthConnectionGetInput{ID: "e0x3vbw4z66kpwny3k5k46tj"})
	require.NoError(t, err)

	out := outBuf.String()
	assert.Contains(t, out, "Discovered Fields")
	assert.Contains(t, out, "username")
	assert.Contains(t, out, "password")
	assert.Contains(t, out, "MFA Options")
	assert.Contains(t, out, "Text message")
	assert.Contains(t, out, "Pending SSO Buttons")
	assert.Contains(t, out, "Continue with Google")
	assert.Contains(t, out, "Human Intervention")
}

func TestAuthConnectionsGet_PrintsHealthCheckUnavailableReason(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{
				ID:                           id,
				Domain:                       "example.com",
				ProfileName:                  "profile-1",
				Status:                       kernel.ManagedAuthStatusAuthenticated,
				HealthCheckUnavailableReason: kernel.ManagedAuthHealthCheckUnavailableReasonNoAuthCheckURL,
			}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	err := c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"})
	require.NoError(t, err)

	out := outBuf.String()
	assert.Contains(t, out, "Health Check Unavailable")
	assert.Contains(t, out, "no_auth_check_url")
}

func TestAuthConnectionsGet_PrintsFailureAndHealthCheckResult(t *testing.T) {
	buf := capturePtermOutput(t)
	var conn kernel.ManagedAuth
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"conn-1",
		"status":"AUTHENTICATED",
		"phase":"log_in",
		"error_detail":"The sign-in form was not visible.",
		"page_url":"https://example.com/login",
		"last_health_check":{"id":"check-1","at":"2026-09-21T12:00:00Z","status":"AUTHENTICATED","result":"INCONCLUSIVE"}
	}`), &conn))
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{
		GetFunc: func(_ context.Context, _ string, _ ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &conn, nil
		},
	}}
	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	out := pterm.RemoveColorFromString(buf.String())
	assert.Regexp(t, `Last Health Check Result\s+\|\s+INCONCLUSIVE`, out)
	assert.Regexp(t, `Status After Last Health Check\s+\|\s+AUTHENTICATED`, out)
	assert.Contains(t, out, "The sign-in form was not visible.")
	assert.Contains(t, out, "log_in")
	assert.Contains(t, out, "https://example.com/login")
}

// TestAuthConnectionsGet_PrintsCanonicalInputMetadata covers the metadata the
// API preserves on canonical fields and choices: the field hint naming a masked
// code destination, and the MFA type and masked destination that distinguish
// otherwise identical-looking choices.
func TestAuthConnectionsGet_PrintsCanonicalInputMetadata(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{
				ID:         id,
				Domain:     "auth.example.com",
				Status:     kernel.ManagedAuthStatusNeedsAuth,
				FlowStatus: kernel.ManagedAuthFlowStatusInProgress,
				FlowStep:   kernel.ManagedAuthFlowStepAwaitingInput,
				// Canonical fields and choices always arrive with the interaction
				// they belong to, which `submit` needs.
				InteractionID: "mai_abc123xyz",
				Fields: []kernel.ManagedAuthField{
					{
						ID:    "otp",
						Label: "One-time code",
						Type:  "code",
						Ref:   "totp_code",
						// The keyboard hint is independent of the field type, so
						// it is shown even though the type is already "code".
						InputMode: "numeric",
						Hint:      "Enter the code sent to +1 ••• ••• 1234",
						Reason:    "rejected",
						Required:  true,
					},
				},
				Choices: []kernel.ManagedAuthChoice{
					{
						ID:                "mfa_sms",
						Label:             "Text message",
						Type:              "mfa_method",
						MfaType:           "sms",
						MaskedDestination: "+1 ••• ••• 1234",
					},
					{
						// No label, so the captured display text stands in for it.
						ID:          "mfa_app",
						DisplayText: "Use your authenticator app",
						Type:        "mfa_method",
						MfaType:     "totp",
					},
					{
						ID:    "captcha_complete",
						Label: "I completed the challenge",
						Type:  "human_intervention",
					},
				},
			}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "e0x3vbw4z66kpwny3k5k46tj"}))

	out := outBuf.String()
	assert.Contains(t, out, `mai_abc123xyz`)
	assert.Contains(t, out, `otp (One-time code)`)
	// The reason tells the user why the field is being asked for: "rejected"
	// means a stored credential was refused, so a new value has to replace it.
	assert.Contains(t, out, `code, input_mode=numeric, ref=totp_code, required, reason=rejected`)
	assert.Contains(t, out, `hint="Enter the code sent to +1 ••• ••• 1234"`)
	assert.Contains(t, out, `mfa_sms (Text message)`)
	assert.Contains(t, out, `mfa_method, sms, to=+1 ••• ••• 1234`)
	assert.Contains(t, out, `mfa_app (Use your authenticator app)`)
	assert.Contains(t, out, `mfa_method, totp`)
	assert.Contains(t, out, `captcha_complete (I completed the challenge)`)
	assert.Contains(t, out, `human_intervention`)
}

func TestAuthConnectionsFollow_PrintsHumanInterventionLiveView(t *testing.T) {
	outBuf := capturePtermOutput(t)
	var event kernel.AuthConnectionFollowResponseUnion
	require.NoError(t, json.Unmarshal([]byte(`{
		"event":"managed_auth_state",
		"flow_status":"IN_PROGRESS",
		"flow_step":"AWAITING_HUMAN_INTERVENTION",
		"timestamp":"2030-01-01T00:00:00Z",
		"interaction_id":"mai_hitl",
		"live_view_url":"https://live.example/session",
		"choices":[{"id":"captcha_complete","label":"I completed the challenge","type":"human_intervention"}]
	}`), &event))
	fake := &FakeAuthConnectionService{
		FollowStreamingFunc: func(ctx context.Context, id string, opts ...option.RequestOption) *ssestream.Stream[kernel.AuthConnectionFollowResponseUnion] {
			assert.Equal(t, "conn-1", id)
			return makeStream([]kernel.AuthConnectionFollowResponseUnion{event})
		},
	}

	require.NoError(t, (AuthConnectionCmd{svc: fake}).Follow(context.Background(), AuthConnectionFollowInput{ID: "conn-1"}))
	out := outBuf.String()
	assert.Contains(t, out, "AWAITING_HUMAN_INTERVENTION")
	assert.Contains(t, out, "Live View URL: https://live.example/session")
	assert.Contains(t, out, "captcha_complete (I completed the challenge)")
	assert.Contains(t, out, "human_intervention")
}

func TestAuthConnectionsFollow_PrintsFailureDiagnostics(t *testing.T) {
	buf := capturePtermOutput(t)
	var event kernel.AuthConnectionFollowResponseUnion
	require.NoError(t, json.Unmarshal([]byte(`{
		"event":"managed_auth_state",
		"flow_status":"FAILED",
		"timestamp":"2030-01-01T00:00:00Z",
		"phase":"navigate_to_login",
		"error_code":"login_form_not_found",
		"error_detail":"The sign-in form was not visible.",
		"page_url":"https://example.com/login"
	}`), &event))
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{
		FollowStreamingFunc: func(_ context.Context, _ string, _ ...option.RequestOption) *ssestream.Stream[kernel.AuthConnectionFollowResponseUnion] {
			return makeStream([]kernel.AuthConnectionFollowResponseUnion{event})
		},
	}}
	require.NoError(t, c.Follow(context.Background(), AuthConnectionFollowInput{ID: "conn-1"}))
	out := buf.String()
	assert.Contains(t, out, "Error code: login_form_not_found")
	assert.Contains(t, out, "Error detail: The sign-in form was not visible.")
	assert.Contains(t, out, "Stopped in phase: navigate_to_login")
	assert.Contains(t, out, "Stopped at page: https://example.com/login")
}

func TestAuthConnectionsGet_JSONOutputIncludesDiscoveredFields(t *testing.T) {
	setupStdoutCapture(t)
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = oldStdout
	})

	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			jsonData := `{
				"id":"e0x3vbw4z66kpwny3k5k46tj",
				"domain":"auth.leaseweb.com",
				"profile_name":"raf-leaseweb",
				"save_credentials":true,
				"status":"NEEDS_AUTH",
				"flow_status":"IN_PROGRESS",
				"flow_step":"AWAITING_INPUT",
				"discovered_fields":[
					{"label":"Email","name":"email","selector":"#email","type":"email","required":true}
				]
			}`
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(jsonData), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	err := c.Get(context.Background(), AuthConnectionGetInput{
		ID:     "e0x3vbw4z66kpwny3k5k46tj",
		Output: "json",
	})
	require.NoError(t, err)

	w.Close()
	var stdoutBuf bytes.Buffer
	_, _ = io.Copy(&stdoutBuf, r)
	out := stdoutBuf.String()
	assert.Contains(t, out, "\"discovered_fields\"")
	assert.Contains(t, out, "\"selector\"")
	assert.Contains(t, out, "\"email\"")
}

func TestAuthConnectionsList_JSONOutput_PrintsRawResponse(t *testing.T) {
	setupStdoutCapture(t)
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = oldStdout
	})

	fake := &FakeAuthConnectionService{
		ListFunc: func(ctx context.Context, query kernel.AuthConnectionListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuth], error) {
			jsonData := `[{
				"id":"e0x3vbw4z66kpwny3k5k46tj",
				"domain":"auth.leaseweb.com",
				"profile_name":"raf-leaseweb",
				"save_credentials":true,
				"status":"NEEDS_AUTH"
			}]`
			var page pagination.OffsetPagination[kernel.ManagedAuth]
			require.NoError(t, json.Unmarshal([]byte(jsonData), &page))
			return &page, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	err := c.List(context.Background(), AuthConnectionListInput{Output: "json"})
	require.NoError(t, err)

	w.Close()
	var stdoutBuf bytes.Buffer
	_, _ = io.Copy(&stdoutBuf, r)
	out := stdoutBuf.String()
	assert.Contains(t, out, "\"profile_name\"")
	assert.Contains(t, out, "\"raf-leaseweb\"")
}

// Regression test for the 1Password auto-lookup UX gap: before this fix,
// `kernel auth connections create --credential-provider foo` sent a
// CredentialReference of { provider } with no auto flag, which the API accepted
// as valid-but-inert — the managed auth session would never fetch credentials
// and would prompt the user for manual input. The dashboard already defaults
// to auto: true for this case (see packages/dashboard/src/components/create-managed-auth-dialog.tsx);
// the CLI now matches that UX.
func TestAuthConnectionsCreate_ProviderWithoutPath_DefaultsAutoTrue(t *testing.T) {
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "conn-new"}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:             "google.com",
		ProfileName:        "my-profile",
		CredentialProvider: "my-1p",
		Output:             "json",
	})
	require.NoError(t, err)

	cred := captured.ManagedAuthCreateRequest.Credential
	require.True(t, cred.Provider.Valid())
	assert.Equal(t, "my-1p", cred.Provider.Value)
	assert.False(t, cred.Path.Valid(), "path should not be set when only --credential-provider is given")
	require.True(t, cred.Auto.Valid(), "auto should default to true when provider is set without path")
	assert.True(t, cred.Auto.Value)
}

// Explicit --credential-path should keep the credential reference as a pinned
// path lookup (no implicit auto).
func TestAuthConnectionsCreate_ProviderWithPath_DoesNotSetAuto(t *testing.T) {
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "conn-new"}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:             "google.com",
		ProfileName:        "my-profile",
		CredentialProvider: "my-1p",
		CredentialPath:     "Employees/Google Workspace",
		Output:             "json",
	})
	require.NoError(t, err)

	cred := captured.ManagedAuthCreateRequest.Credential
	require.True(t, cred.Provider.Valid())
	assert.Equal(t, "my-1p", cred.Provider.Value)
	require.True(t, cred.Path.Valid())
	assert.Equal(t, "Employees/Google Workspace", cred.Path.Value)
	assert.False(t, cred.Auto.Valid(), "auto should remain unset when --credential-path is explicit")
}

func TestAuthConnectionsRegion_CreateUpdateAndLogin(t *testing.T) {
	var createParams kernel.AuthConnectionNewParams
	var updateParams kernel.AuthConnectionUpdateParams
	var loginParams kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			createParams = body
			return &kernel.ManagedAuth{ID: "conn-new"}, nil
		},
		UpdateFunc: func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			updateParams = body
			return &kernel.ManagedAuth{ID: id}, nil
		},
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			loginParams = body
			return &kernel.LoginResponse{}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
		Domain: "example.com", ProfileName: "work", Region: "eu-west", Output: "json",
	}))
	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionEuWest, createParams.ManagedAuthCreateRequest.Browser.Region)

	require.NoError(t, c.Update(context.Background(), AuthConnectionUpdateInput{
		ID: "conn-new", Region: "ap-southeast", Output: "json",
	}))
	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionApSoutheast, updateParams.ManagedAuthUpdateRequest.Browser.Region)

	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{
		ID: "conn-new", Region: "us-east", Output: "json",
	}))
	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionUsEast, loginParams.Browser.Region)
}

func runAuthConnectionCommand(t *testing.T, command *cobra.Command, method, path string, args ...string) map[string]any {
	t.Helper()

	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, method, r.Method)
		assert.Equal(t, path, r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"conn-1","domain":"example.com","profile_name":"work","status":"NEEDS_AUTH","save_credentials":true,"record_session":false,"flow_type":"LOGIN","hosted_url":"https://auth.example.com","flow_expires_at":"2030-01-01T00:00:00Z"}`)
	}))
	t.Cleanup(server.Close)

	resetFlags := func() {
		command.Flags().VisitAll(func(flag *pflag.Flag) {
			if flag.Changed {
				require.NoError(t, flag.Value.Set(flag.DefValue))
				flag.Changed = false
			}
		})
	}
	resetFlags()
	t.Cleanup(resetFlags)
	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	originalContext := command.Context()
	command.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
	t.Cleanup(func() { command.SetContext(originalContext) })
	require.NoError(t, command.Flags().Parse(args))
	positional := command.Flags().Args()
	require.NoError(t, command.Args(command, positional))

	var runErr error
	_ = captureStdout(t, func() { runErr = command.RunE(command, positional) })
	require.NoError(t, runErr)
	return body
}

func TestAuthConnectionsRegion_CommandFlags(t *testing.T) {
	tests := []struct {
		name       string
		command    *cobra.Command
		method     string
		path       string
		args       []string
		wantRegion string
	}{
		{
			name:       "create maps region",
			command:    authConnectionsCreateCmd,
			method:     http.MethodPost,
			path:       "/auth/connections",
			args:       []string{"--domain", "example.com", "--profile-name", "work", "--region", "eu-west", "--output", "json"},
			wantRegion: "eu-west",
		},
		{
			name:    "create omits region",
			command: authConnectionsCreateCmd,
			method:  http.MethodPost,
			path:    "/auth/connections",
			args:    []string{"--domain", "example.com", "--profile-name", "work", "--output", "json"},
		},
		{
			name:       "update maps region",
			command:    authConnectionsUpdateCmd,
			method:     http.MethodPatch,
			path:       "/auth/connections/conn-1",
			args:       []string{"conn-1", "--region", "ap-southeast", "--output", "json"},
			wantRegion: "ap-southeast",
		},
		{
			name:    "update omits region",
			command: authConnectionsUpdateCmd,
			method:  http.MethodPatch,
			path:    "/auth/connections/conn-1",
			args:    []string{"conn-1", "--login-url", "https://example.com/login", "--output", "json"},
		},
		{
			name:       "login maps region",
			command:    authConnectionsLoginCmd,
			method:     http.MethodPost,
			path:       "/auth/connections/conn-1/login",
			args:       []string{"conn-1", "--region", "us-east", "--output", "json"},
			wantRegion: "us-east",
		},
		{
			name:    "login omits region",
			command: authConnectionsLoginCmd,
			method:  http.MethodPost,
			path:    "/auth/connections/conn-1/login",
			args:    []string{"conn-1", "--output", "json"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := runAuthConnectionCommand(t, tt.command, tt.method, tt.path, tt.args...)
			browser, _ := body["browser"].(map[string]any)
			if tt.wantRegion == "" {
				assert.NotContains(t, browser, "region")
				return
			}
			assert.Equal(t, tt.wantRegion, browser["region"])
		})
	}
}

func TestAuthConnectionsLocale_CommandFlags(t *testing.T) {
	tests := []struct {
		name       string
		command    *cobra.Command
		method     string
		path       string
		args       []string
		wantLocale any
		wantSet    bool
	}{
		{
			name:       "create sets locale",
			command:    authConnectionsCreateCmd,
			method:     http.MethodPost,
			path:       "/auth/connections",
			args:       []string{"--domain", "example.com", "--profile-name", "work", "--locale", "sv-SE", "--output", "json"},
			wantLocale: "sv-SE",
			wantSet:    true,
		},
		{
			name:    "create omits locale",
			command: authConnectionsCreateCmd,
			method:  http.MethodPost,
			path:    "/auth/connections",
			args:    []string{"--domain", "example.com", "--profile-name", "work", "--output", "json"},
		},
		{
			name:       "update sets locale",
			command:    authConnectionsUpdateCmd,
			method:     http.MethodPatch,
			path:       "/auth/connections/conn-1",
			args:       []string{"conn-1", "--locale", "fr-FR", "--output", "json"},
			wantLocale: "fr-FR",
			wantSet:    true,
		},
		{
			name:       "update clears locale",
			command:    authConnectionsUpdateCmd,
			method:     http.MethodPatch,
			path:       "/auth/connections/conn-1",
			args:       []string{"conn-1", "--clear-locale", "--output", "json"},
			wantLocale: nil,
			wantSet:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := runAuthConnectionCommand(t, tt.command, tt.method, tt.path, tt.args...)
			browser, _ := body["browser"].(map[string]any)
			location, _ := browser["location"].(map[string]any)
			got, present := location["locale"]
			assert.Equal(t, tt.wantSet, present)
			if tt.wantSet {
				assert.Equal(t, tt.wantLocale, got)
			}
		})
	}

	assert.Nil(t, authConnectionsLoginCmd.Flags().Lookup("locale"), "the API does not support a per-login locale override")
	assert.Contains(t, authConnectionsCreateCmd.Flags().Lookup("locale").Usage, "BCP 47")
	assert.Contains(t, authConnectionsUpdateCmd.Flags().Lookup("clear-locale").Usage, "region's default")

	err := (AuthConnectionCmd{svc: &FakeAuthConnectionService{}}).Update(context.Background(), AuthConnectionUpdateInput{
		ID:        "conn-1",
		LocaleSet: true,
	})
	assert.ErrorContains(t, err, "--locale requires a non-empty value")
}

func TestAuthConnectionsHitl_CommandFlags(t *testing.T) {
	wantTrue := true
	wantFalse := false
	tests := []struct {
		name    string
		command *cobra.Command
		method  string
		path    string
		args    []string
		want    *bool
	}{
		{
			name:    "create enables human intervention",
			command: authConnectionsCreateCmd,
			method:  http.MethodPost,
			path:    "/auth/connections",
			args:    []string{"--domain", "example.com", "--profile-name", "work", "--hitl", "--output", "json"},
			want:    &wantTrue,
		},
		{
			name:    "create omits human intervention",
			command: authConnectionsCreateCmd,
			method:  http.MethodPost,
			path:    "/auth/connections",
			args:    []string{"--domain", "example.com", "--profile-name", "work", "--output", "json"},
		},
		{
			name:    "update enables human intervention",
			command: authConnectionsUpdateCmd,
			method:  http.MethodPatch,
			path:    "/auth/connections/conn-1",
			args:    []string{"conn-1", "--hitl", "--output", "json"},
			want:    &wantTrue,
		},
		{
			name:    "update disables human intervention",
			command: authConnectionsUpdateCmd,
			method:  http.MethodPatch,
			path:    "/auth/connections/conn-1",
			args:    []string{"conn-1", "--hitl=false", "--output", "json"},
			want:    &wantFalse,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := runAuthConnectionCommand(t, tt.command, tt.method, tt.path, tt.args...)
			got, present := body["hitl"]
			if tt.want == nil {
				assert.False(t, present)
				return
			}
			require.True(t, present)
			assert.Equal(t, *tt.want, got)
		})
	}

	createHelp := authConnectionsCreateCmd.Flags().Lookup("hitl").Usage
	updateHelp := authConnectionsUpdateCmd.Flags().Lookup("hitl").Usage
	for _, help := range []string{createHelp, updateHelp} {
		assert.Contains(t, help, "CAPTCHA")
		assert.Contains(t, help, "live view")
		assert.Contains(t, help, "submit <id> --choice-id <choice-id>")
		assert.Contains(t, help, "reauthentication never pauses")
	}
	assert.Contains(t, createHelp, "disabled by default")
	assert.Contains(t, updateHelp, "--hitl=false")
	assert.Contains(t, authConnectionsSubmitCmd.Long, "AWAITING_HUMAN_INTERVENTION")
	assert.Contains(t, authConnectionsSubmitCmd.Long, "human_intervention")
	assert.Contains(t, authConnectionsSubmitCmd.Long, "Live View")
}

func TestAuthConnectionsRegion_RejectsUnknownValue(t *testing.T) {
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain: "example.com", ProfileName: "work", Region: "emea", Output: "json",
	})
	assert.ErrorContains(t, err, "invalid --region value")
}

func TestManagedAuthBrowserRows_IncludesRegionAndLocale(t *testing.T) {
	rows := managedAuthBrowserRows(kernel.ManagedAuthBrowserConfig{
		Region: kernel.ManagedAuthBrowserConfigRegionEuWest,
		Location: kernel.ManagedAuthBrowserLocation{
			Locale: "sv-SE",
		},
	})
	assert.Contains(t, rows, []string{"Browser Region", "eu-west"})
	assert.Contains(t, rows, []string{"Browser Locale", "sv-SE"})
}

func TestManagedAuthBrowserRows_ChallengeHandlingOnlyWhenReturned(t *testing.T) {
	var omitted, legacy, canonical kernel.ManagedAuthBrowserConfig
	require.NoError(t, json.Unmarshal([]byte(`{"region":"us-east"}`), &omitted))
	require.NoError(t, json.Unmarshal([]byte(`{"captcha_solver":{"enabled":true}}`), &legacy))
	require.NoError(t, json.Unmarshal([]byte(`{"challenge_handling":{"enabled":false},"captcha_solver":{"enabled":true}}`), &canonical))
	for _, row := range managedAuthBrowserRows(omitted) {
		assert.NotEqual(t, "Browser CAPTCHA Solver", row[0])
		assert.NotEqual(t, "Browser Challenge Handling", row[0])
	}
	assert.Contains(t, managedAuthBrowserRows(legacy), []string{"Browser CAPTCHA Solver", "true"})
	rows := managedAuthBrowserRows(canonical)
	assert.Contains(t, rows, []string{"Browser Challenge Handling", "false"})
	assert.NotContains(t, rows, []string{"Browser CAPTCHA Solver", "true"})
}

// --credential-auto should still be honored (it was a no-op redundant flag
// before the default changed, but callers may pass it for clarity).
func TestAuthConnectionsCreate_ProviderWithExplicitAuto_SetsAuto(t *testing.T) {
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "conn-new"}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:             "google.com",
		ProfileName:        "my-profile",
		CredentialProvider: "my-1p",
		CredentialAuto:     true,
		Output:             "json",
	})
	require.NoError(t, err)

	cred := captured.ManagedAuthCreateRequest.Credential
	require.True(t, cred.Auto.Valid())
	assert.True(t, cred.Auto.Value)
}

// --credential-name references a Kernel-managed credential and should never
// carry a provider/auto/path — the default-auto logic must not kick in here.
func TestAuthConnectionsCreate_CredentialName_UnaffectedByAutoDefault(t *testing.T) {
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "conn-new"}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:         "google.com",
		ProfileName:    "my-profile",
		CredentialName: "my-google-creds",
		Output:         "json",
	})
	require.NoError(t, err)

	cred := captured.ManagedAuthCreateRequest.Credential
	require.True(t, cred.Name.Valid())
	assert.Equal(t, "my-google-creds", cred.Name.Value)
	assert.False(t, cred.Provider.Valid())
	assert.False(t, cred.Auto.Valid())
	assert.False(t, cred.Path.Valid())
}

func TestAuthConnectionsCreate_RecordSession(t *testing.T) {
	tests := []struct {
		name string
		flag BoolFlag
	}{
		{name: "omitted"},
		{name: "enabled", flag: BoolFlag{Set: true, Value: true}},
		{name: "disabled", flag: BoolFlag{Set: true, Value: false}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var captured kernel.AuthConnectionNewParams
			fake := &FakeAuthConnectionService{
				NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
					captured = body
					return &kernel.ManagedAuth{ID: "conn-new"}, nil
				},
			}

			c := AuthConnectionCmd{svc: fake}
			require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
				Domain:        "example.com",
				ProfileName:   "profile-1",
				RecordSession: tt.flag,
				Output:        "json",
			}))

			assert.Equal(t, tt.flag.Set, captured.ManagedAuthCreateRequest.RecordSession.Valid())
			if tt.flag.Set {
				assert.Equal(t, tt.flag.Value, captured.ManagedAuthCreateRequest.RecordSession.Value)
			}
		})
	}
}

func TestAuthConnectionsUpdate_MapsParams(t *testing.T) {
	var captured kernel.AuthConnectionUpdateParams
	fake := &FakeAuthConnectionService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{
				ID:          id,
				Domain:      "example.com",
				ProfileName: "profile-1",
				Status:      kernel.ManagedAuthStatusAuthenticated,
			}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Update(context.Background(), AuthConnectionUpdateInput{
		ID:                     "conn-1",
		LoginURL:               "https://login.example.com",
		LoginURLSet:            true,
		AllowedDomains:         []string{"example.com", "login.example.com"},
		AllowedDomainsSet:      true,
		CredentialProvider:     "vault-provider",
		CredentialProviderSet:  true,
		CredentialPath:         "Vault/Item",
		CredentialPathSet:      true,
		CredentialAuto:         BoolFlag{Set: true, Value: true},
		ProxyID:                "proxy-123",
		ProxyIDSet:             true,
		SaveCredentials:        BoolFlag{Set: true, Value: false},
		RecordSession:          BoolFlag{Set: true, Value: false},
		HealthCheckInterval:    900,
		HealthCheckIntervalSet: true,
	})
	require.NoError(t, err)
	require.True(t, captured.ManagedAuthUpdateRequest.LoginURL.Valid())
	assert.Equal(t, "https://login.example.com", captured.ManagedAuthUpdateRequest.LoginURL.Value)
	assert.Equal(t, []string{"example.com", "login.example.com"}, captured.ManagedAuthUpdateRequest.AllowedDomains)
	require.True(t, captured.ManagedAuthUpdateRequest.Credential.Provider.Valid())
	assert.Equal(t, "vault-provider", captured.ManagedAuthUpdateRequest.Credential.Provider.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.Credential.Path.Valid())
	assert.Equal(t, "Vault/Item", captured.ManagedAuthUpdateRequest.Credential.Path.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.Credential.Auto.Valid())
	assert.True(t, captured.ManagedAuthUpdateRequest.Credential.Auto.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.Browser.Proxy.ID.Valid())
	assert.Equal(t, "proxy-123", captured.ManagedAuthUpdateRequest.Browser.Proxy.ID.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.SaveCredentials.Valid())
	assert.False(t, captured.ManagedAuthUpdateRequest.SaveCredentials.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.RecordSession.Valid())
	assert.False(t, captured.ManagedAuthUpdateRequest.RecordSession.Value)
	require.True(t, captured.ManagedAuthUpdateRequest.HealthCheckInterval.Valid())
	assert.Equal(t, int64(900), captured.ManagedAuthUpdateRequest.HealthCheckInterval.Value)
}

func TestAuthConnectionsLogin_RecordSession(t *testing.T) {
	tests := []struct {
		name string
		flag BoolFlag
	}{
		{name: "inherits connection default"},
		{name: "enabled", flag: BoolFlag{Set: true, Value: true}},
		{name: "disabled", flag: BoolFlag{Set: true, Value: false}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var captured kernel.AuthConnectionLoginParams
			fake := &FakeAuthConnectionService{
				LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
					captured = body
					return &kernel.LoginResponse{}, nil
				},
			}

			c := AuthConnectionCmd{svc: fake}
			require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{
				ID:            "conn-1",
				RecordSession: tt.flag,
				Output:        "json",
			}))

			assert.Equal(t, tt.flag.Set, captured.RecordSession.Valid())
			if tt.flag.Set {
				assert.Equal(t, tt.flag.Value, captured.RecordSession.Value)
			}
		})
	}
}

func newFakeWithMfaOptions(options []kernel.ManagedAuthMfaOption) *FakeAuthConnectionService {
	return &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{
				ID:         id,
				MfaOptions: options,
			}, nil
		},
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}
}

func TestSubmit_MfaOptionResolvesType(t *testing.T) {
	fake := newFakeWithMfaOptions([]kernel.ManagedAuthMfaOption{
		{Label: "Get a text", Type: "sms"},
		{Label: "Have us call you", Type: "call"},
	})

	var submittedID string
	fake.SubmitFunc = func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
		submittedID = body.SubmitFieldsRequest.MfaOptionID.Value
		return &kernel.SubmitFieldsResponse{Accepted: true}, nil
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "sms",
		Output:      "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "sms", submittedID)
}

func TestSubmit_SSOProviderMapped(t *testing.T) {
	var provider string
	fake := &FakeAuthConnectionService{
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			provider = body.SubmitFieldsRequest.SSOProvider.Value
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		SSOProvider: "google",
		Output:      "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "google", provider)
}

func TestSubmit_SignInOptionMapped(t *testing.T) {
	var signInOption string
	fake := &FakeAuthConnectionService{
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			signInOption = body.SubmitFieldsRequest.SignInOptionID.Value
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:             "conn-1",
		SignInOptionID: "pick-account",
		Output:         "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "pick-account", signInOption)
}

func TestSubmit_MfaOptionResolvesLabel(t *testing.T) {
	fake := newFakeWithMfaOptions([]kernel.ManagedAuthMfaOption{
		{Label: "Get a text", Type: "sms"},
		{Label: "Have us call you", Type: "call"},
	})

	var submittedID string
	fake.SubmitFunc = func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
		submittedID = body.SubmitFieldsRequest.MfaOptionID.Value
		return &kernel.SubmitFieldsResponse{Accepted: true}, nil
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "Get a text",
		Output:      "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "sms", submittedID)
}

func TestSubmit_MfaOptionResolvesDisplayString(t *testing.T) {
	fake := newFakeWithMfaOptions([]kernel.ManagedAuthMfaOption{
		{Label: "Get a text", Type: "sms"},
	})

	var submittedID string
	fake.SubmitFunc = func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
		submittedID = body.SubmitFieldsRequest.MfaOptionID.Value
		return &kernel.SubmitFieldsResponse{Accepted: true}, nil
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "Get a text (sms)",
		Output:      "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "sms", submittedID)
}

func TestSubmit_MfaOptionResolvesLabelCaseInsensitive(t *testing.T) {
	fake := newFakeWithMfaOptions([]kernel.ManagedAuthMfaOption{
		{Label: "Get a text", Type: "sms"},
	})

	var submittedID string
	fake.SubmitFunc = func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
		submittedID = body.SubmitFieldsRequest.MfaOptionID.Value
		return &kernel.SubmitFieldsResponse{Accepted: true}, nil
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "get a TEXT",
		Output:      "json",
	})
	require.NoError(t, err)
	assert.Equal(t, "sms", submittedID)
}

func TestSubmit_MfaOptionGetErrorSurfaced(t *testing.T) {
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return nil, errors.New("connection not found")
		},
	}

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "sms",
		Output:      "json",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection not found")
}

func TestSubmit_MfaOptionRejectsUnknown(t *testing.T) {
	fake := newFakeWithMfaOptions([]kernel.ManagedAuthMfaOption{
		{Label: "Get a text", Type: "sms"},
		{Label: "Have us call you", Type: "call"},
	})

	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "conn-1",
		MfaOptionID: "carrier pigeon",
		Output:      "json",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown MFA option")
	assert.Contains(t, err.Error(), "carrier pigeon")
	assert.Contains(t, err.Error(), "Get a text (sms)")
}

func TestCreate_TelemetryCategoriesOptIn(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "auth_1"}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:      "example.com",
		ProfileName: "prof",
		Telemetry:   "console,network",
	})
	require.NoError(t, err)

	tel := captured.ManagedAuthCreateRequest.Browser.Telemetry
	assert.False(t, tel.Enabled.Valid())
	assert.True(t, tel.Browser.Console.Enabled.Value)
	assert.True(t, tel.Browser.Network.Enabled.Value)
	assert.False(t, tel.Browser.Page.Enabled.Valid())
}

func TestCreate_TelemetryOff(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "auth_1"}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
		Domain: "example.com", ProfileName: "prof", Telemetry: "off",
	}))

	tel := captured.ManagedAuthCreateRequest.Browser.Telemetry
	require.True(t, tel.Enabled.Valid())
	assert.False(t, tel.Enabled.Value)
}

// Proxy, CAPTCHA solving, and legacy stealth are carried by the connection's
// browser config, which the API applies to login, reauth, and health-check sessions.
func TestCreate_BrowserConfig(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "auth_1"}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:        "example.com",
		ProfileName:   "prof",
		ProxyName:     "my-proxy",
		Stealth:       BoolFlag{Set: true, Value: false},
		CaptchaSolver: BoolFlag{Set: true, Value: true},
	}))

	browser := captured.ManagedAuthCreateRequest.Browser
	assert.Equal(t, "my-proxy", browser.Proxy.Name.Value)
	require.True(t, browser.Stealth.Valid())
	assert.False(t, browser.Stealth.Value)
	raw, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"captcha_solver":{"enabled":true}`)

	require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:            "example.com",
		ProfileName:       "prof",
		ChallengeHandling: BoolFlag{Set: true, Value: false},
		ProxyMode:         "auto",
	}))
	raw, err = json.Marshal(captured)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"challenge_handling":{"enabled":false}`)
	assert.Contains(t, string(raw), `"proxy":{"mode":"auto"}`)
	assert.NotContains(t, string(raw), `"captcha_solver"`)
}

func TestUpdateAndLogin_ChallengeHandlingAndLegacySolver(t *testing.T) {
	capturePtermOutput(t)
	var updated kernel.AuthConnectionUpdateParams
	var loggedIn kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			updated = body
			return &kernel.ManagedAuth{ID: id}, nil
		},
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			loggedIn = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Update(context.Background(), AuthConnectionUpdateInput{
		ID:            "auth_1",
		CaptchaSolver: BoolFlag{Set: true, Value: false},
	}))
	updatedJSON, err := json.Marshal(updated)
	require.NoError(t, err)
	assert.Contains(t, string(updatedJSON), `"captcha_solver":{"enabled":false}`)

	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{
		ID:            "auth_1",
		CaptchaSolver: BoolFlag{Set: true, Value: true},
	}))
	loginJSON, err := json.Marshal(loggedIn)
	require.NoError(t, err)
	assert.Contains(t, string(loginJSON), `"captcha_solver":{"enabled":true}`)

	require.NoError(t, c.Update(context.Background(), AuthConnectionUpdateInput{
		ID:                "auth_1",
		ChallengeHandling: BoolFlag{Set: true, Value: true},
	}))
	updatedJSON, err = json.Marshal(updated)
	require.NoError(t, err)
	assert.Contains(t, string(updatedJSON), `"challenge_handling":{"enabled":true}`)
	assert.NotContains(t, string(updatedJSON), `"captcha_solver"`)

	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{
		ID:                "auth_1",
		ChallengeHandling: BoolFlag{Set: true, Value: false},
		ProxyMode:         "auto",
	}))
	loginJSON, err = json.Marshal(loggedIn)
	require.NoError(t, err)
	assert.Contains(t, string(loginJSON), `"challenge_handling":{"enabled":false}`)
	assert.Contains(t, string(loginJSON), `"proxy":{"mode":"auto"}`)
	assert.NotContains(t, string(loginJSON), `"captcha_solver"`)

	err = c.Login(context.Background(), AuthConnectionLoginInput{
		ID:            "auth_1",
		Stealth:       BoolFlag{Set: true, Value: true},
		CaptchaSolver: BoolFlag{Set: true, Value: false},
	})
	require.ErrorContains(t, err, "--stealth=true")
}

// Region is part of the connection's browser config: create sets it, update
// moves future sessions, and login overrides it for that login only.
func TestCreate_BrowserRegion(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionNewParams
	fake := &FakeAuthConnectionService{
		NewFunc: func(ctx context.Context, body kernel.AuthConnectionNewParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: "auth_1"}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Create(context.Background(), AuthConnectionCreateInput{
		Domain:      "example.com",
		ProfileName: "prof",
		Region:      "eu-west",
	}))

	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionEuWest, captured.ManagedAuthCreateRequest.Browser.Region)
}

// Region alone is a real change, so it must satisfy update's "at least one
// field" check rather than being dropped.
func TestUpdate_BrowserRegion(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionUpdateParams
	fake := &FakeAuthConnectionService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Update(context.Background(), AuthConnectionUpdateInput{ID: "auth_1", Region: "ap-southeast"}))

	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionApSoutheast, captured.ManagedAuthUpdateRequest.Browser.Region)
}

func TestLogin_BrowserRegion(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			captured = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1", Region: "us-east"}))

	assert.Equal(t, kernel.ManagedAuthBrowserConfigRegionUsEast, captured.Browser.Region)
}

func TestCreate_InvalidRegionErrors(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}

	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain: "example.com", ProfileName: "prof", Region: "mars",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --region value")
}

func TestLogin_BrowserProxyMode(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			captured = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1", ProxyMode: "direct"}))
	assert.Equal(t, kernel.BrowserProxyModeDirect, captured.Browser.Proxy.Mode)
}

// A proxy is selected by ID or name, so an empty value is no longer a way to
// clear it: that is what --proxy-mode=auto is for.
func TestUpdate_EmptyProxySelection_Errors(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}

	err := c.Update(context.Background(), AuthConnectionUpdateInput{ID: "auth_1", ProxyIDSet: true})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--proxy-mode=auto")
}

func TestCreate_TelemetryUnknownCategoryErrors(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}
	err := c.Create(context.Background(), AuthConnectionCreateInput{
		Domain: "example.com", ProfileName: "prof", Telemetry: "bogus",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown category")
}

func TestUpdate_TelemetryCountsAsChange(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionUpdateParams
	fake := &FakeAuthConnectionService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.AuthConnectionUpdateParams, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			captured = body
			return &kernel.ManagedAuth{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	// --telemetry alone must satisfy the "at least one field" guard.
	require.NoError(t, c.Update(context.Background(), AuthConnectionUpdateInput{ID: "auth_1", Telemetry: "all"}))

	tel := captured.ManagedAuthUpdateRequest.Browser.Telemetry
	require.True(t, tel.Enabled.Valid())
	assert.True(t, tel.Enabled.Value)
}

func TestLogin_TelemetryOverride(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			captured = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1", Telemetry: "screenshot"}))
	assert.True(t, captured.Browser.Telemetry.Browser.Screenshot.Enabled.Value)
}

// canonicalSubmitFake serves the current interaction ID from `get` and captures
// what `submit` sends, which is what every canonical submission needs.
func canonicalSubmitFake(interactionID string, captured *kernel.AuthConnectionSubmitParams) *FakeAuthConnectionService {
	return &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{ID: id, InteractionID: interactionID}, nil
		},
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			*captured = body
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}
}

func TestSubmit_CanonicalChoiceID(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionSubmitParams
	c := AuthConnectionCmd{svc: canonicalSubmitFake("mai_current", &captured)}
	require.NoError(t, c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:               "auth_1",
		SelectedChoiceID: "choice_sms",
	}))
	require.True(t, captured.SubmitFieldsRequest.SelectedChoiceID.Valid())
	assert.Equal(t, "choice_sms", captured.SubmitFieldsRequest.SelectedChoiceID.Value)
	// Legacy fields must stay absent so the API sees exactly one submit mode.
	assert.Nil(t, captured.SubmitFieldsRequest.Fields)
}

func TestSubmit_CanonicalFieldValues(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionSubmitParams
	c := AuthConnectionCmd{svc: canonicalSubmitFake("mai_current", &captured)}
	require.NoError(t, c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:                   "auth_1",
		CanonicalFieldValues: map[string]string{"field_email": "me@example.com"},
	}))
	assert.Equal(t, map[string]string{"field_email": "me@example.com"}, captured.SubmitFieldsRequest.FieldValues)
	assert.Nil(t, captured.SubmitFieldsRequest.Fields)
}

func TestSubmit_CanonicalResolvesCurrentInteractionID(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionSubmitParams
	c := AuthConnectionCmd{svc: canonicalSubmitFake("mai_current", &captured)}
	require.NoError(t, c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:                   "auth_1",
		CanonicalFieldValues: map[string]string{"field_email": "me@example.com"},
	}))
	require.True(t, captured.SubmitFieldsRequest.InteractionID.Valid())
	assert.Equal(t, "mai_current", captured.SubmitFieldsRequest.InteractionID.Value)
}

func TestSubmit_ExplicitInteractionIDIsNotOverwritten(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionSubmitParams
	fake := canonicalSubmitFake("mai_current", &captured)
	getCalls := 0
	inner := fake.GetFunc
	fake.GetFunc = func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
		getCalls++
		return inner(ctx, id, opts...)
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:               "auth_1",
		SelectedChoiceID: "choice_sms",
		// Pinning an older interaction is how a caller detects that the flow moved
		// on, so the CLI must forward it untouched.
		InteractionID: "mai_pinned",
	}))
	assert.Equal(t, 0, getCalls)
	require.True(t, captured.SubmitFieldsRequest.InteractionID.Valid())
	assert.Equal(t, "mai_pinned", captured.SubmitFieldsRequest.InteractionID.Value)
}

func TestSubmit_LegacyModeOmitsInteractionID(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionSubmitParams
	fake := &FakeAuthConnectionService{
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			captured = body
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:          "auth_1",
		FieldValues: map[string]string{"username": "me"},
	}))
	// The API rejects an interaction ID paired with a legacy submit mode.
	assert.False(t, captured.SubmitFieldsRequest.InteractionID.Valid())
}

func TestSubmit_InteractionIDRequiresCanonicalMode(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:            "auth_1",
		FieldValues:   map[string]string{"username": "me"},
		InteractionID: "mai_current",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the --interaction-id flag is only valid with --field-value or --choice-id")
}

func TestSubmit_CanonicalWithoutPendingInteractionErrors(t *testing.T) {
	capturePtermOutput(t)
	submitted := false
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{ID: id}, nil
		},
		SubmitFunc: func(ctx context.Context, id string, body kernel.AuthConnectionSubmitParams, opts ...option.RequestOption) (*kernel.SubmitFieldsResponse, error) {
			submitted = true
			return &kernel.SubmitFieldsResponse{Accepted: true}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:               "auth_1",
		SelectedChoiceID: "choice_sms",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no canonical interaction awaiting input")
	assert.False(t, submitted)
}

func TestSubmit_CanonicalGetErrorSurfaced(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return nil, errors.New("boom")
		},
	}
	c := AuthConnectionCmd{svc: fake}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:                   "auth_1",
		CanonicalFieldValues: map[string]string{"field_email": "me@example.com"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "interaction ID resolution")
}

func TestSubmit_CanonicalAndLegacyAreMutuallyExclusive(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}
	err := c.Submit(context.Background(), AuthConnectionSubmitInput{
		ID:                   "auth_1",
		FieldValues:          map[string]string{"email": "a@b.com"},
		CanonicalFieldValues: map[string]string{"field_email": "a@b.com"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provide exactly one of")
}

func TestTimeline_RendersEventsAndPagination(t *testing.T) {
	buf := capturePtermOutput(t)
	var captured kernel.AuthConnectionTimelineParams
	// Decoded from JSON so the telemetry_captured field registers as present;
	// the CLI distinguishes "reported false" from "not reported at all".
	var loginEvent kernel.ManagedAuthTimelineEvent
	require.NoError(t, json.Unmarshal([]byte(`{
		"id": "e1",
		"type": "login",
		"status": "SUCCESS",
		"browser_session_id": "browser_1",
		"telemetry_captured": true,
		"completed_at": "2026-09-21T12:00:00Z"
	}`), &loginEvent))
	fake := &FakeAuthConnectionService{
		TimelineFunc: func(ctx context.Context, id string, query kernel.AuthConnectionTimelineParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent], error) {
			captured = query
			// Return perPage+1 events so the CLI reports another page exists.
			return &pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent]{
				Items: []kernel.ManagedAuthTimelineEvent{
					loginEvent,
					{ID: "e2", Type: "health_check", Status: "AUTHENTICATED", Result: kernel.ManagedAuthHealthCheckResultInconclusive},
					{ID: "e3", Type: "reauth", Status: "FAILED", ErrorMessage: "boom"},
				},
			}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Timeline(context.Background(), AuthConnectionTimelineInput{ID: "auth_1", Page: 1, PerPage: 2}))

	// The +1 trick: request one more than a page to detect hasMore.
	require.True(t, captured.Limit.Valid())
	assert.Equal(t, int64(3), captured.Limit.Value)
	assert.Equal(t, int64(0), captured.Offset.Value)

	out := pterm.RemoveColorFromString(buf.String())
	assert.Contains(t, out, "browser_1")
	assert.Regexp(t, `health_check\s+\|\s+AUTHENTICATED\s+\|\s+INCONCLUSIVE`, out)
	// Telemetry capture is reported for events that have a browser session.
	assert.Contains(t, out, "Telemetry")
	assert.Regexp(t, `browser_1.*yes`, out)
	// completed_at is shown for terminal attempts and dashed out otherwise.
	assert.Contains(t, out, "Completed")
	assert.Contains(t, out, util.FormatLocal(time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)))
	// The third event is truncated off the page.
	assert.NotContains(t, out, "boom")
	assert.Contains(t, out, "Has more: yes")
	assert.Contains(t, out, "kernel auth connections timeline auth_1 --page 2 --per-page 2")
}

func TestTimeline_TypeFilterValidated(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}
	err := c.Timeline(context.Background(), AuthConnectionTimelineInput{ID: "auth_1", Type: "bogus"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --type")

	var captured kernel.AuthConnectionTimelineParams
	fake := &FakeAuthConnectionService{
		TimelineFunc: func(ctx context.Context, id string, query kernel.AuthConnectionTimelineParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent], error) {
			captured = query
			return &pagination.OffsetPagination[kernel.ManagedAuthTimelineEvent]{}, nil
		},
	}
	c = AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Timeline(context.Background(), AuthConnectionTimelineInput{ID: "auth_1", Type: "health_check"}))
	assert.Equal(t, kernel.AuthConnectionTimelineParamsTypeHealthCheck, captured.Type)
}

func TestGet_ShowsCanonicalFieldsAndChoices(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			return &kernel.ManagedAuth{
				ID:     id,
				Domain: "example.com",
				Fields: []kernel.ManagedAuthField{
					{ID: "field_email", Ref: "email", Type: "identifier", Label: "Email", Required: true},
				},
				Choices: []kernel.ManagedAuthChoice{
					{ID: "choice_sms", Label: "Text me", Type: "mfa_method"},
				},
			}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "auth_1"}))

	out := buf.String()
	assert.Contains(t, out, "field_email")
	assert.Contains(t, out, "ref=email")
	assert.Contains(t, out, "choice_sms")
}

func TestAuthConnectionsGet_TelemetryEnabledWithoutCategories(t *testing.T) {
	setupStdoutCapture(t)
	// The API preserves the create-browser config verbatim, so an enabled
	// connection can come back as {"enabled": true} with no category object.
	// Rendering that as "disabled" would invert the connection's real state.
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(`{"id":"conn-1","browser":{"telemetry":{"enabled":true}}}`), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	assert.Contains(t, outBuf.String(), "enabled (default categories)")
}

func TestAuthConnectionsGet_TelemetryShowsExportDestination(t *testing.T) {
	setupStdoutCapture(t)
	// A connection bound to an OTLP destination reports where its sessions export,
	// so the destination is visible without reading the raw JSON. Unlike a browser
	// session's resolved config (where destination is the ID string), a connection
	// echoes the stored request verbatim, so destination is an {id, name} object.
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(`{"id":"conn-1","browser":{"telemetry":{"enabled":true,"browser":{"console":{"enabled":true}},"export":{"otlp":{"enabled":true,"destination":{"id":"dest-abc"}}}}}}`), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	out := outBuf.String()
	assert.Contains(t, out, "console")
	assert.Contains(t, out, "exporting to dest-abc")
}

func TestAuthConnectionsGet_TelemetryShowsExportDestinationByName(t *testing.T) {
	setupStdoutCapture(t)
	// A connection created with --telemetry-export-otlp <name> stores the name, so
	// that is what comes back; fall back to it when no ID is present.
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(`{"id":"conn-1","browser":{"telemetry":{"enabled":true,"export":{"otlp":{"enabled":true,"destination":{"name":"my-collector"}}}}}}`), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	assert.Contains(t, outBuf.String(), "exporting to my-collector")
}

func TestAuthConnectionsGet_TelemetryOmitsExportWhenDisabled(t *testing.T) {
	setupStdoutCapture(t)
	// An export block that is present but disabled must not read as "exporting".
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(`{"id":"conn-1","browser":{"telemetry":{"enabled":true,"export":{"otlp":{"enabled":false}}}}}`), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	assert.NotContains(t, outBuf.String(), "exporting to")
}

func TestAuthConnectionsGet_TelemetryRowOmittedWhenOff(t *testing.T) {
	setupStdoutCapture(t)
	// Telemetry that is off is not reported at all, rather than shown as a
	// "disabled" row alongside the connection's real settings.
	fake := &FakeAuthConnectionService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ManagedAuth, error) {
			var auth kernel.ManagedAuth
			require.NoError(t, json.Unmarshal([]byte(`{"id":"conn-1","browser":{"telemetry":{"enabled":false}}}`), &auth))
			return &auth, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}

	require.NoError(t, c.Get(context.Background(), AuthConnectionGetInput{ID: "conn-1"}))
	assert.NotContains(t, outBuf.String(), "Browser Telemetry")
}

func TestLogin_SkillMode(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			captured = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1", SkillMode: "disabled"}))
	assert.Equal(t, kernel.AuthConnectionLoginParamsSkillModeDisabled, captured.SkillMode)
}

// Omitting --skill-mode leaves the field unset, so the API keeps its default of
// enabled rather than the CLI pinning a mode the user never asked for.
func TestLogin_SkillModeOmitted(t *testing.T) {
	capturePtermOutput(t)
	var captured kernel.AuthConnectionLoginParams
	fake := &FakeAuthConnectionService{
		LoginFunc: func(ctx context.Context, id string, body kernel.AuthConnectionLoginParams, opts ...option.RequestOption) (*kernel.LoginResponse, error) {
			captured = body
			return &kernel.LoginResponse{ID: id}, nil
		},
	}
	c := AuthConnectionCmd{svc: fake}
	require.NoError(t, c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1"}))
	assert.Empty(t, string(captured.SkillMode))
}

func TestLogin_InvalidSkillModeErrors(t *testing.T) {
	capturePtermOutput(t)
	c := AuthConnectionCmd{svc: &FakeAuthConnectionService{}}

	err := c.Login(context.Background(), AuthConnectionLoginInput{ID: "auth_1", SkillMode: "mars"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --skill-mode value")
}
