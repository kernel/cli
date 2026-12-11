package cmd

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/respjson"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type FakeProjectsService struct {
	ListFunc   func(ctx context.Context, query kernel.ProjectListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.Project], error)
	NewFunc    func(ctx context.Context, body kernel.ProjectNewParams, opts ...option.RequestOption) (*kernel.Project, error)
	GetFunc    func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.Project, error)
	UpdateFunc func(ctx context.Context, id string, body kernel.ProjectUpdateParams, opts ...option.RequestOption) (*kernel.Project, error)
	DeleteFunc func(ctx context.Context, id string, opts ...option.RequestOption) error
}

func (f *FakeProjectsService) Update(ctx context.Context, id string, body kernel.ProjectUpdateParams, opts ...option.RequestOption) (*kernel.Project, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	return &kernel.Project{ID: id}, nil
}

func (f *FakeProjectsService) List(ctx context.Context, query kernel.ProjectListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.Project], error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, query, opts...)
	}
	return &pagination.OffsetPagination[kernel.Project]{Items: []kernel.Project{}}, nil
}

func (f *FakeProjectsService) New(ctx context.Context, body kernel.ProjectNewParams, opts ...option.RequestOption) (*kernel.Project, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, body, opts...)
	}
	return &kernel.Project{ID: "proj_default", Name: body.CreateProjectRequest.Name}, nil
}

func (f *FakeProjectsService) Get(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.Project, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, opts...)
	}
	return &kernel.Project{ID: id, Name: "default"}, nil
}

func (f *FakeProjectsService) Delete(ctx context.Context, id string, opts ...option.RequestOption) error {
	if f.DeleteFunc != nil {
		return f.DeleteFunc(ctx, id, opts...)
	}
	return nil
}

type FakeProjectLimitsService struct {
	GetFunc    func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ProjectLimits, error)
	UpdateFunc func(ctx context.Context, id string, body kernel.ProjectLimitUpdateParams, opts ...option.RequestOption) (*kernel.ProjectLimits, error)
}

func (f *FakeProjectLimitsService) Get(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, opts...)
	}
	return &kernel.ProjectLimits{}, nil
}

func (f *FakeProjectLimitsService) Update(ctx context.Context, id string, body kernel.ProjectLimitUpdateParams, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	return &kernel.ProjectLimits{}, nil
}

func TestProjectsList_UsesSDKResponsePaginationMetadata(t *testing.T) {
	const responseBody = `[
		{"id":"project-alpha","name":"alpha","status":"active","created_at":"2026-08-08T12:00:00Z","updated_at":"2026-08-08T12:00:00Z"},
		{"id":"project-beta","name":"beta","status":"archived","created_at":"2026-08-08T12:01:00Z","updated_at":"2026-08-08T12:01:00Z"}
	]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/org/projects", r.URL.Path)
		assert.Equal(t, "2", r.URL.Query().Get("limit"))
		assert.Equal(t, "20", r.URL.Query().Get("offset"))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Has-More", "true")
		w.Header().Set("X-Next-Offset", "22")
		_, _ = w.Write([]byte(responseBody))
	}))
	defer server.Close()

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	c := ProjectsCmd{projects: &client.Projects, limits: &client.Projects.Limits}

	buf := capturePtermOutput(t)
	err := c.List(context.Background(), ProjectsListInput{Limit: 2, Offset: 20})
	require.NoError(t, err)
	out := pterm.RemoveColorFromString(buf.String())
	assert.Contains(t, out, "idx")
	assert.Regexp(t, `(?m)^project-alpha\s+\| alpha\s+\| active\s+\| [^|]+\| 20\s*$`, out)
	assert.Regexp(t, `(?m)^project-beta\s+\| beta\s+\| archived\s+\| [^|]+\| 21\s*$`, out)
	assert.Contains(t, out, "kernel projects list --limit 2 --offset 22")

	jsonOutput := captureStdout(t, func() {
		err = c.List(context.Background(), ProjectsListInput{Limit: 2, Offset: 20, Output: "json"})
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"projects":`+responseBody+`,"next_offset":22}`, jsonOutput)
}

