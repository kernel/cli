package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testDeployRuntimePolicy = `{"statements":[{"action":"invocations:write","resource":"projects/proj_123/*"}]}`

func TestDeployRuntimePolicyMultipart(t *testing.T) {
	for _, tt := range []struct {
		name   string
		github bool
		policy string
	}{
		{name: "local with policy", policy: testDeployRuntimePolicy},
		{name: "local without policy"},
		{name: "GitHub with policy", github: true, policy: testDeployRuntimePolicy},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				assert.Equal(t, "proj_123", r.Header.Get("X-Kernel-Project"))
				switch r.URL.Path {
				case "/deployments":
					reader, err := r.MultipartReader()
					if !assert.NoError(t, err) {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					values := map[string]string{}
					contentTypes := map[string]string{}
					for {
						part, err := reader.NextPart()
						if errors.Is(err, io.EOF) {
							break
						}
						if !assert.NoError(t, err) {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						name := part.FormName()
						assert.NotContains(t, values, name, "duplicate multipart part")
						data, err := io.ReadAll(part)
						assert.NoError(t, err)
						values[name] = string(data)
						contentTypes[name] = part.Header.Get("Content-Type")
					}
					if tt.policy != "" {
						assert.Equal(t, "application/json", contentTypes["runtime_policy"])
						assert.JSONEq(t, tt.policy, values["runtime_policy"])
					} else {
						assert.NotContains(t, values, "runtime_policy")
					}
					assert.Equal(t, "example-version", values["version"])
					assert.Equal(t, "true", values["force"])
					assert.Equal(t, "flag", values["env_vars.EXAMPLE"])
					assert.Equal(t, "file", values["env_vars.FILE_ONLY"])
					if tt.github {
						assert.Equal(t, "application/json", contentTypes["source"])
						assert.JSONEq(t, `{"type":"github","url":"https://github.com/example/app","ref":"main","entrypoint":"app.py","path":"apps/smoke","auth":{"method":"github_token","token":"example-token"}}`, values["source"])
						assert.NotContains(t, values, "file")
						assert.NotContains(t, values, "entrypoint_rel_path")
					} else {
						assert.Equal(t, "app.py", values["entrypoint_rel_path"])
						assert.Contains(t, values["file"], "PK\x03\x04")
						assert.NotContains(t, values, "source")
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, `{"id":"deployment_123"}`)
				case "/deployments/deployment_123/events":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"event\":\"deployment_state\",\"deployment\":{\"status\":\"running\"}}\n\n")
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)

			cmd := projectTestCommand(t, server.URL, "proj_123")
			addDeployFlags(cmd, "")
			envFile := filepath.Join(t.TempDir(), "test.env")
			require.NoError(t, os.WriteFile(envFile, []byte("EXAMPLE=file\nFILE_ONLY=file\n"), 0600))
			flags := []string{"--version", "example-version", "--force", "--env-file", envFile, "--env", "EXAMPLE=flag", "-o", "json"}
			if tt.policy != "" {
				flags = append(flags, "--runtime-policy", tt.policy)
			}
			require.NoError(t, cmd.ParseFlags(flags))
			require.NoError(t, rootCmd.PersistentPreRunE(cmd, nil))
			out := captureStdout(t, func() {
				if tt.github {
					cmd.Flags().String("url", "https://github.com/example/app", "")
					cmd.Flags().String("ref", "main", "")
					cmd.Flags().String("entrypoint", "app.py", "")
					cmd.Flags().String("path", "apps/smoke", "")
					cmd.Flags().String("github-token", "example-token", "")
					require.NoError(t, runDeployGithub(cmd, nil))
				} else {
					entrypoint := filepath.Join(t.TempDir(), "app.py")
					require.NoError(t, os.WriteFile(entrypoint, []byte("# fixture\n"), 0600))
					require.NoError(t, runDeploy(cmd, []string{entrypoint}))
				}
			})
			var event struct {
				Event      string `json:"event"`
				Deployment struct {
					Status string `json:"status"`
				} `json:"deployment"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &event))
			assert.Equal(t, "deployment_state", event.Event)
			assert.Equal(t, "running", event.Deployment.Status)
			assert.Equal(t, []string{"POST /deployments", "GET /deployments/deployment_123/events"}, paths)
		})
	}
}

func TestDeployPolicyFlagValidation(t *testing.T) {
	for _, cmd := range []*cobra.Command{deployCmd, deployGithubCmd} {
		for _, name := range []string{"version", "force", "env", "env-file", "output", "region", "runtime-policy"} {
			assert.NotNil(t, cmd.LocalNonPersistentFlags().Lookup(name), "%s %s", cmd.CommandPath(), name)
		}
	}
	for _, policy := range []string{"", "null", `{"statements":[]}`, `{"statements":[{"action":"invocations:write"}]}`} {
		cmd := &cobra.Command{Use: "deploy"}
		addDeployFlags(cmd, "")
		require.NoError(t, cmd.ParseFlags([]string{"--runtime-policy=" + policy}))
		_, err := deploymentParamsFromFlags(cmd)
		require.ErrorContains(t, err, "--runtime-policy")
	}
}
