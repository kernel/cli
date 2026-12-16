package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageGetCommands(t *testing.T) {
	t.Setenv("KERNEL_FEDERATION_RULE_ID", "")
	for _, tt := range []struct {
		name, path, response string
		newCommand           func() *cobra.Command
		args, table          []string
	}{
		{
			name: "organization with no cap", path: "/org/usage", newCommand: newOrgUsageCommand, args: []string{"get"},
			response: `{
				"period":{"start":"2026-12-01T00:00:00Z","end":"2027-01-01T00:00:00Z"},"as_of":"2026-12-12T12:00:00Z",
				"gross_spend_usd":"62.34","net_spend_usd":"12.34","credits":{"allowance_usd":"100","used_usd":"50","remaining_usd":"50"},
				"meters":[{"meter":"browser_uptime","quantity":3600,"unit":"gb_seconds","spend_usd":"0.06"}],"spending_cap":null
			}`,
			table: []string{"Net Usage Spend (USD)", "12.34", "Active Credits Remaining (USD)", "Not configured", "browser_uptime", "gb_seconds", "2027-01-01T00:00:00Z"},
		},
		{
			name: "project with a cap", path: "/org/projects/project-name/usage", newCommand: newProjectsUsageCommand, args: []string{"get", "project-name"},
			response: `{
				"project_id":"project-1","period":{"start":"2026-12-01T00:00:00Z","end":"2027-01-01T00:00:00Z"},"as_of":"2026-12-12T12:00:00Z",
				"gross_spend_usd":"101.25","meters":[],"org_spending_cap_reached":true,
				"spending_cap":{"limit_usd":"100","used_usd":"101.25","percent_used":101.25,"reached":true,"reached_at":"2026-12-12T12:00:00Z"}
			}`,
			table: []string{"Project ID", "project-1", "Organization Spending Cap Reached", "101.25%", "Spending Cap Reached At"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, tt.path, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.response)
			}))
			t.Cleanup(srv.Close)
			client := kernel.NewClient(option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
			ctx := context.WithValue(context.Background(), util.KernelClientKey, client)
			cmd := tt.newCommand()
			cmd.SetArgs(append(tt.args, "--output=json"))
			var err error
			out := captureStdout(t, func() { err = cmd.ExecuteContext(ctx) })
			require.NoError(t, err)
			assert.JSONEq(t, tt.response, out)

			buf := capturePtermOutput(t)
			cmd = tt.newCommand()
			cmd.SetArgs(tt.args)
			require.NoError(t, cmd.ExecuteContext(ctx))
			for _, value := range tt.table {
				assert.Contains(t, buf.String(), value)
			}
			if tt.name == "organization with no cap" {
				assert.NotContains(t, buf.String(), "Spending Cap Reached")
			}
		})
	}
}