func TestProjectsList_SendsNameAndQueryFilters(t *testing.T) {
	const responseBody = `[
		{"id":"project-alpha","name":"alpha","status":"active","created_at":"2026-08-08T12:00:00Z","updated_at":"2026-08-08T12:00:00Z"}
	]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/org/projects", r.URL.Path)
		assert.Equal(t, "alpha", r.URL.Query().Get("name"))
		assert.Equal(t, "alph", r.URL.Query().Get("query"))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Has-More", "true")
		w.Header().Set("X-Next-Offset", "1")
		_, _ = w.Write([]byte(responseBody))
	}))
	defer server.Close()

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	c := ProjectsCmd{projects: &client.Projects, limits: &client.Projects.Limits}

	buf := capturePtermOutput(t)
	err := c.List(context.Background(), ProjectsListInput{Limit: 1, Name: "alpha", Query: "alph"})
	require.NoError(t, err)
	out := pterm.RemoveColorFromString(buf.String())
	// The continuation hint preserves the filter flags.
	assert.Contains(t, out, `kernel projects list --limit 1 --offset 1 --name "alpha" --query "alph"`)
}

func TestProjectsList_OmitsEmptyFilters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.False(t, r.URL.Query().Has("name"))
		assert.False(t, r.URL.Query().Has("query"))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Has-More", "false")
		w.Header().Set("X-Next-Offset", "0")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	c := ProjectsCmd{projects: &client.Projects, limits: &client.Projects.Limits}

	capturePtermOutput(t)
	require.NoError(t, c.List(context.Background(), ProjectsListInput{Limit: 10}))
}

func TestProjectsList_RejectsInvalidPagination(t *testing.T) {
	fakeProjects := &FakeProjectsService{
		ListFunc: func(ctx context.Context, query kernel.ProjectListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.Project], error) {
			t.Fatal("List should not be called")
			return nil, nil
		},
	}
	c := ProjectsCmd{projects: fakeProjects, limits: &FakeProjectLimitsService{}}

	for _, in := range []ProjectsListInput{
		{Limit: 0},
		{Limit: 101},
		{Limit: 100, Offset: -1},
		{Limit: 100, Output: "yaml"},
	} {
		assert.Error(t, c.List(context.Background(), in))
	}
}

func TestMarshalProjectsListJSON_EmptyPage(t *testing.T) {
	data, err := marshalProjectsListJSON(nil, 0)
	require.NoError(t, err)
	assert.JSONEq(t, `{"projects":[]}`, string(data))
}

func TestProjectsLimitsGet_DefaultOutput(t *testing.T) {
	buf := capturePtermOutput(t)
	limits := &kernel.ProjectLimits{
		ConcurrentSessionsUsed:     4,
		MaxConcurrentSessions:      10,
		MaxConcurrentInvocations:   5,
		MaxBrowserCreatesPerMinute: 60,
	}
	limits.JSON.MaxBrowserCreatesPerMinute = respjson.NewField("60")
	limits.JSON.ConcurrentSessionsUsed = respjson.NewField("4")
	limits.JSON.MaxConcurrentSessions = respjson.NewField("10")
	limits.JSON.MaxConcurrentInvocations = respjson.NewField("5")

	fakeProjects := &FakeProjectsService{}
	fakeLimits := &FakeProjectLimitsService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
			return limits, nil
		},
	}
	c := ProjectsCmd{projects: fakeProjects, limits: fakeLimits}

	err := c.LimitsGet(context.Background(), ProjectsLimitsGetInput{
		Identifier: "a12345678901234567890123",
	})
	assert.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "Max Concurrent Sessions")
	assert.Contains(t, out, "10")
	assert.Contains(t, out, "unlimited")
	assert.Regexp(t, `Concurrent Sessions Used\s+\|\s+4\b`, pterm.RemoveColorFromString(out))
	assert.Regexp(t, `Max Browser Creates Per Minute\s+\|\s+60\b`, pterm.RemoveColorFromString(out))
}

func TestRenderProjectLimits_UsagePresence(t *testing.T) {
	buf := capturePtermOutput(t)
	limits := &kernel.ProjectLimits{}
	renderProjectLimits(limits)
	assert.NotContains(t, buf.String(), "Concurrent Sessions Used")

	buf.Reset()
	limits.JSON.ConcurrentSessionsUsed = respjson.NewField("0")
	renderProjectLimits(limits)
	assert.Regexp(t, `Concurrent Sessions Used\s+\|\s+0\b`, pterm.RemoveColorFromString(buf.String()))
}

func TestProjectsLimitsGet_InvalidOutput(t *testing.T) {
	c := ProjectsCmd{projects: &FakeProjectsService{}, limits: &FakeProjectLimitsService{}}
	err := c.LimitsGet(context.Background(), ProjectsLimitsGetInput{
		Identifier: "a12345678901234567890123",
		Output:     "yaml",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --output value")
}

func TestProjectsLimitsSet_InvalidOutput(t *testing.T) {
	c := ProjectsCmd{
		projects: &FakeProjectsService{},
		limits: &FakeProjectLimitsService{
			UpdateFunc: func(ctx context.Context, id string, body kernel.ProjectLimitUpdateParams, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
				t.Fatal("Update should not be called")
				return nil, nil
			},
		},
	}
	err := c.LimitsSet(context.Background(), ProjectsLimitsSetInput{
		Identifier: "a12345678901234567890123",
		Output:     "yaml",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --output value")
}

func TestProjectsLimitsSet_RejectsNegativeValues(t *testing.T) {
	c := ProjectsCmd{projects: &FakeProjectsService{}, limits: &FakeProjectLimitsService{}}
	err := c.LimitsSet(context.Background(), ProjectsLimitsSetInput{
		Identifier: "a12345678901234567890123",
		MaxConcurrentSessions: Int64Flag{
			Set:   true,
			Value: -1,
		},
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "--max-concurrent-sessions must be non-negative")
}

func TestProjectsLimitsSet_Success(t *testing.T) {
	buf := capturePtermOutput(t)
	fakeProjects := &FakeProjectsService{}
	fakeLimits := &FakeProjectLimitsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.ProjectLimitUpdateParams, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
			assert.Equal(t, "a12345678901234567890123", id)
			assert.True(t, body.UpdateProjectLimitsRequest.MaxConcurrentSessions.Valid())
			assert.Equal(t, int64(7), body.UpdateProjectLimitsRequest.MaxConcurrentSessions.Value)

			updated := &kernel.ProjectLimits{MaxConcurrentSessions: 7}
			updated.JSON.MaxConcurrentSessions = respjson.NewField("7")
			return updated, nil
		},
	}
	c := ProjectsCmd{projects: fakeProjects, limits: fakeLimits}

	err := c.LimitsSet(context.Background(), ProjectsLimitsSetInput{
		Identifier: "a12345678901234567890123",
		MaxConcurrentSessions: Int64Flag{
			Set:   true,
			Value: 7,
		},
	})
	assert.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "Project limits updated")
	assert.Contains(t, out, "7")
}

func TestProjectsLimitsSet_BrowserCreationRate(t *testing.T) {
	for _, cmd := range []*cobra.Command{projectsLimitsSetCmd, projectsSetLimitsCompatCmd} {
		require.NotNil(t, cmd.Flags().Lookup("max-browser-creates-per-minute"))
	}
	for _, tc := range []struct {
		name, body, wantErr string
		args                []string
	}{
		{name: "set cap", body: `{"max_browser_creates_per_minute":60}`, args: []string{"--max-browser-creates-per-minute=60"}},
		{name: "remove cap", body: `{"max_browser_creates_per_minute":0}`, args: []string{"--max-browser-creates-per-minute=0"}},
		{name: "omit cap", body: `{"max_pooled_sessions":2}`, args: []string{"--max-pooled-sessions=2"}},
		{name: "invalid cap", wantErr: "--max-browser-creates-per-minute must be non-negative", args: []string{"--max-browser-creates-per-minute=-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capturePtermOutput(t)
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, http.MethodPatch, r.Method)
				assert.Equal(t, "/org/projects/test-project/limits", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tc.body, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"max_browser_creates_per_minute":null}`)
			}))
			t.Cleanup(srv.Close)
			client := kernel.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test"))
			cmd := &cobra.Command{Use: "set"}
			cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
			addProjectsLimitsSetFlags(cmd)
			require.NoError(t, cmd.ParseFlags(tc.args))
			err := runProjectsLimitsSet(cmd, []string{"test-project"})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Zero(t, calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
		})
	}
}

