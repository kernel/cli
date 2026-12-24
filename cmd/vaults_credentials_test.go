package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const credentialFixture = `{"id":"credential-1","key":"login","type":"credential","version":2,"spec":{"description":"Website login","fields":[{"name":"password","label":"Account Password","type":"password","required":true,"sensitive":true,"value":"never-print"}]},"state":{"status":"pending_collection","fields":{"password":{"has_value":false,"value":"never-print"}}},"action":{"name":"collect","url":"https://vault.kernel.sh/collect#token=item.random","expires_at":"2026-10-01T00:00:00Z"},"available_operations":[{"type":"collect","description":"Open the form"},{"type":"fill","description":"Fill the form"}],"available_expansions":[]}`

func credentialSpecFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "spec.json")
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return path
}

func TestCredentialCreateAndUpdate(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	for _, update := range []bool{false, true} {
		t.Run(fmt.Sprint(update), func(t *testing.T) {
			calls := 0
			client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, "/vaults/user/items/login", r.URL.Path)
				var body map[string]json.RawMessage
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.JSONEq(t, `"credential"`, string(body["type"]))
				if update {
					assert.Equal(t, "PATCH", r.Method)
					assert.JSONEq(t, `2`, string(body["version"]))
					assert.JSONEq(t, `"credential-1"`, string(body["expected_item_id"]))
					assert.JSONEq(t, `{"fields":{"password":{"value":null}}}`, string(body["spec"]))
				} else {
					assert.Equal(t, "PUT", r.Method)
					assert.JSONEq(t, `{"provider":"kernel","fields":[{"name":"password","label":"Account Password","type":"password","required":true}]}`, string(body["spec"]))
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, credentialFixture)
			})
			args := []string{"vaults", "credentials", "create", "user", "login", "--spec-file", credentialSpecFile(t, `{"fields":[{"name":"password","label":"Account Password","type":"password","required":true}]}`), "-o", "json"}
			if update {
				args[2] = "update"
				args[6] = credentialSpecFile(t, `{"fields":{"password":{"value":null}}}`)
				args = append(args, "--version", "2", "--expected-item-id", "credential-1")
			}
			out, _, err := executeVaultCommand(t, client, args...)
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
			assert.NotContains(t, out, "never-print")
			assert.Contains(t, out, `"has_value": false`)
			assert.Contains(t, out, `"version": 2`)
			assert.Contains(t, out, `"label": "Account Password"`)
			assert.Contains(t, out, "#token=item.random")
		})
	}
}

func TestCredentialHPKEEnvelopePassThrough(t *testing.T) {
	const encrypted = `"hpke-v1.key-id.ciphertext"`
	for _, tc := range []struct{ verb, method, spec, request string }{
		{"create", http.MethodPut, `{"fields":[{"name":"password","type":"password","encrypted_value":` + encrypted + `}]}`, `{"type":"credential","spec":{"provider":"kernel","fields":[{"name":"password","type":"password","encrypted_value":` + encrypted + `}]}}`},
		{"update", http.MethodPatch, `{"fields":{"password":{"encrypted_value":` + encrypted + `}}}`, `{"type":"credential","version":2,"spec":{"fields":{"password":{"encrypted_value":` + encrypted + `}}}}`},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.method, r.Method)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tc.request, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, credentialFixture)
			})
			args := []string{"vaults", "credentials", tc.verb, "user", "login", "--spec-file", credentialSpecFile(t, tc.spec), "-o", "json"}
			if tc.verb == "update" {
				args = append(args, "--version", "2")
			}
			_, _, err := executeVaultCommand(t, client, args...)
			require.NoError(t, err)
		})
	}
}

