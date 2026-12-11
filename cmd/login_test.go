package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/fang"
	"github.com/charmbracelet/lipgloss/v2"
	"github.com/kernel/cli/pkg/auth"
	"github.com/pterm/pterm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testSpinner struct {
	stops int
}

func (s *testSpinner) Stop() error {
	s.stops++
	return nil
}

func TestCompleteLoginOutput(t *testing.T) {
	tests := []struct {
		name         string
		authErr      error
		saveErr      error
		cancel       bool
		wantErr      bool
		wantSave     bool
		wantSuccess  int
		wantErrors   int
		wantOutput   []string
		absentOutput []string
	}{
		{
			name:        "success",
			wantSave:    true,
			wantSuccess: 1,
			wantOutput: []string{
				"Successfully authenticated with Kernel!",
				"You can now use other Kernel CLI commands without setting KERNEL_API_KEY",
			},
			absentOutput: []string{"Authentication successful!", "ERROR"},
		},
		{
			name:       "consent denial",
			authErr:    auth.ErrAuthorizationDenied,
			wantErr:    true,
			wantErrors: 1,
			wantOutput: []string{"authorization denied; no new credentials were saved"},
			absentOutput: []string{
				"Authentication failed",
				"Successfully authenticated",
			},
		},
		{
			name:       "generic authentication failure",
			authErr:    errors.New("authorization server unavailable"),
			wantErr:    true,
			wantErrors: 1,
			wantOutput: []string{"authentication failed: authorization server unavailable"},
			absentOutput: []string{
				"Successfully authenticated",
			},
		},
		{
			name:       "expired login code",
			authErr:    auth.ErrDeviceCodeExpired,
			wantErr:    true,
			wantErrors: 1,
			wantOutput: []string{
				"authentication failed: the login code expired before it was approved",
				"run 'kernel login' again",
			},
			absentOutput: []string{
				"Successfully authenticated",
			},
		},
		{
			name:       "credential save failure",
			saveErr:    errors.New("credential store unavailable"),
			wantErr:    true,
			wantSave:   true,
			wantErrors: 1,
			wantOutput: []string{
				"OAuth authorization completed, but credentials could not be saved: credential store unavailable",
				"fix credential storage and run 'kernel login' again",
			},
			absentOutput: []string{"SUCCESS", "Successfully authenticated"},
		},
		{
			name:       "cancellation",
			authErr:    context.Canceled,
			cancel:     true,
			wantErr:    true,
			wantErrors: 1,
			wantOutput: []string{"authentication cancelled by user"},
			absentOutput: []string{
				"authentication failed",
				"Successfully authenticated",
			},
		},
		{
			name:       "ambient cancellation does not mask authentication failure",
			authErr:    errors.New("authorization server unavailable"),
			cancel:     true,
			wantErr:    true,
			wantErrors: 1,
			wantOutput: []string{"authentication failed: authorization server unavailable"},
			absentOutput: []string{
				"authentication cancelled",
				"Successfully authenticated",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := capturePtermOutput(t)
			ctx, cancel := context.WithCancel(context.Background())
			if tt.cancel {
				cancel()
			} else {
				defer cancel()
			}

			spinner := &testSpinner{}
			saveCalled := false
			err := completeLogin(
				ctx,
				spinner,
				func(context.Context) (*auth.TokenStorage, error) {
					return &auth.TokenStorage{}, tt.authErr
				},
				func(*auth.TokenStorage) error {
					saveCalled = true
					return tt.saveErr
				},
			)

			if tt.wantErr {
				require.Error(t, err)
				renderCommandError(output, fang.Styles{
					ErrorText: lipgloss.NewStyle(),
					Program:   fang.Program{Flag: lipgloss.NewStyle()},
				}, err)
			} else {
				require.NoError(t, err)
			}

			rendered := ansiEscapes.ReplaceAllString(output.String(), "")
			assert.Equal(t, 1, spinner.stops)
			assert.Equal(t, tt.wantSave, saveCalled)
			assert.Equal(t, tt.wantSuccess, strings.Count(rendered, "SUCCESS"), rendered)
			assert.Equal(t, tt.wantErrors, strings.Count(rendered, "ERROR"), rendered)
			for _, want := range tt.wantOutput {
				assert.Contains(t, rendered, want)
			}
			for _, absent := range tt.absentOutput {
				assert.NotContains(t, rendered, absent)
			}
		})
	}
}

func TestLoginNoBrowserFlag(t *testing.T) {
	flag := loginCmd.Flags().Lookup("no-browser")
	require.NotNil(t, flag, "kernel login has no --no-browser flag")
	assert.Equal(t, "false", flag.DefValue)
	assert.False(t, loginFlowOptions(loginCmd).NoBrowser)

	require.NoError(t, loginCmd.Flags().Set("no-browser", "true"))
	t.Cleanup(func() { _ = loginCmd.Flags().Set("no-browser", "false") })
	assert.True(t, loginFlowOptions(loginCmd).NoBrowser)
}

