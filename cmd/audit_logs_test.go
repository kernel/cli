package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type FakeAuditLogsService struct {
	ListAutoPagingFunc func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry]
	ExportChunkFunc    func(ctx context.Context, query kernel.AuditLogExportChunkParams, opts ...option.RequestOption) (*http.Response, error)
}

func (f *FakeAuditLogsService) ListAutoPaging(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
	if f.ListAutoPagingFunc != nil {
		return f.ListAutoPagingFunc(ctx, query, opts...)
	}
	return auditLogPager()
}

func (f *FakeAuditLogsService) ExportChunk(ctx context.Context, query kernel.AuditLogExportChunkParams, opts ...option.RequestOption) (*http.Response, error) {
	if f.ExportChunkFunc != nil {
		return f.ExportChunkFunc(ctx, query, opts...)
	}
	return nil, errors.New("ExportChunk not implemented")
}

func auditLogPager(entries ...kernel.AuditLogEntry) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
	page := &pagination.PageTokenPagination[kernel.AuditLogEntry]{Items: entries}
	page.SetPageConfig(nil, &http.Response{Header: http.Header{}})
	return pagination.NewPageTokenPaginationAutoPager(page, nil)
}

func auditLogEntryFromJSON(raw string) kernel.AuditLogEntry {
	var entry kernel.AuditLogEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		panic(err)
	}
	return entry
}

func sampleAuditLogEntry(method, path string) kernel.AuditLogEntry {
	return auditLogEntryFromJSON(`{"timestamp":"2026-07-01T12:00:00Z","method":"` + method + `","status":201,"path":"` + path + `","route":"/browsers","domain":"api.onkernel.com","email":"dev@example.com","user_id":"user_123","auth_strategy":"api_key","client_ip":"203.0.113.7","user_agent":"kernel-cli","duration_ms":42}`)
}

func TestAuditLogsSearchBuildsParamsAndPrintsTable(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), query.Start)
			assert.Equal(t, time.Date(2026, 7, 2, 15, 0, 0, 0, time.UTC), query.End)
			assert.Equal(t, "browsers", query.Search.Value)
			assert.Equal(t, "POST", query.Method.Value)
			assert.Equal(t, []string{"OPTIONS"}, query.ExcludeMethod)
			assert.Equal(t, "api", query.Service.Value)
			assert.Equal(t, "api_key", query.AuthStrategy.Value)
			assert.Equal(t, []string{"user_123", "user_456"}, query.SearchUserID)
			assert.Equal(t, int64(50), query.Limit.Value)
			return auditLogPager(sampleAuditLogEntry("POST", "/browsers"))
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{
		Start:          "2026-07-01",
		End:            "2026-07-02T15:00:00Z",
		Search:         "browsers",
		Method:         "POST",
		ExcludeMethods: []string{"OPTIONS"},
		Service:        "api",
		AuthStrategy:   "api_key",
		UserIDs:        []string{"user_123", "user_456"},
		Limit:          50,
	})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "/browsers")
	assert.Contains(t, out, "POST")
	assert.Contains(t, out, "201")
	assert.Contains(t, out, "dev@example.com")
	assert.Contains(t, out, "user_123")
	assert.Contains(t, out, "203.0.113.7")
}

func TestAuditLogsSearchShowsResourceChange(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			entry := auditLogEntryFromJSON(`{"timestamp":"2026-07-01T12:00:00Z","auth_strategy":"kernel_staff","email":"Kernel support","change":{"action":"update","resource_type":"destination","resource_id":"dest_123","old":{"status":"active"},"new":{"status":"paused"}}}`)
			return auditLogPager(entry, sampleAuditLogEntry("POST", "/browsers"))
		},
	}
	c := AuditLogsCmd{auditLogs: fake}
	require.NoError(t, c.Search(context.Background(), AuditLogsSearchInput{Limit: 100}))
	assert.Contains(t, buf.String(), "Change")
	assert.Contains(t, buf.String(), "update destination dest_123")
	assert.Contains(t, buf.String(), "Kernel support")
}

func TestFormatAuditLogUserDoesNotRepeatUserIDWhenEmailMissing(t *testing.T) {
	entry := sampleAuditLogEntry("POST", "/browsers")
	entry.Email = ""

	assert.Equal(t, "-", formatAuditLogUser(entry))
}

func TestAuditLogsSearchRejectsInvalidStart(t *testing.T) {
	c := AuditLogsCmd{auditLogs: &FakeAuditLogsService{}}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "yesterday", Limit: 100})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--start")
	assert.Contains(t, err.Error(), "invalid time")
}

