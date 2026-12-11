package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var reportQueryRequiredArgs = []string{
	"--type", "task.result", "--group-by", "data.result", "--aggregate", "count",
	"--occurred-after", "2026-09-01T00:00:00Z", "--occurred-before", "2026-09-02T00:00:00Z",
}

func TestReportsQueryRequestAndOutput(t *testing.T) {
	const requiredBody = `{"type":"task.result","group_by":["data.result"],"aggregate":{"operation":"count"},
		"occurred_after":"2026-09-01T00:00:00Z","occurred_before":"2026-09-02T00:00:00Z"}`
	const groups = `{"groups":[{"key":{"data.result":"completed"},"value":3},{"key":{"data.result":null},"value":2}]}`
	for _, tc := range []struct {
		name, request, response string
		flags, wantTable        []string
		json                    bool
	}{
		{
			name: "required flags only", request: requiredBody, response: groups,
			wantTable: []string{"data.result", "Value", `"completed"`, "3", "null"},
		},
		{
			name: "large and small values stay in decimal", request: requiredBody,
			response:  `{"groups":[{"key":{"data.result":"completed"},"value":1234567},{"key":{"data.result":"failed"},"value":0.00001}]}`,
			wantTable: []string{"1234567", "0.00001"},
		},
		{
			name: "no matches", request: requiredBody, response: `{"groups":[]}`,
			wantTable: []string{"No matching reports found"},
		},
		{
			name: "all flags and JSON output",
			flags: []string{
				"--group-by", "data.region,data.complete", "--aggregate", "sum", "--aggregate-field", "data.amount",
				"--schema-version", "2", "--limit", "25",
				"--filters", `{"data.site":"example.com","data.amount":0,"data.complete":false}`,
				"--task-started-after", "2026-08-31T00:00:00Z", "--task-started-before", "2026-09-02T00:00:00Z",
				"--task-browser-id", "browser-1", "--task-browser-id", "browser-2",
				"--task-metadata", "team=test", "--task-metadata", "note=one,two=three",
				"--output", "json",
			},
			request: `{
				"type":"task.result", "group_by":["data.result","data.region","data.complete"],
				"aggregate":{"operation":"sum","field":"data.amount"}, "schema_version":2, "limit":25,
				"occurred_after":"2026-09-01T00:00:00Z", "occurred_before":"2026-09-02T00:00:00Z",
				"filters":{"data.site":"example.com","data.amount":0,"data.complete":false},
				"task_filter":{"started_after":"2026-08-31T00:00:00Z","started_before":"2026-09-02T00:00:00Z",
					"browser_ids":["browser-1","browser-2"],"metadata":{"team":"test","note":"one,two=three"}}
			}`,
			response: `{"groups":[{"key":{"data.result":"completed","data.region":null,"data.complete":false},"value":3.5}]}`,
			json:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/reports/query", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tc.request, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
			ctx := context.WithValue(context.Background(), util.KernelClientKey, client)
			cmd := newReportsQueryCmd()
			cmd.SetArgs(append(slices.Clone(reportQueryRequiredArgs), tc.flags...))
			buf := capturePtermOutput(t)
			out := captureStdout(t, func() { require.NoError(t, cmd.ExecuteContext(ctx)) })
			if tc.json {
				assert.JSONEq(t, tc.response, out)
				assert.Empty(t, buf.String())
			} else {
				for _, expected := range tc.wantTable {
					assert.Contains(t, buf.String(), expected)
				}
			}
		})
	}
}

func TestReportsQueryRejectsInvalidFlags(t *testing.T) {
	for _, tc := range []struct {
		flag, value, want string
	}{
		{"group-by", "data.second,data.third,data.fourth", "--group-by requires 1–3"},
		{"aggregate", "total", "--aggregate must be"},
		{"occurred-before", "yesterday", "--occurred-before must be an RFC3339 date-time"},
		{"task-started-after", "yesterday", "--task-started-after must be an RFC3339 date-time"},
		{"limit", "0", "--limit must be between 1 and 1000"},
		{"schema-version", "0", "--schema-version must be at least 1"},
		{"filters", `[]`, "--filters must be a JSON object"},
		{"filters", `{"data.result":null}`, `--filters value for "data.result" must be`},
		{"filters", `{"data.result":[1]}`, `--filters value for "data.result" must be`},
		{"task-metadata", "no-value", "expected KEY=value"},
	} {
		t.Run(tc.flag+"="+tc.value, func(t *testing.T) {
			cmd := newReportsQueryCmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append(slices.Clone(reportQueryRequiredArgs), "--"+tc.flag, tc.value))
			require.ErrorContains(t, cmd.Execute(), tc.want)
		})
	}
}