func TestCredentialDomain(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	for _, tt := range []struct {
		name, verb, file, wantSpec string
		flags                      []string
	}{
		{"spec domain", "create", `{"domain":"spec.example","fields":[{"name":"password","type":"password"}]}`, `{"provider":"kernel","domain":"spec.example","fields":[{"name":"password","type":"password"}]}`, nil},
		{"create flag overrides spec", "create", `{"domain":"spec.example","fields":[{"name":"password","type":"password"}]}`, `{"provider":"kernel","domain":"flag.example","fields":[{"name":"password","type":"password"}]}`, []string{"--domain", "flag.example"}},
		{"domain only", "update", "", `{"domain":"flag.example"}`, []string{"--domain", "flag.example"}},
		{"explicit clear overrides spec", "update", `{"domain":"spec.example","description":"New title"}`, `{"domain":"","description":"New title"}`, []string{"--domain="}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]json.RawMessage
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if tt.verb == "update" {
					assert.Equal(t, http.MethodPatch, r.Method)
					assert.Equal(t, "2", string(body["version"]))
				} else {
					assert.Equal(t, http.MethodPut, r.Method)
				}
				assert.JSONEq(t, tt.wantSpec, string(body["spec"]))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, strings.Replace(credentialFixture, `"description":"Website login"`, `"description":"Website login","domain":"public.example"`, 1))
			})
			args := []string{"vaults", "credentials", tt.verb, "user", "login", "-o", "json"}
			if tt.verb == "update" {
				args = append(args, "--version", "2")
			}
			if tt.file != "" {
				args = append(args, "--spec-file", credentialSpecFile(t, tt.file))
			}
			out, _, err := executeVaultCommand(t, client, append(args, tt.flags...)...)
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
			assert.Contains(t, out, `"domain": "public.example"`)
			assert.NotContains(t, out, "never-print")
		})
	}
}

func TestCredentialDomainRequiresKernelProvider(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid input reached API") })
	_, _, err := executeVaultCommand(t, client, "vaults", "credentials", "create", "user", "login", "--domain", "test.example", "--spec-file", credentialSpecFile(t, `{"provider":"managed_auth","connection_id":"connection-1"}`))
	require.ErrorContains(t, err, "--domain is only supported for KERNEL-hosted credentials")
	_, _, err = executeVaultCommand(t, client, "vaults", "credentials", "update", "user", "login", "--version", "2")
	require.ErrorContains(t, err, "[spec-file domain]")
}

func TestCredentialWriteErrorsAreRedactedAndNotRetried(t *testing.T) {
	for _, status := range []int{400, 409, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				io.WriteString(w, `{"message":"secret-echo"}`)
			})
			c := VaultsCmd{vaults: &client.Vaults}
			err := c.saveCredential(context.Background(), "user", "login", []byte(`{"fields":[{"name":"password","type":"password","value":"secret-echo"}]}`), nil, false, 0, "", "json", false)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret-echo")
			assert.Equal(t, 1, calls)
		})
	}
}

func TestCredentialCollectAndFill(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	for _, status := range []string{"collect", "completed", "failed", "unknown"} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				if calls == 1 {
					io.WriteString(w, credentialFixture)
					return
				}
				assert.Equal(t, "POST", r.Method)
				data, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				if status == "collect" {
					assert.JSONEq(t, `{"type":"collect"}`, string(data))
					io.WriteString(w, credentialFixture)
					return
				}
				assert.JSONEq(t, `{"type":"fill","browser_id":"browser-1","fields":[{"field":"password","selector":"#password"}]}`, string(data))
				fieldStatus := status
				if status == "completed" {
					fieldStatus = "filled"
				}
				io.WriteString(w, fmt.Sprintf(`{"type":"fill","status":%q,"fields":[{"index":0,"status":%q}],"secret":"never-print"}`, status, fieldStatus))
			})
			op := "fill"
			if status == "collect" {
				op = "collect"
			}
			args := []string{"vaults", "items", "invoke", "user", "login", op, "-o", "json"}
			if op == "fill" {
				args = append(args, "--spec-file", credentialSpecFile(t, `{"browser_id":"browser-1","fields":[{"field":"password","selector":"#password"}]}`))
			}
			out, _, err := executeVaultCommand(t, client, args...)
			if status == "failed" || status == "unknown" {
				require.ErrorContains(t, err, "fill "+status)
				assert.True(t, json.Valid([]byte(out)))
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, 2, calls)
			assert.NotContains(t, out, "never-print")
		})
	}
}