func TestAuditLogsSearchRejectsStartAfterEnd(t *testing.T) {
	c := AuditLogsCmd{auditLogs: &FakeAuditLogsService{}}

	err := c.Search(context.Background(), AuditLogsSearchInput{
		Start: "2026-07-02",
		End:   "2026-07-01",
		Limit: 100,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--start must be before --end")
}

func TestAuditLogsSearchDefaultsWindowToLast24Hours(t *testing.T) {
	capturePtermOutput(t)
	var gotStart, gotEnd time.Time
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			gotStart = query.Start
			gotEnd = query.End
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Limit: 100})
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().UTC().Add(-24*time.Hour), gotStart, time.Minute)
	assert.WithinDuration(t, time.Now().UTC(), gotEnd, time.Minute)
}

func TestAuditLogsSearchDateOnlyEndIsExclusive(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC), query.Start)
			assert.Equal(t, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), query.End)
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "2026-06-30", End: "2026-07-01", Limit: 100})
	require.NoError(t, err)
}

func TestAuditLogsSearchNoTruncationNoticeWhenResultsEndAtLimit(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			return auditLogPager(sampleAuditLogEntry("POST", "/first"), sampleAuditLogEntry("POST", "/second"))
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "2026-07-01", Limit: 2})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "/second")
	assert.NotContains(t, out, "Showing first")
}

func TestAuditLogsSearchExcludesGetByDefault(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, []string{"GET"}, query.ExcludeMethod)
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Limit: 100})
	require.NoError(t, err)
}

func TestAuditLogExcludeMethodsDeduplicatesDefaultGetCaseInsensitively(t *testing.T) {
	methods, err := auditLogExcludeMethods("", []string{"get", "POST", "post", "PATCH"}, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"GET", "POST", "PATCH"}, methods)
}

func TestAuditLogExcludeMethodsLimitIncludesDefault(t *testing.T) {
	excluded := []string{"POST", "PATCH", "PUT", "HEAD", "DELETE", "OPTIONS", "CONNECT", "TRACE", "PROPFIND", "MOVE"}
	_, err := auditLogExcludeMethods("", excluded, false)
	require.ErrorContains(t, err, "at most 10 methods including the default GET exclusion")
	methods, err := auditLogExcludeMethods("", excluded, true)
	require.NoError(t, err)
	assert.Equal(t, excluded, methods)
}

func TestAuditLogsSearchIncludeGetDisablesDefaultExclusion(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Empty(t, query.ExcludeMethod)
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{IncludeGet: true, Limit: 100})
	require.NoError(t, err)
}

func TestAuditLogsSearchMethodDisablesDefaultExclusion(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, "GET", query.Method.Value)
			assert.Empty(t, query.ExcludeMethod)
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Method: "GET", Limit: 100})
	require.NoError(t, err)
}

func TestAuditLogsSearchExcludeMethodStacksWithDefaultGetExclusion(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, []string{"GET", "post", "OPTIONS"}, query.ExcludeMethod)
			values, err := query.URLQuery()
			require.NoError(t, err)
			assert.Equal(t, "GET,post,OPTIONS", values.Get("exclude_method"))
			return auditLogPager(sampleAuditLogEntry("DELETE", "/deleted"))
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{ExcludeMethods: []string{"post", "OPTIONS"}, Limit: 100})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "/deleted")
}

func TestAuditLogsSearchIncludeGetWithExcludeMethodSendsUserExclusion(t *testing.T) {
	capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, []string{"POST"}, query.ExcludeMethod)
			return auditLogPager()
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{IncludeGet: true, ExcludeMethods: []string{"POST"}, Limit: 100})
	require.NoError(t, err)
}

func TestAuditLogsSearchLimitTruncatesResults(t *testing.T) {
	buf := capturePtermOutput(t)
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			assert.Equal(t, int64(2), query.Limit.Value)
			return auditLogPager(
				sampleAuditLogEntry("POST", "/first"),
				sampleAuditLogEntry("POST", "/second"),
				sampleAuditLogEntry("POST", "/third"),
			)
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "2026-07-01", Limit: 2})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "/first")
	assert.Contains(t, out, "/second")
	assert.NotContains(t, out, "/third")
	assert.Contains(t, out, "Showing first 2 results")
}

func TestAuditLogsSearchPrintsEmptyMessage(t *testing.T) {
	buf := capturePtermOutput(t)
	c := AuditLogsCmd{auditLogs: &FakeAuditLogsService{}}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "2026-07-01", Limit: 100})
	require.NoError(t, err)
	assert.Contains(t, buf.String(), "No audit log entries found")
}

func TestAuditLogsSearchPropagatesAPIError(t *testing.T) {
	fake := &FakeAuditLogsService{
		ListAutoPagingFunc: func(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry] {
			return pagination.NewPageTokenPaginationAutoPager[kernel.AuditLogEntry](nil, errors.New("boom"))
		},
	}
	c := AuditLogsCmd{auditLogs: fake}

	err := c.Search(context.Background(), AuditLogsSearchInput{Start: "2026-07-01", Limit: 100})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}
