package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStandbyIdleTimeoutFlag(t *testing.T) {
	for _, command := range []struct {
		name, method, path string
		cmd                *cobra.Command
		args               []string
	}{
		{"browsers create", http.MethodPost, "/browsers", browsersCreateCmd, nil},
		{"browsers update", http.MethodPatch, "/browsers/sess-1", browsersUpdateCmd, []string{"sess-1"}},
		{"browser-pools create", http.MethodPost, "/browser_pools", browserPoolsCreateCmd, nil},
		{"browser-pools update", http.MethodPatch, "/browser_pools/pool-1", browserPoolsUpdateCmd, []string{"pool-1"}},
	} {
		t.Run(command.name, func(t *testing.T) {
			type testCase struct {
				name, value, wantErr string
				extraFlags           []string
			}
			tests := []testCase{
				{name: "omitted", extraFlags: []string{"--name=renamed"}},
				{name: "minimum", value: "10"},
				{name: "maximum", value: "300"},
				{name: "below minimum", value: "9", wantErr: "must be between 10 and 300 seconds"},
				{name: "above maximum", value: "301", wantErr: "must be between 10 and 300 seconds"},
			}
			if command.cmd == browsersCreateCmd {
				tests = append(tests,
					testCase{"pool by ID", "30", "with --pool-id or --pool-name", []string{"--pool-id=pool-1", "--yes"}},
					testCase{"pool by name", "30", "with --pool-id or --pool-name", []string{"--pool-name=example"}},
				)
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					setupStdoutCapture(t)
					var calls atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						assert.Equal(t, command.method, r.Method)
						assert.Equal(t, command.path, r.URL.Path)
						var body map[string]json.RawMessage
						assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
						assert.Equal(t, tt.value, string(body["standby_idle_timeout_seconds"]))
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, `{"session_id":"sess-1","id":"pool-1"}`)
					}))
					t.Cleanup(server.Close)
					client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
					cmd := &cobra.Command{Use: command.cmd.Use}
					cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
					const flag = "standby-idle-timeout-seconds"
					def, err := command.cmd.Flags().GetInt64(flag)
					require.NoError(t, err)
					cmd.Flags().Int64(flag, def, "")
					cmd.Flags().Int64("size", 1, "")
					cmd.Flags().String("name", "", "")
					cmd.Flags().String("pool-id", "", "")
					cmd.Flags().String("pool-name", "", "")
					cmd.Flags().Bool("yes", false, "")
					flags := tt.extraFlags
					if tt.value != "" {
						flags = append(flags, "--"+flag+"="+tt.value)
					}
					require.NoError(t, cmd.ParseFlags(flags))

					err = command.cmd.RunE(cmd, command.args)
					if tt.wantErr != "" {
						require.ErrorContains(t, err, tt.wantErr)
						assert.Zero(t, calls.Load())
						return
					}
					require.NoError(t, err)
					assert.EqualValues(t, 1, calls.Load())
				})
			}
		})
	}
}