func TestLoginHelpDescribesDeviceFlow(t *testing.T) {
	help := loginCmd.Long
	assert.Contains(t, help, "one-time code")
	assert.Contains(t, help, "--no-browser")
	assert.NotContains(t, help, "callback")
}

func TestLoginFlowOptionsUseAuthOverrides(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com/")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	opts := loginFlowOptions(loginCmd)
	assert.Equal(t, "https://auth.dev.onkernel.com", opts.AuthBaseURL)
	assert.Equal(t, "staging-client-id", opts.ClientID)
}

// An auth URL that is refused is not printed: it may hold credentials.
func TestLoginDoesNotPrintRefusedAuthURL(t *testing.T) {
	tests := []struct {
		name    string
		authURL string
		wantErr string
	}{
		{name: "userinfo", authURL: "https://user:hunter2@auth.example.invalid", wantErr: "must not contain credentials"},
		{name: "userinfo over http", authURL: "http://user:hunter2@auth.example.invalid", wantErr: "must not contain credentials"},
		{name: "userinfo in an unparseable URL", authURL: "https://user:hunter2@auth.example.invalid/\x7f", wantErr: "not a valid URL"},
		{name: "userinfo in an opaque URL", authURL: "https:user:hunter2@auth.example.invalid", wantErr: "https URL with a host"},
		{name: "secret in query", authURL: "https://auth.example.invalid?token=hunter2", wantErr: "query or fragment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("KERNEL_AUTH_BASE_URL", tt.authURL)
			require.NoError(t, loginCmd.Flags().Set("force", "true"))
			t.Cleanup(func() { _ = loginCmd.Flags().Set("force", "false") })
			output := capturePtermOutput(t)

			err := runLogin(loginCmd, nil)
			require.ErrorContains(t, err, "authentication failed: invalid auth base URL")
			require.ErrorContains(t, err, tt.wantErr)
			renderCommandError(output, fang.Styles{
				ErrorText: lipgloss.NewStyle(),
				Program:   fang.Program{Flag: lipgloss.NewStyle()},
			}, err)

			rendered := output.String()
			assert.NotContains(t, rendered, "hunter2")
			assert.NotContains(t, rendered, "user:")
			assert.NotContains(t, rendered, "Auth URL:")
			assert.Contains(t, rendered, tt.wantErr)
		})
	}
}

// Plain HTTP to an authorization server on this machine has to be asked for.
func TestLoginFlowOptionsLoopbackHTTP(t *testing.T) {
	for value, want := range map[string]bool{
		"":      false,
		"0":     false,
		"false": false,
		"yes":   false,
		"1":     true,
		"true":  true,
	} {
		t.Run("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP="+value, func(t *testing.T) {
			t.Setenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP", value)
			assert.Equal(t, want, loginFlowOptions(loginCmd).AllowLoopbackHTTP)
		})
	}
}

// The spinner starts only once the flow has printed the code and URLs, and
// not at all for a login that fails before there is anything to wait for.
func TestDeviceLoginSpinnerOrdering(t *testing.T) {
	tests := []struct {
		name       string
		waits      bool
		flowErr    error
		wantEvents []string
		wantErr    string
	}{
		{
			name:       "approved login",
			waits:      true,
			wantEvents: []string{"print code and URLs", "start spinner", "poll", "stop spinner", "save"},
		},
		{
			name:       "denied while waiting",
			waits:      true,
			flowErr:    auth.ErrAuthorizationDenied,
			wantEvents: []string{"print code and URLs", "start spinner", "poll", "stop spinner"},
			wantErr:    "authorization denied",
		},
		{
			name:       "fails before waiting",
			flowErr:    errors.New("invalid auth base URL"),
			wantEvents: nil,
			wantErr:    "authentication failed: invalid auth base URL",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capturePtermOutput(t)
			var events []string
			err := deviceLogin(
				context.Background(),
				auth.DeviceFlowOptions{NoBrowser: true},
				func() spinnerStopper {
					events = append(events, "start spinner")
					return stopFunc(func() { events = append(events, "stop spinner") })
				},
				func(_ context.Context, opts auth.DeviceFlowOptions) (*auth.TokenStorage, error) {
					assert.True(t, opts.NoBrowser, "options are not passed to the flow")
					if tt.waits {
						events = append(events, "print code and URLs")
						opts.OnWaiting()
						events = append(events, "poll")
					}
					return &auth.TokenStorage{}, tt.flowErr
				},
				func(*auth.TokenStorage) error {
					events = append(events, "save")
					return nil
				},
			)
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
			assert.Equal(t, tt.wantEvents, events)
		})
	}
}

type stopFunc func()

func (f stopFunc) Stop() error {
	f()
	return nil
}