// The API resolves project path parameters by ID or by name, so every project
// subcommand must forward the identifier verbatim instead of listing projects
// to translate a name into an ID first.
func TestProjectsSubcommands_PassIdentifierThroughWithoutListing(t *testing.T) {
	capturePtermOutput(t)

	listCalls := 0
	var getID, updateID, deleteID, limitsGetID, limitsSetID string
	fakeProjects := &FakeProjectsService{
		ListFunc: func(ctx context.Context, query kernel.ProjectListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.Project], error) {
			listCalls++
			return nil, errors.New("project subcommands must not resolve names client-side")
		},
		GetFunc: func(ctx context.Context, idOrName string, opts ...option.RequestOption) (*kernel.Project, error) {
			getID = idOrName
			return &kernel.Project{ID: "proj_target", Name: idOrName, Status: kernel.ProjectStatusActive}, nil
		},
		UpdateFunc: func(ctx context.Context, idOrName string, body kernel.ProjectUpdateParams, opts ...option.RequestOption) (*kernel.Project, error) {
			updateID = idOrName
			return &kernel.Project{ID: "proj_target", Name: idOrName, Status: kernel.ProjectStatusArchived}, nil
		},
		DeleteFunc: func(ctx context.Context, idOrName string, opts ...option.RequestOption) error {
			deleteID = idOrName
			return nil
		},
	}
	fakeLimits := &FakeProjectLimitsService{
		GetFunc: func(ctx context.Context, idOrName string, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
			limitsGetID = idOrName
			return &kernel.ProjectLimits{}, nil
		},
		UpdateFunc: func(ctx context.Context, idOrName string, body kernel.ProjectLimitUpdateParams, opts ...option.RequestOption) (*kernel.ProjectLimits, error) {
			limitsSetID = idOrName
			return &kernel.ProjectLimits{}, nil
		},
	}

	c := ProjectsCmd{projects: fakeProjects, limits: fakeLimits}
	const name = "my-project"

	assert.NoError(t, c.Get(context.Background(), ProjectsGetInput{Identifier: name}))
	assert.NoError(t, c.Update(context.Background(), ProjectsUpdateInput{Identifier: name, Status: "archived"}))
	assert.NoError(t, c.Delete(context.Background(), ProjectsDeleteInput{Identifier: name}))
	assert.NoError(t, c.LimitsGet(context.Background(), ProjectsLimitsGetInput{Identifier: name}))
	assert.NoError(t, c.LimitsSet(context.Background(), ProjectsLimitsSetInput{
		Identifier:            name,
		MaxConcurrentSessions: Int64Flag{Set: true, Value: 5},
	}))

	assert.Equal(t, 0, listCalls)
	assert.Equal(t, name, getID)
	assert.Equal(t, name, updateID)
	assert.Equal(t, name, deleteID)
	assert.Equal(t, name, limitsGetID)
	assert.Equal(t, name, limitsSetID)
}

