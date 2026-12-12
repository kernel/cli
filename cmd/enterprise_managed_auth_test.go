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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseManagedAuthRequests(t *testing.T) {
	t.Setenv("KERNEL_FEDERATION_RULE_ID", "")
	const base = "/org/enterprise_managed_auth"
	const settings = `{"enabled":false,"available":true,"org_id":"org-1","updated_at":null}`
	const issuer = `{"id":"issuer-1","enabled":false,"problem":null,"security_version":3}`
	for _, tt := range []struct {
		name, method, path, body, response string
		args                               []string
	}{
		{"get settings", http.MethodGet, base, "", settings, []string{"get"}},
		{"disable settings", http.MethodPatch, base, `{"enabled":false}`, settings, []string{"update", "--enabled=false"}},
		{"create issuer", http.MethodPost, base + "/issuers", `{
			"name":"test-issuer","issuer_kind":"idp","issuer_url":"https://idp.example.com",
			"project_scope_mode":"per_user_project","jit_project_auto_create":true,"enabled":true,
			"member_policy_options":["project-read"],"admin_policy_options":["project-use"],
			"allowed_client_ids":["app-1","app-2"],"sso":{"sso_connection_id":"conn-1",
			"saml_nameid_format":"format","saml_name_qualifier":"provider","saml_sp_name_qualifier":"service"}
		}`, issuer, []string{
			"issuers", "create", "--name=test-issuer", "--issuer-kind=idp", "--issuer-url=https://idp.example.com",
			"--project-scope-mode=per_user_project", "--jit-project-auto-create", "--enabled=true",
			"--member-policy-options=project-read", "--admin-policy-options=project-use", "--allowed-client-ids=app-1,app-2",
			"--sso-connection-id=conn-1", "--saml-nameid-format=format", "--saml-name-qualifier=provider", "--saml-sp-name-qualifier=service",
		}},
		{"create issuer for one project", http.MethodPost, base + "/issuers", `{
			"name":"test-issuer","issuer_kind":"claude","issuer_url":"https://identity.anthropic.com/issuers/example",
			"project_scope_mode":"selected_project","selected_project_id":"project-1"
		}`, issuer, []string{
			"issuers", "create", "--name=test-issuer", "--issuer-kind=claude", "--issuer-url=https://identity.anthropic.com/issuers/example",
			"--project-scope-mode=selected_project", "--selected-project-id=project-1",
		}},
		{"get issuer", http.MethodGet, base + "/issuers/issuer-1", "", issuer, []string{"issuers", "get", "issuer-1"}},
		{"disable issuer only", http.MethodPatch, base + "/issuers/issuer-1", `{"expected_version":3,"enabled":false}`, issuer, []string{"issuers", "update", "issuer-1", "--expected-version=3", "--enabled=false"}},
		{"update issuer with clears", http.MethodPatch, base + "/issuers/issuer-1", `{
			"expected_version":3,"name":"renamed","jit_project_auto_create":false,"project_scope_mode":"all_projects",
			"selected_project_id":null,"admin_policy_options":null,"sso":null,"allowed_client_ids":[],"member_policy_options":[]
		}`, issuer, []string{
			"issuers", "update", "issuer-1", "--expected-version=3", "--name=renamed", "--jit-project-auto-create=false",
			"--project-scope-mode=all_projects", "--clear-selected-project-id", "--clear-admin-policy-options", "--clear-sso",
			"--allowed-client-ids=", "--member-policy-options=",
		}},
		{"delete issuer", http.MethodDelete, base + "/issuers/issuer-1", "", "", []string{"issuers", "delete", "issuer-1", "--yes"}},
		{"list connections", http.MethodGet, base + "/connections", "", `[{"sso_connection_id":"conn-1","sso_protocol":"saml","name":"Enterprise SSO"}]`, []string{"connections", "list"}},
		{"get permission catalog", http.MethodGet, base + "/permissions", "", `{"groups":[{"key":"resources","title":"Resources","options":[{"key":"project-read","default":true}]}]}`, []string{"permissions", "get"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, tt.method, r.Method)
				assert.Equal(t, tt.path, r.URL.Path)
				payload, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				if tt.body != "" {
					assert.JSONEq(t, tt.body, string(payload))
				} else {
					assert.Empty(t, payload)
				}
				if tt.response == "" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
				}
				_, _ = io.WriteString(w, tt.response)
			}))
			t.Cleanup(srv.Close)
			client := kernel.NewClient(option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
			ctx := context.WithValue(context.Background(), util.KernelClientKey, client)
			cmd := newEnterpriseManagedAuthCommand()
			if tt.response == "" {
				out := capturePtermOutput(t)
				cmd.SetArgs(tt.args)
				require.NoError(t, cmd.ExecuteContext(ctx))
				assert.Contains(t, out.String(), "Removed trusted issuer: issuer-1")
			} else {
				cmd.SetArgs(append(tt.args, "--output=json"))
				var err error
				out := captureStdout(t, func() { err = cmd.ExecuteContext(ctx) })
				require.NoError(t, err)
				assert.JSONEq(t, tt.response, out)
			}
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestEnterpriseManagedAuthIssuerPagination(t *testing.T) {
	t.Setenv("KERNEL_FEDERATION_RULE_ID", "")
	for _, tt := range []struct {
		name, limit, offset, body string
		flags                     []string
		jsonOutput                bool
		want                      string
	}{
		{"next page hint", "2", "2", `[{"id":"visible"},{"id":"extra-item"}]`, []string{"--page=3", "--per-page=1"}, false, "Page: 3 Per-page: 1 Items this page: 1 Has more: yes\nNext: kernel org enterprise-managed-auth issuers list --page 4 --per-page 1"},
		{"empty default page", "21", "0", `[]`, []string{"--page=0", "--per-page=-1"}, false, "Page: 1 Per-page: 20 Items this page: 0 Has more: no"},
		{"max page size leaves room for lookahead", "100", "0", `[{"id":"visible"}]`, []string{"--per-page=99", "--output=json"}, true, `{"items":[{"id":"visible"}],"page":1,"per_page":99,"has_more":false}`},
		{"JSON omits extra item and footer", "2", "0", `[{"id":"visible"},{"id":"extra-item"}]`, []string{"--per-page=1", "--output=json"}, true, `{"items":[{"id":"visible"}],"page":1,"per_page":1,"has_more":true}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/org/enterprise_managed_auth/issuers", r.URL.Path)
				assert.Equal(t, tt.limit, r.URL.Query().Get("limit"))
				assert.Equal(t, tt.offset, r.URL.Query().Get("offset"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(srv.Close)
			client := kernel.NewClient(option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
			ctx := context.WithValue(context.Background(), util.KernelClientKey, client)
			cmd := newEnterpriseManagedAuthCommand()
			cmd.SetArgs(append([]string{"issuers", "list"}, tt.flags...))
			if tt.jsonOutput {
				var err error
				out := captureStdout(t, func() { err = cmd.ExecuteContext(ctx) })
				require.NoError(t, err)
				assert.JSONEq(t, tt.want, out)
			} else {
				out := capturePtermOutput(t)
				require.NoError(t, cmd.ExecuteContext(ctx))
				assert.Contains(t, out.String(), tt.want)
				assert.NotContains(t, out.String(), "extra-item")
				if tt.body == `[]` {
					assert.NotContains(t, out.String(), "Next:")
				}
			}
		})
	}
}

func TestEnterpriseManagedAuthIssuerTable(t *testing.T) {
	var issuer kernel.EnterpriseManagedAuthIssuer
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"issuer-1","security_version":3,"admin_policy_options":null,"sso_index_started":false,
		"sso":{"sso_connection_id":"conn-1","sso_protocol":"saml","saml_issuer":"saml-example",
			"saml_nameid_format":"persistent-format","saml_name_qualifier":"provider","saml_sp_name_qualifier":"service"}
	}`), &issuer))
	buf := capturePtermOutput(t)
	require.NoError(t, printEnterpriseManagedAuthIssuer(&issuer, "", nil))
	for _, want := range []string{"Security Version", "Same as members", "SSO Index Started", "false", "conn-1", "saml-example", "persistent-format", "provider", "service"} {
		assert.Contains(t, buf.String(), want)
	}
	assert.NotContains(t, buf.String(), "OIDC Issuer")
}

func TestEnterpriseManagedAuthRequiresExplicitSettings(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"update"}, `required flag(s) "enabled" not set`},
		{[]string{"issuers", "update", "issuer-1", "--enabled=false"}, `required flag(s) "expected-version" not set`},
		{[]string{"issuers", "update", "issuer-1", "--expected-version=1", "--clear-sso", "--sso-connection-id=conn-1"}, "none of the others can be"},
		{[]string{"issuers", "create", "--name=test", "--issuer-kind=claude", "--issuer-url=https://identity.anthropic.com/issuers/example", "--project-scope-mode=selected_project"}, "provide --selected-project-id"},
		{[]string{"issuers", "create", "--name=test", "--issuer-kind=idp", "--issuer-url=https://idp.example.com", "--project-scope-mode=all_projects"}, "provide --allowed-client-ids"},
		{[]string{"issuers", "list", "--per-page=100"}, "must be at most 99"},
	} {
		cmd := newEnterpriseManagedAuthCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(tt.args)
		require.ErrorContains(t, cmd.Execute(), tt.want)
	}
}