// kernel login --no-browser against an authorization server: the code and
// URLs are on screen before the spinner starts, and the credentials saved are
// the ones the server issued.
func TestDeviceLoginNoBrowserEndToEnd(t *testing.T) {
	var server *httptest.Server
	var polls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "kdc_device-code",
			"user_code":                 "WDJB-MJHT",
			"verification_uri":          server.URL + "/oauth/device",
			"verification_uri_complete": server.URL + "/oauth/device?user_code=WDJB-MJHT",
			"expires_in":                600,
			"interval":                  1,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		assert.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", r.FormValue("grant_type"))
		assert.Equal(t, "kdc_device-code", r.FormValue("device_code"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access-token",
			"refresh_token": "krt_refresh-token",
			"token_type":    "Bearer",
			"expires_in":    600,
			"org_id":        "org_1",
			"access_scope":  "organization",
			"projects":      []string{"proj_a"},
		})
	})
	server = httptest.NewServer(mux)
	defer server.Close()

	t.Setenv("KERNEL_AUTH_BASE_URL", server.URL)
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "client-id")
	t.Setenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP", "1")
	require.NoError(t, loginCmd.Flags().Set("no-browser", "true"))
	t.Cleanup(func() { _ = loginCmd.Flags().Set("no-browser", "false") })

	output := capturePtermOutput(t)
	spinner := &testSpinner{}
	var outputAtSpinnerStart string
	pollsAtSpinnerStart := int32(-1)
	var saved *auth.TokenStorage

	err := deviceLogin(
		context.Background(),
		loginFlowOptions(loginCmd),
		func() spinnerStopper {
			outputAtSpinnerStart = output.String()
			pollsAtSpinnerStart = polls.Load()
			return spinner
		},
		auth.StartDeviceFlow,
		func(tokens *auth.TokenStorage) error {
			saved = tokens
			return nil
		},
	)
	require.NoError(t, err)

	assert.Zero(t, pollsAtSpinnerStart, "spinner started after polling began")
	assert.Contains(t, outputAtSpinnerStart, "WDJB-MJHT")
	assert.Contains(t, outputAtSpinnerStart, server.URL+"/oauth/device?user_code=WDJB-MJHT")
	assert.Contains(t, outputAtSpinnerStart, "Or open "+server.URL+"/oauth/device on any device")
	assert.Equal(t, 1, spinner.stops)
	assert.Contains(t, output.String(), "Successfully authenticated with Kernel!")

	require.NotNil(t, saved)
	assert.Equal(t, "access-token", saved.AccessToken)
	assert.Equal(t, "krt_refresh-token", saved.RefreshToken)
	assert.Equal(t, "org_1", saved.OrgID)
	assert.Equal(t, []string{"proj_a"}, saved.Projects)
	assert.True(t, saved.ScopeRecorded)
	assert.Equal(t, server.URL, saved.AuthBaseURL)
	assert.Equal(t, "client-id", saved.OAuthClientID)
	assert.Equal(t, "project proj_a", accessScopeLabel(saved))
}

// Without the loopback opt-in, a plain HTTP authorization server is refused
// before anything is sent to it.
func TestDeviceLoginRefusesPlainHTTPIssuer(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()

	t.Setenv("KERNEL_AUTH_BASE_URL", server.URL)
	t.Setenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP", "")
	capturePtermOutput(t)

	err := deviceLogin(
		context.Background(),
		loginFlowOptions(loginCmd),
		func() spinnerStopper {
			t.Error("spinner started for a login that never began")
			return &testSpinner{}
		},
		auth.StartDeviceFlow,
		func(*auth.TokenStorage) error {
			t.Error("credentials saved")
			return nil
		},
	)
	require.ErrorContains(t, err, "must use https")
	assert.Zero(t, requests.Load())
}

func TestLoginSpinnerClearsWaitingOutput(t *testing.T) {
	rawOutput := pterm.RawOutput
	pterm.RawOutput = false
	t.Cleanup(func() { pterm.RawOutput = rawOutput })

	var output bytes.Buffer
	spinner := newLoginSpinner().WithWriter(&output)
	spinner.IsActive = true
	spinner.UpdateText("Waiting for authentication...")
	require.Contains(t, output.String(), "Waiting for authentication...")

	require.NoError(t, spinner.Stop())
	assert.NotContains(t, visibleTerminalOutput(output.String()), "Waiting for authentication...")
}

func visibleTerminalOutput(output string) string {
	var visible strings.Builder
	line := make([]rune, 0, len(output))
	cursor := 0
	for _, r := range output {
		switch r {
		case '\r':
			cursor = 0
		case '\n':
			visible.WriteString(string(line))
			visible.WriteRune('\n')
			line = line[:0]
			cursor = 0
		default:
			if cursor == len(line) {
				line = append(line, r)
			} else {
				line[cursor] = r
			}
			cursor++
		}
	}
	visible.WriteString(string(line))
	return visible.String()
}