func TestProjectsUpdate_RenamesByID(t *testing.T) {
	buf := capturePtermOutput(t)
	var capturedID string
	var capturedBody kernel.ProjectUpdateParams
	fakeProjects := &FakeProjectsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.ProjectUpdateParams, opts ...option.RequestOption) (*kernel.Project, error) {
			capturedID = id
			capturedBody = body
			return &kernel.Project{ID: id, Name: "renamed", Status: kernel.ProjectStatusActive}, nil
		},
	}
	c := ProjectsCmd{projects: fakeProjects, limits: &FakeProjectLimitsService{}}
	err := c.Update(context.Background(), ProjectsUpdateInput{
		Identifier: "cm5xk8n2p0000abcdefghijk",
		Name:       "renamed",
		NameSet:    true,
	})
	assert.NoError(t, err)
	assert.Equal(t, "cm5xk8n2p0000abcdefghijk", capturedID)
	assert.True(t, capturedBody.UpdateProjectRequest.Name.Valid())
	assert.Equal(t, "renamed", capturedBody.UpdateProjectRequest.Name.Value)
	assert.Contains(t, buf.String(), "Updated project: renamed")
}

func TestProjectsUpdate_SetsStatus(t *testing.T) {
	capturePtermOutput(t)
	var capturedBody kernel.ProjectUpdateParams
	fakeProjects := &FakeProjectsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.ProjectUpdateParams, opts ...option.RequestOption) (*kernel.Project, error) {
			capturedBody = body
			return &kernel.Project{ID: id, Status: kernel.ProjectStatusArchived}, nil
		},
	}
	c := ProjectsCmd{projects: fakeProjects, limits: &FakeProjectLimitsService{}}
	err := c.Update(context.Background(), ProjectsUpdateInput{
		Identifier: "cm5xk8n2p0000abcdefghijk",
		Status:     "archived",
	})
	assert.NoError(t, err)
	assert.Equal(t, kernel.UpdateProjectRequestStatusArchived, capturedBody.UpdateProjectRequest.Status)
	assert.False(t, capturedBody.UpdateProjectRequest.Name.Valid())
}

func TestProjectsUpdate_RejectsUnknownStatus(t *testing.T) {
	c := ProjectsCmd{projects: &FakeProjectsService{}, limits: &FakeProjectLimitsService{}}
	err := c.Update(context.Background(), ProjectsUpdateInput{Identifier: "p1", Status: "deleted"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --status")
}

func TestProjectsUpdate_RequiresAtLeastOneField(t *testing.T) {
	c := ProjectsCmd{projects: &FakeProjectsService{}, limits: &FakeProjectLimitsService{}}
	err := c.Update(context.Background(), ProjectsUpdateInput{Identifier: "p1"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of --name or --status")
}