func TestCredentialOperationDoesNotRetainOldAction(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	var response map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(credentialFixture), &response))
	delete(response, "action")
	fresh, err := json.Marshal(response)
	require.NoError(t, err)
	calls := 0
	client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			io.WriteString(w, credentialFixture)
		} else {
			w.Write(fresh)
		}
	})
	out, _, err := executeVaultCommand(t, client, "vaults", "items", "invoke", "user", "login", "collect", "-o", "json")
	require.NoError(t, err)
	assert.NotContains(t, out, "#token=")
}

func TestCredentialFillErrorCodes(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	for _, code := range []string{"ambiguous_selector", "secret-echo"} {
		calls := 0
		client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			if calls == 1 {
				io.WriteString(w, credentialFixture)
				return
			}
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"code":%q,"message":"secret-echo"}`, code)
		})
		_, _, err := executeVaultCommand(t, client, "vaults", "items", "invoke", "user", "login", "fill", "--spec-file", credentialSpecFile(t, `{"browser_id":"browser-1","fields":[{"field":"password","selector":"#password"}]}`))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret-echo")
		assert.Equal(t, 2, calls)
		if code == "ambiguous_selector" {
			assert.Contains(t, err.Error(), code)
		}
	}
}

func TestCredentialFillRejectsUnsafeOutcomes(t *testing.T) {
	for _, raw := range []string{
		`{"type":"fill","status":"secret-echo","fields":[]}`,
		`{"type":"fill","status":"completed","fields":[{"index":0,"status":"filled","error_code":"secret-echo"}]}`,
		`{"type":"fill","status":"completed","fields":[]}`,
	} {
		result, err := parseVaultFillResult(json.RawMessage(raw), 1)
		require.Error(t, err)
		assert.Nil(t, result)
		assert.NotContains(t, err.Error(), "secret-echo")
	}
}

func TestCredentialDiscoveryAndInvalidInput(t *testing.T) {
	for _, path := range []string{"credentials", "credentials create", "credentials update", "items", "items invoke"} {
		cmd, _, err := newVaultsCommand().Find(strings.Fields(path))
		require.NoError(t, err)
		assert.NotEmpty(t, cmd.Long)
	}
	client := vaultTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("invalid input reached API") })
	for _, body := range []string{"null", "[]", "{} {}", strings.Repeat("x", 128*1024+1)} {
		_, _, err := executeVaultCommand(t, client, "vaults", "credentials", "create", "user", "login", "--spec-file", credentialSpecFile(t, body))
		require.Error(t, err)
	}
	cmd, _, err := newVaultsCommand().Find([]string{"credentials", "create"})
	require.NoError(t, err)
	cmd.Flags().Set("spec-file", "-")
	cmd.SetIn(strings.NewReader(`{"fields":{}}`))
	data, err := readVaultJSONFile(cmd, "spec-file")
	require.NoError(t, err)
	assert.JSONEq(t, `{"fields":{}}`, string(data))
}

func TestCredentialSpecInputProvider(t *testing.T) {
	spec, err := credentialSpecInput([]byte(`{"provider":"kernel","fields":[{"name":"password","type":"password"}]}`))
	require.NoError(t, err)
	require.NotNil(t, spec.OfKernel)
	assert.EqualValues(t, "kernel", spec.OfKernel.Provider)

	_, err = credentialSpecInput([]byte(`{"provider":"bitwarden","fields":[{"name":"password","type":"password"}]}`))
	assert.EqualError(t, err, "credential spec provider must be kernel, 1password, or managed_auth")
}
