package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/ssestream"
	"github.com/kernel/kernel-go-sdk/shared"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outBuf captures pterm output during tests.
var outBuf bytes.Buffer

// setupStdoutCapture sets pterm's default output to an in-memory buffer.
func setupStdoutCapture(t *testing.T) {
	outBuf.Reset()
	pterm.SetDefaultOutput(&outBuf)
	// Prefix printers capture writer at init; set explicitly
	pterm.Info.Writer = &outBuf
	pterm.Error.Writer = &outBuf
	pterm.Success.Writer = &outBuf
	pterm.Warning.Writer = &outBuf
	pterm.Debug.Writer = &outBuf
	pterm.Fatal.Writer = &outBuf
	// Ensure tables render to our buffer
	pterm.DefaultTable = *pterm.DefaultTable.WithWriter(&outBuf)
	// Restore after test completes
	t.Cleanup(func() {
		pterm.SetDefaultOutput(os.Stdout)
		pterm.Info.Writer = os.Stdout
		pterm.Error.Writer = os.Stdout
		pterm.Success.Writer = os.Stdout
		pterm.Warning.Writer = os.Stdout
		pterm.Debug.Writer = os.Stdout
		pterm.Fatal.Writer = os.Stdout
		pterm.DefaultTable = *pterm.DefaultTable.WithWriter(os.Stdout)
		outBuf.Reset()
	})
}

// FakeBrowsersService is a configurable fake implementing BrowsersService.
type FakeBrowsersService struct {
	GetFunc            func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error)
	ListFunc           func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error)
	NewFunc            func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error)
	UpdateFunc         func(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error)
	DeleteByIDFunc     func(ctx context.Context, id string, opts ...option.RequestOption) error
	CurlFunc           func(ctx context.Context, id string, body kernel.BrowserCurlParams, opts ...option.RequestOption) (*kernel.BrowserCurlResponse, error)
	HTTPClientFunc     func(id string, opts ...option.RequestOption) (*http.Client, error)
	LoadExtensionsFunc func(ctx context.Context, id string, body kernel.BrowserLoadExtensionsParams, opts ...option.RequestOption) error
	ReplFunc           func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error)
	SaveProfileFunc    func(ctx context.Context, id string, body kernel.BrowserSaveProfileParams, opts ...option.RequestOption) (*kernel.Profile, error)
}

func (f *FakeBrowsersService) Get(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, query, opts...)
	}
	return nil, errors.New("not found")
}

func (f *FakeBrowsersService) List(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, query, opts...)
	}
	return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: []kernel.BrowserListResponse{}}, nil
}

func (f *FakeBrowsersService) New(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, body, opts...)
	}
	return &kernel.BrowserNewResponse{}, nil
}

func (f *FakeBrowsersService) Update(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserUpdateResponse{}, nil
}

func (f *FakeBrowsersService) DeleteByID(ctx context.Context, id string, opts ...option.RequestOption) error {
	if f.DeleteByIDFunc != nil {
		return f.DeleteByIDFunc(ctx, id, opts...)
	}
	return nil
}

func (f *FakeBrowsersService) Curl(ctx context.Context, id string, body kernel.BrowserCurlParams, opts ...option.RequestOption) (*kernel.BrowserCurlResponse, error) {
	if f.CurlFunc != nil {
		return f.CurlFunc(ctx, id, body, opts...)
	}
	return nil, errors.New("unexpected encoded curl request")
}

func (f *FakeBrowsersService) HTTPClient(id string, opts ...option.RequestOption) (*http.Client, error) {
	if f.HTTPClientFunc != nil {
		return f.HTTPClientFunc(id, opts...)
	}
	return http.DefaultClient, nil
}

func (f *FakeBrowsersService) LoadExtensions(ctx context.Context, id string, body kernel.BrowserLoadExtensionsParams, opts ...option.RequestOption) error {
	if f.LoadExtensionsFunc != nil {
		return f.LoadExtensionsFunc(ctx, id, body, opts...)
	}
	return nil
}

func (f *FakeBrowsersService) Repl(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
	if f.ReplFunc != nil {
		return f.ReplFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserReplResult{}, nil
}

func (f *FakeBrowsersService) SaveProfile(ctx context.Context, id string, body kernel.BrowserSaveProfileParams, opts ...option.RequestOption) (*kernel.Profile, error) {
	if f.SaveProfileFunc != nil {
		return f.SaveProfileFunc(ctx, id, body, opts...)
	}
	return &kernel.Profile{}, nil
}

type FakeBrowserLiveViewService struct {
	NewFunc func(ctx context.Context, id string, body kernel.BrowserLiveViewNewParams, opts ...option.RequestOption) (*kernel.BrowserLiveView, error)
}

func (f *FakeBrowserLiveViewService) New(ctx context.Context, id string, body kernel.BrowserLiveViewNewParams, opts ...option.RequestOption) (*kernel.BrowserLiveView, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserLiveView{}, nil
}

func TestBrowsersSaveProfile(t *testing.T) {
	created := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		input    BrowsersSaveProfileInput
		expected string
	}{
		{name: "existing id", input: BrowsersSaveProfileInput{Identifier: "browser-1", ProfileID: "profile-1", Output: "json"}, expected: `{"id":"profile-1"}`},
		{name: "new name", input: BrowsersSaveProfileInput{Identifier: "browser-1", ProfileName: "checkout", Output: "json"}, expected: `{"name":"checkout"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fake := &FakeBrowsersService{SaveProfileFunc: func(ctx context.Context, id string, body kernel.BrowserSaveProfileParams, opts ...option.RequestOption) (*kernel.Profile, error) {
				calls++
				assert.Equal(t, "browser-1", id)
				assert.Len(t, opts, 2, "save-profile disables retries and captures the response")
				raw, err := json.Marshal(body)
				require.NoError(t, err)
				assert.JSONEq(t, tc.expected, string(raw))
				var profile kernel.Profile
				require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"id":"profile-1","name":"checkout","created_at":%q,"updated_at":%q,"last_used_at":%q}`, created.Format(time.RFC3339), created.Format(time.RFC3339), created.Format(time.RFC3339))), &profile))
				return &profile, nil
			}}
			out := captureStdout(t, func() {
				require.NoError(t, (BrowsersCmd{browsers: fake}).SaveProfile(context.Background(), tc.input))
			})
			assert.Equal(t, 1, calls)
			assert.Contains(t, out, `"id": "profile-1"`)
		})
	}
}

func TestBrowsersSaveProfileValidationAndHelp(t *testing.T) {
	fake := &FakeBrowsersService{SaveProfileFunc: func(ctx context.Context, id string, body kernel.BrowserSaveProfileParams, opts ...option.RequestOption) (*kernel.Profile, error) {
		t.Fatal("invalid destination reached API")
		return nil, nil
	}}
	b := BrowsersCmd{browsers: fake}
	for _, input := range []BrowsersSaveProfileInput{
		{Identifier: "browser-1"},
		{Identifier: "browser-1", ProfileID: "profile-1", ProfileName: "checkout"},
	} {
		require.ErrorContains(t, b.SaveProfile(context.Background(), input), "exactly one")
	}

	cmd, _, err := rootCmd.Find([]string{"browsers", "save-profile"})
	require.NoError(t, err)
	assert.NotNil(t, cmd.Flags().Lookup("profile-id"))
	assert.NotNil(t, cmd.Flags().Lookup("profile-name"))
	for _, text := range []string{"Saving restarts the browser", "CDP", "Playwright", "WebDriver", "pages reload", "stable", "profile upload completes", "remain in the running browser", "does not attach", "save_changes", "refresh_on_profile_update", "completion time", "failed save leaves it unchanged", "browser_busy", "browser_lease_changed", "browser_not_active", "doesn't retry"} {
		assert.Contains(t, cmd.Long, text)
	}
}

func TestBrowsersLiveViewCreateCommand(t *testing.T) {
	setupStdoutCapture(t)
	expiresAt := time.Date(2026, 9, 1, 13, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/browsers/browser-one/live_view", r.URL.Path)
		payload, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"scope":"control","ttl_seconds":3600}`, string(payload))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":"https://live.example/view","scope":"control","expires_at":%q}`, expiresAt.Format(time.RFC3339))
	}))
	t.Cleanup(server.Close)

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	cmd := &cobra.Command{Use: "create"}
	cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
	cmd.Flags().String("scope", "read", "")
	cmd.Flags().Int64("ttl-seconds", 0, "")
	addJSONOutputFlag(cmd)
	require.NoError(t, cmd.ParseFlags([]string{"--scope", "control", "--ttl-seconds", "3600"}))

	require.NoError(t, runBrowsersLiveViewCreate(cmd, []string{"browser-one"}))
	assert.Contains(t, outBuf.String(), "https://live.example/view")
	assert.Contains(t, outBuf.String(), "control")
	assert.Contains(t, outBuf.String(), util.FormatLocal(expiresAt))
}

func TestBrowsersLiveViewCreateDoesNotRetry(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	b := BrowsersCmd{liveView: &client.Browsers.LiveView}
	require.Error(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one"}))
	assert.Equal(t, int32(1), requests.Load())
}

func TestBrowsersLiveViewCreateDefaultsAndValidation(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserLiveViewNewParams
	fake := &FakeBrowserLiveViewService{NewFunc: func(ctx context.Context, id string, body kernel.BrowserLiveViewNewParams, opts ...option.RequestOption) (*kernel.BrowserLiveView, error) {
		assert.Equal(t, "browser-one", id)
		captured = body
		return &kernel.BrowserLiveView{URL: "https://live.example/read", Scope: kernel.BrowserLiveViewScopeRead}, nil
	}}
	b := BrowsersCmd{liveView: fake}
	require.NoError(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one"}))
	raw, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.JSONEq(t, `{"scope":"read"}`, string(raw))

	assert.ErrorContains(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one", Scope: "write"}), "must be 'read' or 'control'")
	assert.ErrorContains(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one", TtlSeconds: -1}), "--ttl-seconds")
	assert.ErrorContains(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one", TtlSecondsSet: true}), "--ttl-seconds")
	assert.ErrorContains(t, b.LiveViewCreate(context.Background(), BrowsersLiveViewCreateInput{Identifier: "browser-one", TtlSeconds: 31536001}), "--ttl-seconds")

	command, _, err := rootCmd.Find([]string{"browsers", "live-view", "create"})
	require.NoError(t, err)
	assert.NotNil(t, command.Flags().Lookup("scope"))
	assert.NotNil(t, command.Flags().Lookup("ttl-seconds"))
	for _, text := range []string{"headful browser", "read-only or control", "cannot connect to CDP", "cannot be revoked early", "treat it as a credential"} {
		assert.Contains(t, command.Long, text)
	}
}

func TestSaveProfileOutcome(t *testing.T) {
	assert.Equal(t, "Created profile", saveProfileOutcome(&http.Response{StatusCode: http.StatusCreated}))
	assert.Equal(t, "Overwrote profile", saveProfileOutcome(&http.Response{StatusCode: http.StatusOK}))
	assert.Equal(t, "Saved profile", saveProfileOutcome(nil))
}

func TestBrowsersCurlRawUsesBrowserHTTPClient(t *testing.T) {
	var (
		gotMethod      string
		gotHeaders     []string
		gotContentType string
		gotBody        string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		gotMethod = r.Method
		gotHeaders = r.Header.Values("X-Test")
		gotContentType = r.Header.Get("Content-Type")
		gotBody = string(body)

		w.WriteHeader(http.StatusAccepted)
		_, err = w.Write([]byte("proxied"))
		require.NoError(t, err)
	}))
	defer srv.Close()

	getCalled := false
	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			getCalled = true
			assert.Equal(t, "brw_123", id)
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			assert.Equal(t, "brw_123", id)
			return srv.Client(), nil
		},
	}

	outputFile := filepath.Join(t.TempDir(), "response.txt")
	b := BrowsersCmd{browsers: fake}
	err := b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        srv.URL + "/target",
		Headers:    []string{"X-Test: yes", "X-Test: also-yes"},
		Data:       "hello",
		OutputFile: outputFile,
		Silent:     true,
	})
	require.NoError(t, err)

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	assert.True(t, getCalled)
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, []string{"yes", "also-yes"}, gotHeaders)
	assert.Equal(t, "application/x-www-form-urlencoded", gotContentType)
	assert.Equal(t, "hello", gotBody)
	assert.Equal(t, "proxied", string(data))
}

func TestBrowsersCurlResponseEncoding(t *testing.T) {
	command, _, err := rootCmd.Find([]string{"browsers", "curl"})
	require.NoError(t, err)
	require.NotNil(t, command.Flags().Lookup("response-encoding"))

	for _, tt := range []struct{ encoding, response string }{
		{"utf8", "example response"},
		{"base64", "/wAB"},
	} {
		t.Run(tt.encoding, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/browsers/brw_123/curl", r.URL.Path)
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"url":"https://example.com/","method":"POST","body":"q=example","headers":{"Content-Type":"application/x-www-form-urlencoded","X-Test":"yes"},"timeout_ms":1500,"response_encoding":`+strconv.Quote(tt.encoding)+`}`, string(data))
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":201,"body":%q,"headers":{"X-Test":["one","two"]},"duration_ms":4}`, tt.response)
			}))
			t.Cleanup(server.Close)
			output := filepath.Join(t.TempDir(), "response.txt")
			client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
			cmd := &cobra.Command{Use: "curl"}
			cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
			cmd.Flags().String("response-encoding", "", "")
			cmd.Flags().String("data", "q=example", "")
			cmd.Flags().StringArray("header", []string{"X-Test: yes"}, "")
			cmd.Flags().Float64("max-time", 1.5, "")
			cmd.Flags().String("output", output, "")
			cmd.Flags().Bool("include", true, "")
			require.NoError(t, cmd.ParseFlags([]string{"--response-encoding=" + tt.encoding}))
			require.NoError(t, runBrowsersCurl(cmd, []string{"brw_123", "https://example.com/"}))
			data, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.Equal(t, "201 Created\r\nX-Test: one\r\nX-Test: two\r\n\r\n"+tt.response, string(data))
		})
	}
}

func TestBrowsersCurlResponseEncodingValidation(t *testing.T) {
	c := BrowsersCmd{}
	for _, tc := range []struct {
		in   BrowsersCurlInput
		want string
	}{
		{BrowsersCurlInput{ResponseEncoding: "hex"}, "must be utf8 or base64"},
		{BrowsersCurlInput{ResponseEncoding: "base64", MaxTime: 61 * time.Second}, "--max-time must be between 1 and 60 seconds"},
		{BrowsersCurlInput{ResponseEncoding: "utf8", Headers: []string{"X-Test: one", "x-test: two"}}, "only supports one value per request header"},
	} {
		require.ErrorContains(t, c.Curl(context.Background(), tc.in), tc.want)
	}
}

func TestBrowsersCurlIncludeWritesHeadersToOutputFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "yes")
		w.WriteHeader(http.StatusCreated)
		_, err := w.Write([]byte("proxied"))
		require.NoError(t, err)
	}))
	defer srv.Close()

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			return srv.Client(), nil
		},
	}

	outputFile := filepath.Join(t.TempDir(), "response.txt")
	b := BrowsersCmd{browsers: fake}
	err := b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        srv.URL + "/target",
		OutputFile: outputFile,
		Include:    true,
	})
	require.NoError(t, err)

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	assert.Contains(t, string(data), "HTTP/1.1 201 Created\r\n")
	assert.Contains(t, string(data), "X-Test: yes\r\n")
	assert.Contains(t, string(data), "\r\nproxied")
}

func TestBrowsersCurlHeadWritesHeadersOnly(t *testing.T) {
	gotMethod := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		w.Header().Set("X-Test", "yes")
		_, err := w.Write([]byte("proxied"))
		require.NoError(t, err)
	}))
	defer srv.Close()

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			return srv.Client(), nil
		},
	}

	outputFile := filepath.Join(t.TempDir(), "response.txt")
	b := BrowsersCmd{browsers: fake}
	err := b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        srv.URL + "/target",
		Data:       "hello",
		OutputFile: outputFile,
		Head:       true,
	})
	require.NoError(t, err)

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	assert.Equal(t, http.MethodHead, gotMethod)
	assert.Contains(t, string(data), "HTTP/1.1 200 OK\r\n")
	assert.Contains(t, string(data), "X-Test: yes\r\n")
	assert.NotContains(t, string(data), "proxied")
}

func TestBrowsersCurlSilentWrapsErrors(t *testing.T) {
	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			return http.DefaultClient, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        "://not-a-url",
		Silent:     true,
	})
	require.Error(t, err)

	var silent interface{ Silent() bool }
	require.ErrorAs(t, err, &silent)
	assert.True(t, silent.Silent())
}

func TestBrowsersCurlDumpHeaderAndWriteOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "yes")
		_, err := w.Write([]byte("proxied"))
		require.NoError(t, err)
	}))
	defer srv.Close()

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			return srv.Client(), nil
		},
	}

	tmp := t.TempDir()
	outputFile := filepath.Join(tmp, "body.txt")
	headerFile := filepath.Join(tmp, "headers.txt")

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	defer func() {
		os.Stdout = oldStdout
	}()

	b := BrowsersCmd{browsers: fake}
	err = b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        srv.URL + "/target",
		OutputFile: outputFile,
		DumpHeader: headerFile,
		WriteOut:   " code=%{http_code} bytes=%{size_download}\\n",
	})
	require.NoError(t, err)
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)

	body, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	headers, err := os.ReadFile(headerFile)
	require.NoError(t, err)
	assert.Equal(t, "proxied", string(body))
	assert.Contains(t, string(headers), "HTTP/1.1 200 OK\r\n")
	assert.Contains(t, string(headers), "X-Test: yes\r\n")
	assert.Equal(t, " code=200 bytes=7\n", string(out))
}

func TestBrowsersCurlFailSuppressesHTTPErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{}, nil
		},
		HTTPClientFunc: func(id string, opts ...option.RequestOption) (*http.Client, error) {
			return srv.Client(), nil
		},
	}

	outputFile := filepath.Join(t.TempDir(), "body.txt")
	b := BrowsersCmd{browsers: fake}
	err := b.Curl(context.Background(), BrowsersCurlInput{
		Identifier: "brw_123",
		URL:        srv.URL + "/target",
		OutputFile: outputFile,
		Fail:       true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP error: 404 Not Found")

	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	assert.Empty(t, data)
}

func TestBrowsersList_PrintsEmptyMessage(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			empty := []kernel.BrowserListResponse{}
			return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: empty}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.List(context.Background(), BrowsersListInput{})

	out := outBuf.String()
	assert.Contains(t, out, "No running browsers found")
}

func TestBrowsersList_PrintsEmptyMessagePageIsNil(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			return nil, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.List(context.Background(), BrowsersListInput{})

	out := outBuf.String()
	assert.Contains(t, out, "No running browsers found")
}

func TestBrowsersList_PrintsTableWithRows(t *testing.T) {
	setupStdoutCapture(t)

	created := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	leased := time.Date(2030, 6, 7, 8, 9, 10, 0, time.UTC)
	rows := []kernel.BrowserListResponse{
		{
			SessionID:          "sess-1",
			CdpWsURL:           "ws://cdp-1",
			BrowserLiveViewURL: "http://view-1",
			CreatedAt:          created,
			LeasedAt:           leased,
			Region:             kernel.BrowserListResponseRegionEuWest,
		},
		{
			SessionID:          "sess-2",
			CdpWsURL:           "ws://cdp-2",
			BrowserLiveViewURL: "",
			CreatedAt:          created,
			Region:             kernel.BrowserListResponseRegionUsEast,
		},
	}

	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: rows}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.List(context.Background(), BrowsersListInput{})

	out := outBuf.String()
	assert.Contains(t, out, "sess-1")
	assert.Contains(t, out, "sess-2")
	assert.Contains(t, out, "eu-west")
	assert.Contains(t, out, "us-east")
	assert.Contains(t, out, "Leased At")
	assert.Contains(t, out, "2030")
	assert.Contains(t, out, "Items this page: 2 Has more: no")
	assert.NotContains(t, out, "Next:")
}

func TestBrowsersList_CursorContinuesFromEmptyPage(t *testing.T) {
	setupStdoutCapture(t)
	const token = "next+/="
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/browsers", r.URL.Path)
		q := r.URL.Query()
		assert.Equal(t, "1", q.Get("limit"))
		assert.Equal(t, "all", q.Get("status"))
		assert.Equal(t, `find '$Example!'`, q.Get("query"))
		assert.Equal(t, "eu-west", q.Get("region"))
		assert.Equal(t, "cli smoke", q.Get("tags[env]"))
		assert.Equal(t, "backend", q.Get("tags[team]"))
		w.Header().Set("Content-Type", "application/json")
		if !q.Has("page_token") {
			assert.Equal(t, "4", q.Get("offset"))
			w.Header().Set("X-Next-Page-Token", token)
			_, _ = io.WriteString(w, `[]`)
			return
		}
		assert.Equal(t, token, q.Get("page_token"))
		assert.False(t, q.Has("offset"))
		_, _ = io.WriteString(w, `[{"session_id":"sess-2"}]`)
	}))
	defer server.Close()

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	b := BrowsersCmd{browsers: &client.Browsers}
	in := BrowsersListInput{
		Limit: 1, Offset: 4, Status: "all", Query: `find '$Example!'`, Region: "eu-west",
		Tags: map[string]string{"team": "backend", "env": "cli smoke"}, Project: "My Project",
	}
	require.NoError(t, b.List(context.Background(), in))
	assert.Contains(t, outBuf.String(), "Items this page: 0 Has more: yes")
	assert.Contains(t, outBuf.String(), `Next: kernel browsers list --page-token 'next+/=' --limit 1 --status 'all' --query 'find '\''$Example!'\''' --region 'eu-west' --project 'My Project' --tag 'env=cli smoke' --tag 'team=backend'`)

	outBuf.Reset()
	in.PageToken = token
	require.NoError(t, b.List(context.Background(), in))
	assert.Contains(t, outBuf.String(), "sess-2")
	assert.Contains(t, outBuf.String(), "Items this page: 1 Has more: no")
	assert.NotContains(t, outBuf.String(), "Next:")

	outBuf.Reset()
	in.PageToken, in.Output = "", "json"
	var err error
	out := captureStdout(t, func() { err = b.List(context.Background(), in) })
	require.NoError(t, err)
	assert.JSONEq(t, `[]`, out)
	assert.Empty(t, outBuf.String())
}

func TestBrowsersList_PrintsErrorOnFailure(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			return nil, errors.New("list failed")
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.List(context.Background(), BrowsersListInput{})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "list failed")
}

func TestBrowsersList_WithQuery_PassesParam(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserListParams
	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			captured = query
			return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: []kernel.BrowserListResponse{
				{SessionID: "sess-matched"},
			}}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.List(context.Background(), BrowsersListInput{Query: "sess-matched"})

	assert.NoError(t, err)
	assert.True(t, captured.Query.Valid())
	assert.Equal(t, "sess-matched", captured.Query.Value)
}

func TestBrowsersList_WithRegion_PassesParam(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserListParams
	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			captured = query
			return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: []kernel.BrowserListResponse{}}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.List(context.Background(), BrowsersListInput{Region: "ap-southeast"})
	assert.NoError(t, err)
	assert.Equal(t, kernel.BrowserListParamsRegionApSoutheast, captured.Region)

	err = b.List(context.Background(), BrowsersListInput{Region: "us-west"})
	assert.NoError(t, err)
	assert.Equal(t, kernel.BrowserListParamsRegionUsWest, captured.Region)

	// Omitting the flag leaves the param unset, so all regions are listed.
	captured = kernel.BrowserListParams{}
	err = b.List(context.Background(), BrowsersListInput{})
	assert.NoError(t, err)
	assert.Empty(t, captured.Region)

	// An unknown region is rejected before the request is made.
	err = b.List(context.Background(), BrowsersListInput{Region: "emea"})
	assert.Error(t, err)
}

func TestBrowsersCreate_WithNameAndTags(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{
				SessionID: "sess-new",
				CdpWsURL:  "ws://cdp-new",
				Name:      "my-session",
				Tags:      kernel.Tags{"team": "backend", "env": "staging"},
			}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{
		Name: "my-session",
		Tags: map[string]string{"team": "backend", "env": "staging"},
	})
	assert.NoError(t, err)

	// Name and tags are forwarded to the SDK request.
	assert.True(t, captured.Name.Valid())
	assert.Equal(t, "my-session", captured.Name.Value)
	assert.Equal(t, "backend", captured.Tags["team"])
	assert.Equal(t, "staging", captured.Tags["env"])

	// And surfaced in the result table (tags rendered sorted).
	out := outBuf.String()
	assert.Contains(t, out, "my-session")
	assert.Contains(t, out, "Tags")
	assert.Contains(t, out, "env=staging, team=backend")
}

func TestBrowsersCreate_WithStartReplay(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	startedAt := time.Date(2032, 6, 7, 8, 9, 10, 0, time.UTC)
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{
				SessionID: "sess-replay",
				Replay: kernel.BrowserNewResponseReplay{
					ReplayID:      "replay-1",
					ReplayViewURL: "https://replays.example/replay-1",
					StartedAt:     startedAt,
				},
			}, nil
		},
	}

	err := (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		StartReplay: BoolFlag{Set: true, Value: true},
	})
	require.NoError(t, err)
	require.True(t, captured.StartReplay.Valid())
	assert.True(t, captured.StartReplay.Value)
	assert.Contains(t, outBuf.String(), "replay-1")
	assert.Contains(t, outBuf.String(), "https://replays.example/replay-1")

	flag := browsersCreateCmd.Flags().Lookup("start-replay")
	require.NotNil(t, flag)
	assert.Contains(t, flag.Usage, "pool")
}

func TestBrowsersCreate_WithVaults(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-vaults"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{
		// A Kernel-shaped identifier is sent as an ID, anything else as a name.
		Vaults: []string{"gtw36zdwv9as2etqetxpnspl", "payments"},
	})
	assert.NoError(t, err)

	require.Len(t, captured.Vaults, 2)
	assert.Equal(t, "gtw36zdwv9as2etqetxpnspl", captured.Vaults[0].ID.Value)
	assert.False(t, captured.Vaults[0].Name.Valid())
	assert.Equal(t, "payments", captured.Vaults[1].Name.Value)
	assert.False(t, captured.Vaults[1].ID.Valid())
}

func TestBrowsersCreate_WithoutVaults(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-no-vaults"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	assert.NoError(t, b.Create(context.Background(), BrowsersCreateInput{}))
	assert.Empty(t, captured.Vaults)
}

func TestBrowsersCreate_WithPrivateHosts(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-network"}, nil
		},
	}

	err := (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		PrivateHosts: []string{"*.example.ts.net", "100.64.0.0/10"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"*.example.ts.net", "100.64.0.0/10"}, captured.Network.PrivateHosts)

	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"private_hosts":["*.example.ts.net","100.64.0.0/10"]`)
	assert.NotContains(t, string(raw), "allowed_hosts")
	assert.NotContains(t, string(raw), "proxy_routes")

	// Blank entries from a trailing comma are dropped rather than sent through.
	require.NoError(t, (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		PrivateHosts: []string{" preview.internal ", ""},
	}))
	assert.Equal(t, []string{"preview.internal"}, captured.Network.PrivateHosts)

	// Omitting the flag leaves network off the request, keeping the API defaults.
	require.NoError(t, (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{}))
	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "network")

	// The API's 32-entry cap is enforced client-side.
	tooMany := make([]string, maxPrivateHosts+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("host-%d.internal", i)
	}
	assert.Error(t, (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		PrivateHosts: tooMany,
	}))
}

func TestBrowsersCreate_WithAllowedHosts(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-allowlist"}, nil
		},
	}

	err := (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		AllowedHosts: []string{" example.com ", "*.example.com", ""},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"example.com", "*.example.com"}, captured.Network.AllowedHosts)

	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"allowed_hosts":["example.com","*.example.com"]`)
	assert.NotContains(t, string(raw), "private_hosts")

	// The API's 100-entry cap is enforced client-side.
	tooMany := make([]string, maxAllowedHosts+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("host-%d.example.com", i)
	}
	assert.Error(t, (BrowsersCmd{browsers: fake}).Create(context.Background(), BrowsersCreateInput{
		AllowedHosts: tooMany,
	}))
}

func TestBrowsersCreate_EmptyAllowedHostsRejected(t *testing.T) {
	for name, in := range map[string]BrowsersCreateInput{
		"no entries":                              {AllowedHosts: []string{}, AllowedHostsProvided: true},
		"blank entries with private host":         {AllowedHosts: []string{" ", ""}, AllowedHostsProvided: true, PrivateHosts: []string{"10.0.0.0/8"}},
		"blank entries without the provided flag": {AllowedHosts: []string{" "}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &FakeBrowsersService{
				NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
					t.Fatal("New should not be called for an empty allowlist")
					return nil, nil
				},
			}
			assert.ErrorContains(t, (BrowsersCmd{browsers: fake}).Create(context.Background(), in), "at least one --allowed-host entry is required")
		})
	}
}

// An empty allowlist is only rejected when cobra reports that --allowed-host
// was passed, so exercise the flag wiring through each command's run function.
func TestAllowedHostCommands_EmptyFlagRejected(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	tests := []struct {
		name    string
		run     func(*cobra.Command, []string) error
		args    []string
		wantErr string
	}{
		{"browsers create", runBrowsersCreate, nil, "at least one --allowed-host entry is required; omit --allowed-host for unfiltered egress"},
		{"browser-pools create", runBrowserPoolsCreate, nil, "at least one --allowed-host entry is required; omit --allowed-host for unfiltered egress"},
		{"browsers update", runBrowsersUpdate, []string{"sess-1"}, "at least one --allowed-host entry is required; use --clear-allowed-hosts to remove the allowlist"},
		{"browser-pools update", runBrowserPoolsUpdate, []string{"pool-1"}, "at least one --allowed-host entry is required; use --clear-allowed-hosts to remove the pool's allowlist"},
	}
	for _, tt := range tests {
		for _, value := range []string{"", " , "} {
			t.Run(fmt.Sprintf("%s/%q", tt.name, value), func(t *testing.T) {
				setupStdoutCapture(t)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}))
				t.Cleanup(server.Close)
				client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
				cmd := &cobra.Command{Use: "test"}
				cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
				cmd.Flags().StringSlice("allowed-host", nil, "")
				require.NoError(t, cmd.ParseFlags([]string{"--allowed-host=" + value}))

				require.EqualError(t, tt.run(cmd, tt.args), tt.wantErr)
			})
		}
	}
}

func TestBrowsersCreate_AllowedHostsRejectsPools(t *testing.T) {
	t.Setenv("KERNEL_PROJECT", "")
	for _, selector := range []string{"pool-id", "pool-name"} {
		for _, yes := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/yes=%t", selector, yes), func(t *testing.T) {
				setupStdoutCapture(t)
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"session_id":"pool-browser"}`)
				}))
				t.Cleanup(server.Close)
				client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
				cmd := &cobra.Command{Use: "create"}
				cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
				cmd.Flags().String("pool-id", "", "")
				cmd.Flags().String("pool-name", "", "")
				cmd.Flags().StringSlice("allowed-host", nil, "")
				cmd.Flags().Bool("yes", false, "")
				flags := []string{"--" + selector, "pool", "--allowed-host", "example.com"}
				if yes {
					flags = append(flags, "--yes")
				}
				require.NoError(t, cmd.ParseFlags(flags))

				err := runBrowsersCreate(cmd, nil)

				require.ErrorContains(t, err, "--allowed-host cannot be used with --pool-id or --pool-name")
				assert.Zero(t, calls)
				assert.NotContains(t, outBuf.String(), "The conflicting flags will be ignored")
			})
		}
	}
}

func TestParseProxyRoutes(t *testing.T) {
	routes, err := parseProxyRoutes([]string{" api.ipify.org , *.ipify.org =name:my-dc-proxy", "other.example=id:proxy-123", "fallback.example=proxy-456"})
	require.NoError(t, err)
	require.Len(t, routes, 3)
	assert.Equal(t, []string{"api.ipify.org", "*.ipify.org"}, routes[0].Hosts)
	assert.Equal(t, "my-dc-proxy", routes[0].Proxy.Name.Value)
	assert.False(t, routes[0].Proxy.ID.Valid())
	assert.Equal(t, "proxy-123", routes[1].Proxy.ID.Value)
	assert.Equal(t, "proxy-456", routes[2].Proxy.ID.Value)
	assert.False(t, routes[2].Proxy.Name.Valid())

	for _, value := range []string{"", "host", "=id:proxy", "host=", "host= id: ", "host=name: ", "host=proxy=other", "host,,other=proxy", "host,=proxy", ",host=proxy"} {
		t.Run(value, func(t *testing.T) {
			_, err := parseProxyRoutes([]string{value})
			assert.Error(t, err)
		})
	}
	_, err = parseProxyRoutes(make([]string, maxProxyRoutes+1))
	assert.ErrorContains(t, err, "maximum 10")
	atLimit := make([]string, maxProxyRoutes)
	for i := range atLimit {
		atLimit[i] = fmt.Sprintf("host-%d=proxy", i)
	}
	_, err = parseProxyRoutes(atLimit)
	require.NoError(t, err)
	_, err = parseProxyRoutes([]string{strings.Repeat("host,", maxProxyRouteHosts) + "host=proxy"})
	assert.ErrorContains(t, err, "maximum 50")
	_, err = parseProxyRoutes([]string{strings.Repeat("host,", maxProxyRouteHosts-1) + "host=proxy"})
	require.NoError(t, err)
	// Hostname and wildcard validity, duplicates, and overlaps belong to the API.
	_, err = parseProxyRoutes([]string{"*.com=proxy", "*.com=proxy"})
	assert.NoError(t, err)
}

func TestBrowsersCreate_WithProxyRoutes(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(_ context.Context, body kernel.BrowserNewParams, _ ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			var resp kernel.BrowserNewResponse
			err := json.Unmarshal([]byte(`{"session_id":"sess-routes","network":{"private_hosts":["internal.example"],"proxy_routes":[{"hosts":["api.ipify.org","*.ipify.org"],"proxy":{"id":"resolved-proxy"}}]}}`), &resp)
			require.NoError(t, err)
			return &resp, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{
		PrivateHosts: []string{"internal.example"},
		ProxyRoutes:  []string{"api.ipify.org,*.ipify.org=name:my-dc-proxy", "other.example=proxy-456"},
		ProxyMode:    "direct",
	})
	require.NoError(t, err)
	require.Len(t, captured.Network.ProxyRoutes, 2)
	assert.Equal(t, []string{"api.ipify.org", "*.ipify.org"}, captured.Network.ProxyRoutes[0].Hosts)
	assert.Equal(t, "my-dc-proxy", captured.Network.ProxyRoutes[0].Proxy.Name.Value)
	assert.False(t, captured.Network.ProxyRoutes[0].Proxy.ID.Valid())
	assert.Equal(t, "proxy-456", captured.Network.ProxyRoutes[1].Proxy.ID.Value)
	assert.Equal(t, []string{"internal.example"}, captured.Network.PrivateHosts)
	assert.Equal(t, kernel.BrowserProxyModeDirect, captured.Proxy.Mode)
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"proxy_routes":[{"hosts":["api.ipify.org","*.ipify.org"],"proxy":{"name":"my-dc-proxy"}}`)
	assert.Contains(t, outBuf.String(), "Private Hosts")
	assert.Contains(t, outBuf.String(), "Proxy Routes")
	assert.Contains(t, outBuf.String(), "api.ipify.org, *.ipify.org = resolved-proxy")

	jsonOutput := captureStdout(t, func() {
		require.NoError(t, b.Create(context.Background(), BrowsersCreateInput{ProxyRoutes: []string{"host=proxy"}, Output: "json"}))
	})
	assert.Contains(t, jsonOutput, `"proxy_routes"`)
	assert.Contains(t, jsonOutput, `"resolved-proxy"`)
	assert.Nil(t, captured.Network.PrivateHosts)
	assert.Len(t, captured.Network.ProxyRoutes, 1)
	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"proxy_routes"`)
	assert.NotContains(t, string(raw), `"private_hosts"`)
	assert.Error(t, b.Create(context.Background(), BrowsersCreateInput{ProxyRoutes: []string{"host="}}))
}

func TestBrowsersGet_ProxyRoutes(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{
		GetFunc: func(_ context.Context, _ string, _ kernel.BrowserGetParams, _ ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			var resp kernel.BrowserGetResponse
			err := json.Unmarshal([]byte(`{"session_id":"sess-routes","network":{"private_hosts":["internal.example"],"allowlist_state":{"revision":"rev-123","base_revision":"rev-122","mutation_id":"mutation-1"},"proxy_routes":[{"hosts":["api.ipify.org"],"proxy":{"id":"resolved-proxy"}}]}}`), &resp)
			require.NoError(t, err)
			return &resp, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	require.NoError(t, b.Get(context.Background(), BrowsersGetInput{Identifier: "sess-routes"}))
	assert.Contains(t, outBuf.String(), "Private Hosts")
	assert.Contains(t, outBuf.String(), "Proxy Routes")
	assert.Contains(t, outBuf.String(), "api.ipify.org = resolved-proxy")
	assert.Contains(t, outBuf.String(), "Allowlist Revision")
	assert.Contains(t, outBuf.String(), "rev-123")
	assert.Contains(t, outBuf.String(), "Allowlist Mutation ID")
	assert.Contains(t, outBuf.String(), "mutation-1")
	jsonOutput := captureStdout(t, func() {
		require.NoError(t, b.Get(context.Background(), BrowsersGetInput{Identifier: "sess-routes", Output: "json"}))
	})
	assert.Contains(t, jsonOutput, `"proxy_routes"`)
	assert.Contains(t, jsonOutput, `"resolved-proxy"`)
}

func TestProxyRouteFlagIsCreateOnly(t *testing.T) {
	for _, path := range [][]string{{"browsers", "create"}, {"browser-pools", "create"}, {"browser-pools", "update"}} {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err)
		assert.NotNil(t, cmd.Flags().Lookup("proxy-route"))
	}
	update, _, err := rootCmd.Find([]string{"browsers", "update"})
	require.NoError(t, err)
	assert.Nil(t, update.Flags().Lookup("proxy-route"))
	assert.False(t, poolLeaseAllowedFlags()["proxy-route"])
}

func TestBrowsersCreate_WithRegion(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-region"}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{Region: "ap-southeast"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserNewParamsRegionApSoutheast, captured.Region)

	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"region":"ap-southeast"`)

	err = b.Create(context.Background(), BrowsersCreateInput{Region: "us-west"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserNewParamsRegionUsWest, captured.Region)
	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"region":"us-west"`)

	// Omitting the flag sends nothing; the server defaults to us-east.
	err = b.Create(context.Background(), BrowsersCreateInput{})
	require.NoError(t, err)
	assert.Empty(t, captured.Region)

	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "region")

	// An unknown region is rejected before the request is made.
	assert.Error(t, b.Create(context.Background(), BrowsersCreateInput{Region: "emea"}))
}

func TestBrowsersCreate_DisabledRegion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/browsers", r.URL.Path)
		var body struct {
			Region string `json:"region"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "us-west", body.Region)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"region_not_enabled","message":"region \"us-west\" is not enabled for your organization"}`)
	}))
	defer server.Close()
	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test-key"))
	b := BrowsersCmd{browsers: &client.Browsers}

	err := b.Create(context.Background(), BrowsersCreateInput{Region: "us-west"})
	require.EqualError(t, err, `region_not_enabled: region "us-west" is not enabled for your organization`)
	var apiErr *kernel.Error
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
}

func TestBrowsersCreate_WithMemory(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-memory"}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{Memory: "16GiB"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserMemoryRequest16GiB, captured.Memory)

	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"memory":"16GiB"`)

	// Values are normalized to the casing the API expects.
	err = b.Create(context.Background(), BrowsersCreateInput{Memory: "8gib"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserMemoryRequest8GiB, captured.Memory)

	// Omitting the flag sends nothing; the server defaults to 8GiB.
	err = b.Create(context.Background(), BrowsersCreateInput{})
	require.NoError(t, err)
	assert.Empty(t, captured.Memory)

	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "memory")

	// Headless sizes are accepted.
	err = b.Create(context.Background(), BrowsersCreateInput{Headless: BoolFlag{Set: true, Value: true}, Memory: "2GiB"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserMemoryRequest2GiB, captured.Memory)

	// An unsupported size is rejected before the request is made.
	assert.Error(t, b.Create(context.Background(), BrowsersCreateInput{Memory: "3GiB"}))
}

func TestBrowsersCreate_WithVideoMemory(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-video-memory"}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{GPU: BoolFlag{Set: true, Value: true}, VideoMemory: "6gib"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserVideoMemory6GiB, captured.VideoMemory)

	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"video_memory":"6GiB"`)

	// Deprecated aliases are sent as given; the API maps them to 3GiB and 6GiB.
	err = b.Create(context.Background(), BrowsersCreateInput{GPU: BoolFlag{Set: true, Value: true}, VideoMemory: "4GiB"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserVideoMemory4GiB, captured.VideoMemory)

	// Omitting the flag sends nothing; the server defaults to 3GiB.
	err = b.Create(context.Background(), BrowsersCreateInput{GPU: BoolFlag{Set: true, Value: true}})
	require.NoError(t, err)
	assert.Empty(t, captured.VideoMemory)

	// An unsupported size is rejected before the request is made.
	assert.Error(t, b.Create(context.Background(), BrowsersCreateInput{VideoMemory: "8GiB"}))
}

func TestBrowsersCreate_WithFingerprintOS(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	calls := 0
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			calls++
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-fingerprint"}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{FingerprintOS: "macos"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserFingerprintOsMacos, captured.Fingerprint.Os)
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"fingerprint":{"os":"macos"}`)

	err = b.Create(context.Background(), BrowsersCreateInput{FingerprintOS: "linux"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserFingerprintOsLinux, captured.Fingerprint.Os)

	err = b.Create(context.Background(), BrowsersCreateInput{FingerprintOS: "windows"})
	require.ErrorContains(t, err, "--fingerprint-os")
	assert.Equal(t, 2, calls)
}

func TestBrowsersCreate_WithPlatformOS(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	calls := 0
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			calls++
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-platform", Platform: kernel.BrowserPlatform{Os: body.Platform.Os}}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{PlatformOS: "macos"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserOsMacos, captured.Platform.Os)
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"platform":{"os":"macos"}`)
	assert.Contains(t, outBuf.String(), "Host OS")
	assert.Contains(t, outBuf.String(), "macos")

	err = b.Create(context.Background(), BrowsersCreateInput{PlatformOS: "linux"})
	require.NoError(t, err)
	assert.Equal(t, kernel.BrowserOsLinux, captured.Platform.Os)

	err = b.Create(context.Background(), BrowsersCreateInput{PlatformOS: "windows"})
	require.ErrorContains(t, err, "--platform-os")
	assert.Equal(t, 2, calls)
}

func TestBrowsersPlatformAndCostHelp(t *testing.T) {
	platformFlag := browsersCreateCmd.Flags().Lookup("platform-os")
	require.NotNil(t, platformFlag)
	assert.Contains(t, platformFlag.Usage, "active Start-Up or Enterprise plan, including Start-Up trials")
	assert.Contains(t, browsersCreateCmd.Long, "--fingerprint-os")
	assert.Contains(t, browsersCreateCmd.Long, "--standby-idle-timeout-seconds, or a --region other than us-east")
	assert.Contains(t, browsersCreateCmd.Long, "platform_unavailable when no macOS capacity is configured")
	assert.Contains(t, browsersCreateCmd.Long, "us-east")
	assert.Contains(t, browsersCreateCmd.Long, "unsupported_configuration")
	assert.Contains(t, browsersCreateCmd.Long, "--bandwidth-download-mbps, --bandwidth-upload-mbps")
	assert.Contains(t, browsersCreateCmd.Long, "--timezone overrides do not change placement")

	require.NotNil(t, browsersGetCmd.Flags().Lookup("include-cost"))
	assert.Contains(t, browsersGetCmd.Long, "provisional usage cost")
	assert.Contains(t, browsersGetCmd.Long, "omitted by default")
	assert.Contains(t, browsersGetCmd.Long, "not an invoice total")
	assert.Contains(t, browsersGetCmd.Long, "pending or")

	queryUsage := browsersListCmd.Flags().Lookup("query").Usage
	assert.Contains(t, queryUsage, "profile name or ID")
	assert.Contains(t, queryUsage, "last 24 hours")
	assert.Contains(t, queryUsage, "--status=active")
	tagUsage := browsersListCmd.Flags().Lookup("tag").Usage
	assert.Contains(t, tagUsage, "last 24 hours")
	assert.Contains(t, tagUsage, "--status=active")
}

func TestBrowserProfileStorageHelp(t *testing.T) {
	assert.Contains(t, browserPoolsAcquireCmd.Long, "profile_storage_unavailable")
	assert.Contains(t, browserPoolsAcquireCmd.Long, "paused, removed, or unreachable")
	assert.Contains(t, browserPoolsAcquireCmd.Long, "does not\nlease one")
	assert.Contains(t, browserPoolsAcquireCmd.Long, "4 GiB")
	for _, cmd := range []*cobra.Command{browsersCreateCmd, browsersUpdateCmd} {
		assert.Contains(t, cmd.Long, "409 profile_storage_unavailable")
		assert.Contains(t, cmd.Long, "4 GiB")
	}
	assert.Contains(t, browsersSaveProfileCmd.Long, "400 unsupported_profile_storage")
	assert.Contains(t, browsersSaveProfileCmd.Long, "--save-changes")
	assert.Contains(t, profilesCreateCmd.Long, "409 profile_storage_unavailable")
	assert.Contains(t, profilesDownloadCmd.Long, "512 MiB")
	assert.Contains(t, authConnectionsCreateCmd.Long, "400 profile_storage_unavailable")
}

func TestBrowsersExtensionsUpload_Names(t *testing.T) {
	setupStdoutCapture(t)
	paths := []string{t.TempDir(), t.TempDir()}
	for _, dir := range paths {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"manifest_version":3,"name":"Test","version":"1"}`), 0o600))
	}
	names := []string{"my-extension", "second_ext"}
	calls := 0
	b := BrowsersCmd{browsers: &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, params kernel.BrowserGetParams, _ ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{SessionID: id}, nil
		},
		LoadExtensionsFunc: func(ctx context.Context, id string, params kernel.BrowserLoadExtensionsParams, _ ...option.RequestOption) error {
			calls++
			assert.Equal(t, "browser-1", id)
			require.Len(t, params.Extensions, len(names))
			for i, ext := range params.Extensions {
				assert.Equal(t, names[i], ext.Name)
				assert.NotNil(t, ext.ZipFile)
			}
			return nil
		},
	}}
	in := BrowsersExtensionsUploadInput{Identifier: "browser-1", ExtensionPaths: paths, ExtensionNames: names}
	require.NoError(t, b.ExtensionsUpload(context.Background(), in))
	in.ExtensionNames = []string{"one"}
	require.ErrorContains(t, b.ExtensionsUpload(context.Background(), in), "one --name per extension path")
	in.ExtensionNames = []string{"one", "one"}
	require.ErrorContains(t, b.ExtensionsUpload(context.Background(), in), "duplicate extension --name")
	in.ExtensionNames = []string{"one", ".."}
	require.ErrorContains(t, b.ExtensionsUpload(context.Background(), in), "invalid extension --name")
	assert.Equal(t, 1, calls)
}

func TestBrowsersCreate_ChallengeHandlingAndLegacySolver(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-captcha"}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{CaptchaSolver: BoolFlag{Set: true, Value: true}})
	require.NoError(t, err)
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"captcha_solver":{"enabled":true}`)
	assert.NotContains(t, string(raw), `"challenge_handling"`)

	require.NoError(t, b.Create(context.Background(), BrowsersCreateInput{
		ChallengeHandling: BoolFlag{Set: true, Value: false},
		CaptchaSolver:     BoolFlag{Set: true, Value: false},
		ProxyMode:         "auto",
	}))
	raw, err = captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"challenge_handling":{"enabled":false}`)
	assert.Contains(t, string(raw), `"proxy":{"mode":"auto"}`)
	assert.NotContains(t, string(raw), `"captcha_solver"`)

	err = b.Create(context.Background(), BrowsersCreateInput{
		Stealth:       BoolFlag{Set: true, Value: true},
		CaptchaSolver: BoolFlag{Set: true, Value: false},
	})
	require.ErrorContains(t, err, "--stealth=true")
}

func TestBrowsersCreate_WithChromePolicy(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-cp", CdpWsURL: "ws://cdp-cp"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{
		ChromePolicy: `{"BookmarkBarEnabled": false}`,
	})
	assert.NoError(t, err)
	assert.Equal(t, map[string]any{"BookmarkBarEnabled": false}, captured.ChromePolicy)

	// The policy reaches the wire.
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), "chrome_policy")
	assert.Contains(t, string(raw), "BookmarkBarEnabled")
}

func TestBrowsersCreate_ChromePolicyEmptyObjectOmitted(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-cp"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	// An empty object must not be sent: omitzero only drops a nil map, so the len>0 guard
	// at the call site is what keeps "chrome_policy":{} off the wire.
	err := b.Create(context.Background(), BrowsersCreateInput{ChromePolicy: "{}"})
	assert.NoError(t, err)
	assert.Nil(t, captured.ChromePolicy)

	// Verify the actual serialized contract, not just the Go field: no chrome_policy key.
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "chrome_policy")
}

func TestBrowsersCreate_ChromePolicyInvalidJSON(t *testing.T) {
	setupStdoutCapture(t)

	called := false
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			called = true
			return &kernel.BrowserNewResponse{}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{ChromePolicy: "not json"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid JSON")
	assert.False(t, called, "request should not be sent when the policy is invalid")
}

func TestParseChromePolicy(t *testing.T) {
	t.Run("inline object", func(t *testing.T) {
		got, err := parseChromePolicy(`{"BookmarkBarEnabled": false}`, "")
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"BookmarkBarEnabled": false}, got)
	})

	t.Run("from file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "policy.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"BookmarkBarEnabled": true}`), 0o600))
		got, err := parseChromePolicy("", path)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"BookmarkBarEnabled": true}, got)
	})

	t.Run("both empty returns nil", func(t *testing.T) {
		got, err := parseChromePolicy("", "")
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("whitespace-only returns nil", func(t *testing.T) {
		got, err := parseChromePolicy("  \n\t ", "")
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("empty object parses to a non-nil empty map", func(t *testing.T) {
		got, err := parseChromePolicy("{}", "")
		require.NoError(t, err)
		assert.NotNil(t, got)
		assert.Len(t, got, 0)
	})

	t.Run("invalid JSON errors", func(t *testing.T) {
		_, err := parseChromePolicy("not json", "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid JSON")
	})

	t.Run("top-level array is rejected", func(t *testing.T) {
		_, err := parseChromePolicy("[1, 2, 3]", "")
		require.Error(t, err)
	})

	t.Run("null literal is rejected", func(t *testing.T) {
		_, err := parseChromePolicy("null", "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be a JSON object")
	})

	t.Run("from stdin via -", func(t *testing.T) {
		r, w, err := os.Pipe()
		require.NoError(t, err)
		_, err = w.WriteString(`{"BookmarkBarEnabled": true}`)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		orig := os.Stdin
		os.Stdin = r
		t.Cleanup(func() { os.Stdin = orig })

		got, err := parseChromePolicy("", "-")
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"BookmarkBarEnabled": true}, got)
	})

	t.Run("missing file errors", func(t *testing.T) {
		_, err := parseChromePolicy("", filepath.Join(t.TempDir(), "nope.json"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read")
	})
}

func TestPoolLeaseAllowedFlags_ExcludesChromePolicy(t *testing.T) {
	allowed := poolLeaseAllowedFlags()
	// Chrome policy is session-only config; it must NOT be allowed on the pool-lease path so
	// that `browsers create --pool-id ... --chrome-policy ...` trips the conflict warning.
	assert.False(t, allowed["chrome-policy"])
	assert.False(t, allowed["chrome-policy-file"])
	// The flags that genuinely apply per-lease stay allowed.
	assert.True(t, allowed["pool-id"])
	assert.True(t, allowed["name"])
	assert.True(t, allowed["start-replay"])
	assert.True(t, allowed["tag"])
}

func TestBrowsersList_WithTags_PassesParamAndShowsName(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserListParams
	fake := &FakeBrowsersService{
		ListFunc: func(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.BrowserListResponse], error) {
			captured = query
			return &pagination.PageTokenPagination[kernel.BrowserListResponse]{Items: []kernel.BrowserListResponse{
				{SessionID: "sess-1", Name: "alpha"},
			}}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.List(context.Background(), BrowsersListInput{Tags: map[string]string{"team": "backend"}})

	assert.NoError(t, err)
	assert.Equal(t, "backend", captured.Tags["team"])

	// The Name column is populated.
	out := outBuf.String()
	assert.Contains(t, out, "alpha")
}

func TestBrowsersGet_ShowsNameAndTags(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			// Lookup works by id or name; echo it back.
			return &kernel.BrowserGetResponse{
				SessionID: "sess-1",
				CdpWsURL:  "ws://cdp-1",
				Name:      "my-session",
				Tags:      kernel.Tags{"env": "prod"},
			}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.Get(context.Background(), BrowsersGetInput{Identifier: "my-session"})

	assert.NoError(t, err)
	out := outBuf.String()
	assert.Contains(t, out, "my-session")
	assert.Contains(t, out, "Tags")
	assert.Contains(t, out, "env=prod")
}

func TestParseKeyValueSpecs(t *testing.T) {
	tags, malformed := parseKeyValueSpecs([]string{"team=backend", "env=staging", "bad", "=novalue", "k=v=w"})

	assert.Equal(t, map[string]string{"team": "backend", "env": "staging", "k": "v=w"}, tags)
	assert.Equal(t, []string{"bad", "=novalue"}, malformed)
}

// tagsCmdWithArgs builds a command with a StringArray --tag flag and parses the
// given args through pflag, so cmd.Flags().Changed("tag") reflects real
// command-line usage (the default-value injection pattern would leave Changed
// false and not exercise the provided signal).
func tagsCmdWithArgs(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	cmd.Flags().StringArray("tag", nil, "")
	require.NoError(t, cmd.Flags().Parse(args))
	return cmd
}

func TestTagsFromFlag_WarnsOnMalformed(t *testing.T) {
	setupStdoutCapture(t)

	cmd := tagsCmdWithArgs(t, "--tag=team=backend", "--tag=oops", "--tag=env=staging")

	tags, provided := tagsFromFlag(cmd, "tag")

	assert.True(t, provided)
	assert.Equal(t, map[string]string{"team": "backend", "env": "staging"}, tags)
	assert.Contains(t, outBuf.String(), "Ignoring malformed tag: oops")
}

func TestTagsFromFlag_NotProvided_ReportsFalse(t *testing.T) {
	cmd := tagsCmdWithArgs(t)

	tags, provided := tagsFromFlag(cmd, "tag")

	assert.False(t, provided)
	assert.Nil(t, tags)
}

func TestTagsFromFlag_AllMalformed_ReportsProvidedWithNoTags(t *testing.T) {
	setupStdoutCapture(t)

	cmd := tagsCmdWithArgs(t, "--tag=foo")

	tags, provided := tagsFromFlag(cmd, "tag")

	assert.True(t, provided)
	assert.Empty(t, tags)
	assert.Contains(t, outBuf.String(), "Ignoring malformed tag: foo")
}

// Regression (PR #186 review): an empty `--tag=` leaves pflag's StringArray
// slice empty while marking the flag Changed. tagsFromFlag must report it as
// provided so the update path rejects a lone `--tag=` and `--tag= --clear-tags`
// instead of silently ignoring them — matching the prior Changed("tag") signal.
func TestTagsFromFlag_EmptyValue_ReportsProvided(t *testing.T) {
	setupStdoutCapture(t)

	cmd := tagsCmdWithArgs(t, "--tag=")

	tags, provided := tagsFromFlag(cmd, "tag")

	assert.True(t, provided)
	assert.Empty(t, tags)
	assert.NotContains(t, outBuf.String(), "Ignoring malformed tag")
}

func TestBrowsersGet_JSONOutput_IncludesNameAndTags(t *testing.T) {
	setupStdoutCapture(t)
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = oldStdout })

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			// Unmarshal so RawJSON() (used by the json output path) is populated.
			jsonData := `{"session_id":"sess-json","cdp_ws_url":"ws://cdp","name":"my-session","tags":{"env":"prod"},"created_at":"2024-01-01T00:00:00Z","headless":false,"stealth":false,"timeout_seconds":60}`
			var resp kernel.BrowserGetResponse
			if err := json.Unmarshal([]byte(jsonData), &resp); err != nil {
				t.Fatalf("failed to unmarshal test response: %v", err)
			}
			return &resp, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.Get(context.Background(), BrowsersGetInput{Identifier: "my-session", Output: "json"})

	w.Close()
	var stdoutBuf bytes.Buffer
	io.Copy(&stdoutBuf, r)

	out := stdoutBuf.String()
	assert.Contains(t, out, "\"name\"")
	assert.Contains(t, out, "my-session")
	assert.Contains(t, out, "\"tags\"")
	assert.Contains(t, out, "prod")
}

func TestBrowsersCreate_PrintsResponse(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			resp := &kernel.BrowserNewResponse{
				SessionID:          "sess-new",
				CdpWsURL:           "ws://cdp-new",
				BrowserLiveViewURL: "http://view-new",
			}
			return resp, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	in := BrowsersCreateInput{
		TimeoutSeconds: 120,
		Stealth:        BoolFlag{Set: true, Value: true},
		Headless:       BoolFlag{Set: true, Value: false},
	}
	_ = b.Create(context.Background(), in)

	out := outBuf.String()
	assert.Contains(t, out, "Session ID")
	assert.Contains(t, out, "sess-new")
	assert.Contains(t, out, "CDP WebSocket URL")
	assert.Contains(t, out, "ws://cdp-new")
	assert.Contains(t, out, "Live View URL")
	assert.Contains(t, out, "http://view-new")
}

func TestBrowsersCreate_WithInvocationID(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			captured = body
			return &kernel.BrowserNewResponse{SessionID: "sess-new", CdpWsURL: "ws://cdp-new"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{
		InvocationID: "invocation-123",
	})
	assert.NoError(t, err)
	assert.True(t, captured.InvocationID.Valid())
	assert.Equal(t, "invocation-123", captured.InvocationID.Value)
}

func TestBrowsersCreate_PrintsErrorOnFailure(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
			return nil, errors.New("create failed")
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.Create(context.Background(), BrowsersCreateInput{})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "create failed")
}

func TestBrowsersDelete_Success(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		DeleteByIDFunc: func(ctx context.Context, id string, opts ...option.RequestOption) error {
			return nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.Delete(context.Background(), BrowsersDeleteInput{Identifier: "any"})

	out := outBuf.String()
	assert.Contains(t, out, "Successfully deleted (or already absent) browser: any")
}

func TestBrowsersDelete_Failure(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		DeleteByIDFunc: func(ctx context.Context, id string, opts ...option.RequestOption) error {
			return errors.New("delete failed")
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.Delete(context.Background(), BrowsersDeleteInput{Identifier: "any"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "delete failed")
}

func TestBrowsersView_ByID_PrintsURL(t *testing.T) {
	// Capture both pterm output and raw stdout
	setupStdoutCapture(t)
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = oldStdout
	})

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{
				SessionID:          "abc",
				BrowserLiveViewURL: "http://live-url",
			}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.View(context.Background(), BrowsersViewInput{Identifier: "abc"})

	// Capture stdout
	w.Close()
	var stdoutBuf bytes.Buffer
	io.Copy(&stdoutBuf, r)

	assert.Contains(t, stdoutBuf.String(), "http://live-url")
}

func TestBrowsersView_NotFound(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}
	err := b.View(context.Background(), BrowsersViewInput{Identifier: "missing"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestBrowsersView_HeadlessBrowser_ShowsWarning(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{
				SessionID:          "abc",
				Headless:           true,
				BrowserLiveViewURL: "",
			}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.View(context.Background(), BrowsersViewInput{Identifier: "abc"})

	out := outBuf.String()
	assert.Contains(t, out, "headless mode")
}

func TestBrowsersView_PrintsErrorOnGetFailure(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return nil, errors.New("get error")
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.View(context.Background(), BrowsersViewInput{Identifier: "any"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "get error")
}

func TestBrowsersGet_PrintsDetails(t *testing.T) {
	setupStdoutCapture(t)

	created := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	leased := time.Date(2031, 6, 7, 8, 9, 10, 0, time.UTC)
	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{
				SessionID:                 "sess-123",
				CdpWsURL:                  "ws://cdp-url",
				BrowserLiveViewURL:        "http://live-view",
				CreatedAt:                 created,
				LeasedAt:                  leased,
				TimeoutSeconds:            300,
				StandbyIdleTimeoutSeconds: 73,
				Headless:                  false,
				Stealth:                   true,
				KioskMode:                 false,
				Viewport:                  shared.BrowserViewport{Width: 1920, Height: 1080, RefreshRate: 25},
				Profile:                   kernel.Profile{ID: "prof-id", Name: "my-profile"},
				Proxy:                     kernel.BrowserProxy{ID: "proxy-123", Name: "my-proxy"},
				Region:                    kernel.BrowserGetResponseRegionEuWest,
			}, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.Get(context.Background(), BrowsersGetInput{Identifier: "sess-123"})

	out := outBuf.String()
	assert.Contains(t, out, "sess-123")
	assert.Contains(t, out, "ws://cdp-url")
	assert.Contains(t, out, "http://live-view")
	assert.Contains(t, out, "300")
	assert.Contains(t, out, "Standby Idle Timeout")
	assert.Contains(t, out, "73 seconds")
	assert.Contains(t, out, "false") // Headless
	assert.Contains(t, out, "true")  // Stealth
	assert.Contains(t, out, "1920x1080@25")
	assert.Contains(t, out, "my-profile")
	assert.Contains(t, out, "my-proxy (proxy-123)")
	assert.Contains(t, out, "eu-west")
	assert.Contains(t, out, "Leased At")
	assert.Contains(t, out, "2031")
}

func TestBrowsersGet_JSONOutput(t *testing.T) {
	// Capture both pterm output and raw stdout
	setupStdoutCapture(t)
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = oldStdout
	})

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			// Unmarshal JSON to populate RawJSON() properly
			jsonData := `{"session_id": "sess-json", "cdp_ws_url": "ws://cdp", "created_at": "2024-01-01T00:00:00Z", "headless": false, "stealth": false, "timeout_seconds": 60}`
			var resp kernel.BrowserGetResponse
			if err := json.Unmarshal([]byte(jsonData), &resp); err != nil {
				t.Fatalf("failed to unmarshal test response: %v", err)
			}
			return &resp, nil
		},
	}
	b := BrowsersCmd{browsers: fake}
	_ = b.Get(context.Background(), BrowsersGetInput{Identifier: "sess-json", Output: "json"})

	// Capture stdout
	w.Close()
	var stdoutBuf bytes.Buffer
	io.Copy(&stdoutBuf, r)

	out := stdoutBuf.String()
	assert.Contains(t, out, "\"session_id\"")
	assert.Contains(t, out, "sess-json")
}

func TestBrowsersGet_UsageDetails(t *testing.T) {
	for _, tt := range []struct {
		name, body    string
		want, missing []string
	}{
		{"live", `{"session_id":"live","usage":{"uptime_ms":54321,"current_memory_bytes":12345678,"peak_memory_bytes":23456789}}`,
			[]string{"Uptime (ms)", "54321", "Current Guest Memory (bytes)", "12345678", "Peak Guest Memory (bytes)", "23456789"}, nil},
		{"deleted", `{"session_id":"deleted","usage_status":"ready","usage":{"uptime_ms":0,"peak_memory_bytes":23456789}}`,
			[]string{"Usage Status", "ready", "Uptime (ms)", "Peak Guest Memory (bytes)", "23456789"}, []string{"Current Guest Memory (bytes)"}},
		{"pending", `{"session_id":"pending","usage_status":"pending"}`,
			[]string{"Usage Status", "pending"}, []string{"Uptime (ms)", "Current Guest Memory (bytes)", "Peak Guest Memory (bytes)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var res kernel.BrowserGetResponse
			require.NoError(t, json.Unmarshal([]byte(tt.body), &res))
			fake := &FakeBrowsersService{GetFunc: func(context.Context, string, kernel.BrowserGetParams, ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
				return &res, nil
			}}
			buf := capturePtermOutput(t)
			require.NoError(t, (BrowsersCmd{browsers: fake}).Get(context.Background(), BrowsersGetInput{Identifier: tt.name}))
			for _, want := range tt.want {
				assert.Contains(t, buf.String(), want)
			}
			for _, missing := range tt.missing {
				assert.NotContains(t, buf.String(), missing)
			}
		})
	}
}

func TestBrowsersGet_NotFound(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}
	err := b.Get(context.Background(), BrowsersGetInput{Identifier: "missing"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestBrowsersGet_Error(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return nil, errors.New("get failed")
		},
	}
	b := BrowsersCmd{browsers: fake}
	err := b.Get(context.Background(), BrowsersGetInput{Identifier: "any"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "get failed")
}

func TestBrowsersGet_WithIncludeCost(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserGetParams
	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			captured = query
			var response kernel.BrowserGetResponse
			require.NoError(t, json.Unmarshal([]byte(`{
				"session_id":"sess-cost",
				"platform":{"os":"macos"},
				"cost":{"status":"provisional","estimated_usage_spend_usd":"1.25","as_of":"2026-01-02T03:04:05Z"}
			}`), &response))
			return &response, nil
		},
	}

	err := (BrowsersCmd{browsers: fake}).Get(context.Background(), BrowsersGetInput{
		Identifier:  "sess-cost",
		IncludeCost: true,
	})
	require.NoError(t, err)
	assert.True(t, captured.IncludeCost.Valid())
	assert.True(t, captured.IncludeCost.Value)
	for _, want := range []string{"Host OS", "macos", "Cost Status", "provisional", "Estimated Usage Spend (USD)", "1.25", "Cost As Of"} {
		assert.Contains(t, outBuf.String(), want)
	}
}

func TestBrowsersGet_WithIncludeDeleted(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserGetParams
	fake := &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			captured = query
			return &kernel.BrowserGetResponse{SessionID: "sess-123"}, nil
		},
	}

	b := BrowsersCmd{browsers: fake}
	err := b.Get(context.Background(), BrowsersGetInput{
		Identifier:     "sess-123",
		IncludeDeleted: true,
	})
	assert.NoError(t, err)
	assert.True(t, captured.IncludeDeleted.Valid())
	assert.True(t, captured.IncludeDeleted.Value)
}

// --- Fakes for sub-services ---

type FakeReplaysService struct {
	ListFunc     func(ctx context.Context, id string, opts ...option.RequestOption) (*[]kernel.BrowserReplayListResponse, error)
	DownloadFunc func(ctx context.Context, replayID string, query kernel.BrowserReplayDownloadParams, opts ...option.RequestOption) (*http.Response, error)
	StartFunc    func(ctx context.Context, id string, body kernel.BrowserReplayStartParams, opts ...option.RequestOption) (*kernel.BrowserReplayStartResponse, error)
	StopFunc     func(ctx context.Context, replayID string, body kernel.BrowserReplayStopParams, opts ...option.RequestOption) error
}

func (f *FakeReplaysService) List(ctx context.Context, id string, opts ...option.RequestOption) (*[]kernel.BrowserReplayListResponse, error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, id, opts...)
	}
	empty := []kernel.BrowserReplayListResponse{}
	return &empty, nil
}
func (f *FakeReplaysService) Download(ctx context.Context, replayID string, query kernel.BrowserReplayDownloadParams, opts ...option.RequestOption) (*http.Response, error) {
	if f.DownloadFunc != nil {
		return f.DownloadFunc(ctx, replayID, query, opts...)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
}
func (f *FakeReplaysService) Start(ctx context.Context, id string, body kernel.BrowserReplayStartParams, opts ...option.RequestOption) (*kernel.BrowserReplayStartResponse, error) {
	if f.StartFunc != nil {
		return f.StartFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserReplayStartResponse{ReplayID: "r-1", ReplayViewURL: "http://view", StartedAt: time.Now()}, nil
}
func (f *FakeReplaysService) Stop(ctx context.Context, replayID string, body kernel.BrowserReplayStopParams, opts ...option.RequestOption) error {
	if f.StopFunc != nil {
		return f.StopFunc(ctx, replayID, body, opts...)
	}
	return nil
}

type FakeFSService struct {
	NewDirectoryFunc       func(ctx context.Context, id string, body kernel.BrowserFNewDirectoryParams, opts ...option.RequestOption) error
	DeleteDirectoryFunc    func(ctx context.Context, id string, body kernel.BrowserFDeleteDirectoryParams, opts ...option.RequestOption) error
	DeleteFileFunc         func(ctx context.Context, id string, body kernel.BrowserFDeleteFileParams, opts ...option.RequestOption) error
	DownloadDirZipFunc     func(ctx context.Context, id string, query kernel.BrowserFDownloadDirZipParams, opts ...option.RequestOption) (*http.Response, error)
	FileInfoFunc           func(ctx context.Context, id string, query kernel.BrowserFFileInfoParams, opts ...option.RequestOption) (*kernel.BrowserFFileInfoResponse, error)
	ListFilesFunc          func(ctx context.Context, id string, query kernel.BrowserFListFilesParams, opts ...option.RequestOption) (*[]kernel.BrowserFListFilesResponse, error)
	MoveFunc               func(ctx context.Context, id string, body kernel.BrowserFMoveParams, opts ...option.RequestOption) error
	ReadFileFunc           func(ctx context.Context, id string, query kernel.BrowserFReadFileParams, opts ...option.RequestOption) (*http.Response, error)
	SetFilePermissionsFunc func(ctx context.Context, id string, body kernel.BrowserFSetFilePermissionsParams, opts ...option.RequestOption) error
	UploadFunc             func(ctx context.Context, id string, body kernel.BrowserFUploadParams, opts ...option.RequestOption) error
	UploadZipFunc          func(ctx context.Context, id string, body kernel.BrowserFUploadZipParams, opts ...option.RequestOption) error
	WriteFileFunc          func(ctx context.Context, id string, contents io.Reader, body kernel.BrowserFWriteFileParams, opts ...option.RequestOption) error
}

func (f *FakeFSService) NewDirectory(ctx context.Context, id string, body kernel.BrowserFNewDirectoryParams, opts ...option.RequestOption) error {
	if f.NewDirectoryFunc != nil {
		return f.NewDirectoryFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) DeleteDirectory(ctx context.Context, id string, body kernel.BrowserFDeleteDirectoryParams, opts ...option.RequestOption) error {
	if f.DeleteDirectoryFunc != nil {
		return f.DeleteDirectoryFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) DeleteFile(ctx context.Context, id string, body kernel.BrowserFDeleteFileParams, opts ...option.RequestOption) error {
	if f.DeleteFileFunc != nil {
		return f.DeleteFileFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) DownloadDirZip(ctx context.Context, id string, query kernel.BrowserFDownloadDirZipParams, opts ...option.RequestOption) (*http.Response, error) {
	if f.DownloadDirZipFunc != nil {
		return f.DownloadDirZipFunc(ctx, id, query, opts...)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/zip"}}, Body: io.NopCloser(strings.NewReader("zip"))}, nil
}
func (f *FakeFSService) FileInfo(ctx context.Context, id string, query kernel.BrowserFFileInfoParams, opts ...option.RequestOption) (*kernel.BrowserFFileInfoResponse, error) {
	if f.FileInfoFunc != nil {
		return f.FileInfoFunc(ctx, id, query, opts...)
	}
	return &kernel.BrowserFFileInfoResponse{Path: query.Path, Name: "name", Mode: "-rw-r--r--", IsDir: false, SizeBytes: 5, ModTime: time.Unix(0, 0)}, nil
}
func (f *FakeFSService) ListFiles(ctx context.Context, id string, query kernel.BrowserFListFilesParams, opts ...option.RequestOption) (*[]kernel.BrowserFListFilesResponse, error) {
	if f.ListFilesFunc != nil {
		return f.ListFilesFunc(ctx, id, query, opts...)
	}
	files := []kernel.BrowserFListFilesResponse{{Name: "f1", Path: "/f1", Mode: "-rw-r--r--", SizeBytes: 1, ModTime: time.Unix(0, 0)}}
	return &files, nil
}
func (f *FakeFSService) Move(ctx context.Context, id string, body kernel.BrowserFMoveParams, opts ...option.RequestOption) error {
	if f.MoveFunc != nil {
		return f.MoveFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) ReadFile(ctx context.Context, id string, query kernel.BrowserFReadFileParams, opts ...option.RequestOption) (*http.Response, error) {
	if f.ReadFileFunc != nil {
		return f.ReadFileFunc(ctx, id, query, opts...)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader("content"))}, nil
}
func (f *FakeFSService) SetFilePermissions(ctx context.Context, id string, body kernel.BrowserFSetFilePermissionsParams, opts ...option.RequestOption) error {
	if f.SetFilePermissionsFunc != nil {
		return f.SetFilePermissionsFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) Upload(ctx context.Context, id string, body kernel.BrowserFUploadParams, opts ...option.RequestOption) error {
	if f.UploadFunc != nil {
		return f.UploadFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) UploadZip(ctx context.Context, id string, body kernel.BrowserFUploadZipParams, opts ...option.RequestOption) error {
	if f.UploadZipFunc != nil {
		return f.UploadZipFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeFSService) WriteFile(ctx context.Context, id string, contents io.Reader, body kernel.BrowserFWriteFileParams, opts ...option.RequestOption) error {
	if f.WriteFileFunc != nil {
		return f.WriteFileFunc(ctx, id, contents, body, opts...)
	}
	return nil
}

type FakeProcessService struct {
	ExecFunc         func(ctx context.Context, id string, body kernel.BrowserProcessExecParams, opts ...option.RequestOption) (*kernel.BrowserProcessExecResponse, error)
	KillFunc         func(ctx context.Context, processID string, params kernel.BrowserProcessKillParams, opts ...option.RequestOption) (*kernel.BrowserProcessKillResponse, error)
	ResizeFunc       func(ctx context.Context, processID string, params kernel.BrowserProcessResizeParams, opts ...option.RequestOption) (*kernel.BrowserProcessResizeResponse, error)
	SpawnFunc        func(ctx context.Context, id string, body kernel.BrowserProcessSpawnParams, opts ...option.RequestOption) (*kernel.BrowserProcessSpawnResponse, error)
	StatusFunc       func(ctx context.Context, processID string, query kernel.BrowserProcessStatusParams, opts ...option.RequestOption) (*kernel.BrowserProcessStatusResponse, error)
	StdinFunc        func(ctx context.Context, processID string, params kernel.BrowserProcessStdinParams, opts ...option.RequestOption) (*kernel.BrowserProcessStdinResponse, error)
	StdoutStreamFunc func(ctx context.Context, processID string, query kernel.BrowserProcessStdoutStreamParams, opts ...option.RequestOption) *ssestream.Stream[kernel.BrowserProcessStdoutStreamResponse]
}

func (f *FakeProcessService) Exec(ctx context.Context, id string, body kernel.BrowserProcessExecParams, opts ...option.RequestOption) (*kernel.BrowserProcessExecResponse, error) {
	if f.ExecFunc != nil {
		return f.ExecFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserProcessExecResponse{ExitCode: 0, DurationMs: 10}, nil
}
func (f *FakeProcessService) Kill(ctx context.Context, processID string, params kernel.BrowserProcessKillParams, opts ...option.RequestOption) (*kernel.BrowserProcessKillResponse, error) {
	if f.KillFunc != nil {
		return f.KillFunc(ctx, processID, params, opts...)
	}
	return &kernel.BrowserProcessKillResponse{Ok: true}, nil
}
func (f *FakeProcessService) Resize(ctx context.Context, processID string, params kernel.BrowserProcessResizeParams, opts ...option.RequestOption) (*kernel.BrowserProcessResizeResponse, error) {
	if f.ResizeFunc != nil {
		return f.ResizeFunc(ctx, processID, params, opts...)
	}
	return &kernel.BrowserProcessResizeResponse{Ok: true}, nil
}
func (f *FakeProcessService) Spawn(ctx context.Context, id string, body kernel.BrowserProcessSpawnParams, opts ...option.RequestOption) (*kernel.BrowserProcessSpawnResponse, error) {
	if f.SpawnFunc != nil {
		return f.SpawnFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserProcessSpawnResponse{ProcessID: "proc-1", Pid: 123, StartedAt: time.Now()}, nil
}
func (f *FakeProcessService) Status(ctx context.Context, processID string, query kernel.BrowserProcessStatusParams, opts ...option.RequestOption) (*kernel.BrowserProcessStatusResponse, error) {
	if f.StatusFunc != nil {
		return f.StatusFunc(ctx, processID, query, opts...)
	}
	return &kernel.BrowserProcessStatusResponse{State: kernel.BrowserProcessStatusResponseStateRunning, CPUPct: 1.5, MemBytes: 2048, ExitCode: 0}, nil
}
func (f *FakeProcessService) Stdin(ctx context.Context, processID string, params kernel.BrowserProcessStdinParams, opts ...option.RequestOption) (*kernel.BrowserProcessStdinResponse, error) {
	if f.StdinFunc != nil {
		return f.StdinFunc(ctx, processID, params, opts...)
	}
	return &kernel.BrowserProcessStdinResponse{WrittenBytes: int64(len(params.DataB64))}, nil
}
func (f *FakeProcessService) StdoutStreamStreaming(ctx context.Context, processID string, query kernel.BrowserProcessStdoutStreamParams, opts ...option.RequestOption) *ssestream.Stream[kernel.BrowserProcessStdoutStreamResponse] {
	if f.StdoutStreamFunc != nil {
		return f.StdoutStreamFunc(ctx, processID, query, opts...)
	}
	return makeStream([]kernel.BrowserProcessStdoutStreamResponse{{Stream: kernel.BrowserProcessStdoutStreamResponseStreamStdout, DataB64: "aGVsbG8=", Event: ""}, {Event: "exit", ExitCode: 0}})
}

type FakeLogService struct {
	StreamFunc func(ctx context.Context, id string, query kernel.BrowserLogStreamParams, opts ...option.RequestOption) *ssestream.Stream[shared.LogEvent]
}

func (f *FakeLogService) StreamStreaming(ctx context.Context, id string, query kernel.BrowserLogStreamParams, opts ...option.RequestOption) *ssestream.Stream[shared.LogEvent] {
	if f.StreamFunc != nil {
		return f.StreamFunc(ctx, id, query, opts...)
	}
	now := time.Now()
	return makeStream([]shared.LogEvent{{Message: "m1", Timestamp: now}, {Message: "m2", Timestamp: now}})
}

// --- Helpers for SSE streams ---

type testDecoder struct {
	data [][]byte
	idx  int
}

func (d *testDecoder) Event() ssestream.Event { return ssestream.Event{Data: d.data[d.idx-1]} }
func (d *testDecoder) Next() bool {
	if d.idx >= len(d.data) {
		return false
	}
	d.idx++
	return true
}
func (d *testDecoder) Close() error { return nil }
func (d *testDecoder) Err() error   { return nil }

func makeStream[T any](vals []T) *ssestream.Stream[T] {
	var events [][]byte
	for _, v := range vals {
		b, _ := json.Marshal(v)
		events = append(events, b)
	}
	return ssestream.NewStream[T](&testDecoder{data: events}, nil)
}

// --- Fake for Computer ---

type FakeComputerService struct {
	BatchFunc               func(ctx context.Context, id string, body kernel.BrowserComputerBatchParams, opts ...option.RequestOption) error
	ClickMouseFunc          func(ctx context.Context, id string, body kernel.BrowserComputerClickMouseParams, opts ...option.RequestOption) error
	GetMousePositionFunc    func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserComputerGetMousePositionResponse, error)
	MoveMouseFunc           func(ctx context.Context, id string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) error
	CaptureScreenshotFunc   func(ctx context.Context, id string, body kernel.BrowserComputerCaptureScreenshotParams, opts ...option.RequestOption) (*http.Response, error)
	PressKeyFunc            func(ctx context.Context, id string, body kernel.BrowserComputerPressKeyParams, opts ...option.RequestOption) error
	ScrollFunc              func(ctx context.Context, id string, body kernel.BrowserComputerScrollParams, opts ...option.RequestOption) error
	DragMouseFunc           func(ctx context.Context, id string, body kernel.BrowserComputerDragMouseParams, opts ...option.RequestOption) error
	TypeTextFunc            func(ctx context.Context, id string, body kernel.BrowserComputerTypeTextParams, opts ...option.RequestOption) error
	SetCursorVisibilityFunc func(ctx context.Context, id string, body kernel.BrowserComputerSetCursorVisibilityParams, opts ...option.RequestOption) (*kernel.BrowserComputerSetCursorVisibilityResponse, error)
	ReadClipboardFunc       func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserComputerReadClipboardResponse, error)
	WriteClipboardFunc      func(ctx context.Context, id string, body kernel.BrowserComputerWriteClipboardParams, opts ...option.RequestOption) error
}

func (f *FakeComputerService) Batch(ctx context.Context, id string, body kernel.BrowserComputerBatchParams, opts ...option.RequestOption) error {
	if f.BatchFunc != nil {
		return f.BatchFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) ClickMouse(ctx context.Context, id string, body kernel.BrowserComputerClickMouseParams, opts ...option.RequestOption) error {
	if f.ClickMouseFunc != nil {
		return f.ClickMouseFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) GetMousePosition(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserComputerGetMousePositionResponse, error) {
	if f.GetMousePositionFunc != nil {
		return f.GetMousePositionFunc(ctx, id, opts...)
	}
	return &kernel.BrowserComputerGetMousePositionResponse{X: 100, Y: 200}, nil
}
func (f *FakeComputerService) MoveMouse(ctx context.Context, id string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) error {
	if f.MoveMouseFunc != nil {
		return f.MoveMouseFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) CaptureScreenshot(ctx context.Context, id string, body kernel.BrowserComputerCaptureScreenshotParams, opts ...option.RequestOption) (*http.Response, error) {
	if f.CaptureScreenshotFunc != nil {
		return f.CaptureScreenshotFunc(ctx, id, body, opts...)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("pngdata"))}, nil
}

func (f *FakeComputerService) PressKey(ctx context.Context, id string, body kernel.BrowserComputerPressKeyParams, opts ...option.RequestOption) error {
	if f.PressKeyFunc != nil {
		return f.PressKeyFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) Scroll(ctx context.Context, id string, body kernel.BrowserComputerScrollParams, opts ...option.RequestOption) error {
	if f.ScrollFunc != nil {
		return f.ScrollFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) DragMouse(ctx context.Context, id string, body kernel.BrowserComputerDragMouseParams, opts ...option.RequestOption) error {
	if f.DragMouseFunc != nil {
		return f.DragMouseFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) TypeText(ctx context.Context, id string, body kernel.BrowserComputerTypeTextParams, opts ...option.RequestOption) error {
	if f.TypeTextFunc != nil {
		return f.TypeTextFunc(ctx, id, body, opts...)
	}
	return nil
}
func (f *FakeComputerService) SetCursorVisibility(ctx context.Context, id string, body kernel.BrowserComputerSetCursorVisibilityParams, opts ...option.RequestOption) (*kernel.BrowserComputerSetCursorVisibilityResponse, error) {
	if f.SetCursorVisibilityFunc != nil {
		return f.SetCursorVisibilityFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserComputerSetCursorVisibilityResponse{}, nil
}
func (f *FakeComputerService) ReadClipboard(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserComputerReadClipboardResponse, error) {
	if f.ReadClipboardFunc != nil {
		return f.ReadClipboardFunc(ctx, id, opts...)
	}
	return &kernel.BrowserComputerReadClipboardResponse{}, nil
}
func (f *FakeComputerService) WriteClipboard(ctx context.Context, id string, body kernel.BrowserComputerWriteClipboardParams, opts ...option.RequestOption) error {
	if f.WriteClipboardFunc != nil {
		return f.WriteClipboardFunc(ctx, id, body, opts...)
	}
	return nil
}

// --- Tests for Logs ---

// newFakeBrowsersServiceWithSimpleGet returns a FakeBrowsersService with a GetFunc that returns a browser with SessionID "id".
func newFakeBrowsersServiceWithSimpleGet() *FakeBrowsersService {
	return &FakeBrowsersService{
		GetFunc: func(ctx context.Context, id string, query kernel.BrowserGetParams, opts ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			return &kernel.BrowserGetResponse{SessionID: "id"}, nil
		},
	}
}

func TestBrowsersLogsStream_PrintsEvents(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, logs: &FakeLogService{}}
	_ = b.LogsStream(context.Background(), BrowsersLogsStreamInput{Identifier: "id", Source: string(kernel.BrowserLogStreamParamsSourcePath), Follow: BoolFlag{Set: true, Value: true}, Path: "/var/log.txt"})
	out := outBuf.String()
	assert.Contains(t, out, "m1")
	assert.Contains(t, out, "m2")
}

// --- Tests for Replays ---

func TestBrowsersReplaysList_PrintsRows(t *testing.T) {
	setupStdoutCapture(t)
	created := time.Unix(0, 0)
	replays := []kernel.BrowserReplayListResponse{{ReplayID: "r1", StartedAt: created, FinishedAt: created, ReplayViewURL: "http://v"}}
	fake := &FakeReplaysService{ListFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*[]kernel.BrowserReplayListResponse, error) {
		return &replays, nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, replays: fake}
	_ = b.ReplaysList(context.Background(), BrowsersReplaysListInput{Identifier: "id"})
	out := outBuf.String()
	assert.Contains(t, out, "r1")
	assert.Contains(t, out, "http://v")
}

func TestBrowsersReplaysStart_PrintsInfo(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeReplaysService{StartFunc: func(ctx context.Context, id string, body kernel.BrowserReplayStartParams, opts ...option.RequestOption) (*kernel.BrowserReplayStartResponse, error) {
		return &kernel.BrowserReplayStartResponse{ReplayID: "rid", ReplayViewURL: "http://view", StartedAt: time.Unix(0, 0)}, nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, replays: fake}
	_ = b.ReplaysStart(context.Background(), BrowsersReplaysStartInput{Identifier: "id", Framerate: 30, MaxDurationSeconds: 60})
	out := outBuf.String()
	assert.Contains(t, out, "rid")
	assert.Contains(t, out, "http://view")
}

func TestBrowsersReplaysStop_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeReplaysService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, replays: fake}
	_ = b.ReplaysStop(context.Background(), BrowsersReplaysStopInput{Identifier: "id", ReplayID: "rid"})
	out := outBuf.String()
	assert.Contains(t, out, "Stopped replay rid")
}

func TestBrowsersReplaysDownload_SavesFile(t *testing.T) {
	setupStdoutCapture(t)
	dir := t.TempDir()
	outPath := filepath.Join(dir, "replay.mp4")
	fake := &FakeReplaysService{DownloadFunc: func(ctx context.Context, replayID string, query kernel.BrowserReplayDownloadParams, opts ...option.RequestOption) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"video/mp4"}}, Body: io.NopCloser(strings.NewReader("mp4data"))}, nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, replays: fake}
	_ = b.ReplaysDownload(context.Background(), BrowsersReplaysDownloadInput{Identifier: "id", ReplayID: "rid", Output: outPath})
	data, err := os.ReadFile(outPath)
	assert.NoError(t, err)
	assert.Equal(t, "mp4data", string(data))
}

// --- Tests for Process ---

func TestBrowsersProcessExec_PrintsSummary(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessExec(context.Background(), BrowsersProcessExecInput{Identifier: "id", Command: "echo"})
	out := outBuf.String()
	assert.Contains(t, out, "Exit Code")
	assert.Contains(t, out, "Duration")
}

func TestBrowsersProcessExec_MapsEnv(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{
		ExecFunc: func(ctx context.Context, id string, body kernel.BrowserProcessExecParams, opts ...option.RequestOption) (*kernel.BrowserProcessExecResponse, error) {
			assert.Equal(t, "id", id)
			assert.Equal(t, map[string]string{"FOO": "bar", "HELLO": "world"}, body.Env)
			return &kernel.BrowserProcessExecResponse{ExitCode: 0, DurationMs: 10}, nil
		},
	}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	err := b.ProcessExec(context.Background(), BrowsersProcessExecInput{
		Identifier: "id",
		Command:    "env",
		Env:        []string{"FOO=bar", "HELLO=world"},
	})
	assert.NoError(t, err)
}

func TestBrowsersProcessExec_NonzeroExit(t *testing.T) {
	for _, output := range []string{"", "json"} {
		t.Run("output="+output, func(t *testing.T) {
			setupStdoutCapture(t)
			fake := &FakeProcessService{
				ExecFunc: func(ctx context.Context, id string, body kernel.BrowserProcessExecParams, opts ...option.RequestOption) (*kernel.BrowserProcessExecResponse, error) {
					assert.Equal(t, "my-browser", id)
					return &kernel.BrowserProcessExecResponse{ExitCode: 3}, nil
				},
			}
			b := BrowsersCmd{process: fake}
			err := b.ProcessExec(context.Background(), BrowsersProcessExecInput{Identifier: "my-browser", Command: "false", Output: output})
			require.EqualError(t, err, "process exited with code 3")
			var silent interface{ Silent() bool }
			require.ErrorAs(t, err, &silent)
			assert.True(t, silent.Silent())
		})
	}
}

func TestBrowsersProcessSpawn_PrintsInfo(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessSpawn(context.Background(), BrowsersProcessSpawnInput{Identifier: "id", Command: "sleep"})
	out := outBuf.String()
	assert.Contains(t, out, "Process ID")
	assert.Contains(t, out, "PID")
}

func TestBrowsersProcessSpawn_MapsTTYAndEnv(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{
		SpawnFunc: func(ctx context.Context, id string, body kernel.BrowserProcessSpawnParams, opts ...option.RequestOption) (*kernel.BrowserProcessSpawnResponse, error) {
			assert.Equal(t, "id", id)
			assert.True(t, body.AllocateTty.Valid())
			assert.True(t, body.AllocateTty.Value)
			assert.True(t, body.Cols.Valid())
			assert.Equal(t, int64(120), body.Cols.Value)
			assert.True(t, body.Rows.Valid())
			assert.Equal(t, int64(40), body.Rows.Value)
			assert.Equal(t, map[string]string{"FOO": "bar"}, body.Env)
			return &kernel.BrowserProcessSpawnResponse{ProcessID: "proc-1", Pid: 123, StartedAt: time.Now()}, nil
		},
	}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	err := b.ProcessSpawn(context.Background(), BrowsersProcessSpawnInput{
		Identifier:  "id",
		Command:     "bash",
		AllocateTTY: BoolFlag{Set: true, Value: true},
		Cols:        120,
		Rows:        40,
		Env:         []string{"FOO=bar"},
	})
	assert.NoError(t, err)
}

func TestBrowsersProcessKill_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessKill(context.Background(), BrowsersProcessKillInput{Identifier: "id", ProcessID: "proc", Signal: "TERM"})
	out := outBuf.String()
	assert.Contains(t, out, "Sent TERM to process proc")
}

func TestBrowsersProcessStatus_PrintsFields(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessStatus(context.Background(), BrowsersProcessStatusInput{Identifier: "id", ProcessID: "proc"})
	out := outBuf.String()
	assert.Contains(t, out, "State")
	assert.Contains(t, out, "CPU %")
	assert.Contains(t, out, "Mem Bytes")
}

func TestBrowsersProcessStdin_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessStdin(context.Background(), BrowsersProcessStdinInput{Identifier: "id", ProcessID: "proc", DataB64: "ZGF0YQ=="})
	out := outBuf.String()
	assert.Contains(t, out, "Wrote to stdin")
}

func TestBrowsersProcessStdoutStream_PrintsExit(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeProcessService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, process: fake}
	_ = b.ProcessStdoutStream(context.Background(), BrowsersProcessStdoutStreamInput{Identifier: "id", ProcessID: "proc"})
	out := outBuf.String()
	assert.Contains(t, out, "process exited with code 0")
}

// --- Tests for FS ---

func TestBrowsersFSNewDirectory_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSNewDirectory(context.Background(), BrowsersFSNewDirInput{Identifier: "id", Path: "/tmp/x"})
	out := outBuf.String()
	assert.Contains(t, out, "Created directory /tmp/x")
}

func TestBrowsersFSDeleteDirectory_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSDeleteDirectory(context.Background(), BrowsersFSDeleteDirInput{Identifier: "id", Path: "/tmp/x"})
	out := outBuf.String()
	assert.Contains(t, out, "Deleted directory /tmp/x")
}

func TestBrowsersFSDeleteFile_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSDeleteFile(context.Background(), BrowsersFSDeleteFileInput{Identifier: "id", Path: "/tmp/file"})
	out := outBuf.String()
	assert.Contains(t, out, "Deleted file /tmp/file")
}

func TestBrowsersFSDownloadDirZip_SavesFile(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "out.zip")
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSDownloadDirZip(context.Background(), BrowsersFSDownloadDirZipInput{Identifier: "id", Path: "/tmp", Output: outPath})
	data, err := os.ReadFile(outPath)
	assert.NoError(t, err)
	assert.Equal(t, "zip", string(data))
}

func TestBrowsersFSFileInfo_PrintsFields(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{FileInfoFunc: func(ctx context.Context, id string, query kernel.BrowserFFileInfoParams, opts ...option.RequestOption) (*kernel.BrowserFFileInfoResponse, error) {
		return &kernel.BrowserFFileInfoResponse{Path: "/tmp/a", Name: "a", Mode: "-rw-r--r--", IsDir: false, SizeBytes: 1, ModTime: time.Unix(0, 0)}, nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSFileInfo(context.Background(), BrowsersFSFileInfoInput{Identifier: "id", Path: "/tmp/a"})
	out := outBuf.String()
	assert.Contains(t, out, "Path")
	assert.Contains(t, out, "/tmp/a")
}

func TestBrowsersFSListFiles_PrintsRows(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSListFiles(context.Background(), BrowsersFSListFilesInput{Identifier: "id", Path: "/"})
	out := outBuf.String()
	assert.Contains(t, out, "f1")
	assert.Contains(t, out, "/f1")
}

func TestBrowsersFSMove_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSMove(context.Background(), BrowsersFSMoveInput{Identifier: "id", SrcPath: "/a", DestPath: "/b"})
	out := outBuf.String()
	assert.Contains(t, out, "Moved /a -> /b")
}

func TestBrowsersFSReadFile_SavesFile(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "file.txt")
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSReadFile(context.Background(), BrowsersFSReadFileInput{Identifier: "id", Path: "/tmp/x", Output: outPath})
	data, err := os.ReadFile(outPath)
	assert.NoError(t, err)
	assert.Equal(t, "content", string(data))
}

func TestBrowsersFSSetPermissions_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSSetPermissions(context.Background(), BrowsersFSSetPermsInput{Identifier: "id", Path: "/tmp/a", Mode: "644"})
	out := outBuf.String()
	assert.Contains(t, out, "Updated permissions for /tmp/a")
}

func TestBrowsersFSUpload_MappingAndDestDir_Success(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserFUploadParams
	fake := &FakeFSService{UploadFunc: func(ctx context.Context, id string, body kernel.BrowserFUploadParams, opts ...option.RequestOption) error {
		captured = body
		return nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	in := BrowsersFSUploadInput{Identifier: "id", Mappings: []struct {
		Local string
		Dest  string
	}{{Local: __writeTempFile(t, "a"), Dest: "/remote/a"}}, DestDir: "/remote/dir", Paths: []string{__writeTempFile(t, "b")}}
	_ = b.FSUpload(context.Background(), in)
	out := outBuf.String()
	assert.Contains(t, out, "Uploaded")
	assert.Equal(t, 2, len(captured.Files))
}

func TestBrowsersFSUploadZip_Success(t *testing.T) {
	setupStdoutCapture(t)
	z := __writeTempFile(t, "zipdata")
	fake := &FakeFSService{UploadZipFunc: func(ctx context.Context, id string, body kernel.BrowserFUploadZipParams, opts ...option.RequestOption) error {
		return nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	_ = b.FSUploadZip(context.Background(), BrowsersFSUploadZipInput{Identifier: "id", ZipPath: z, DestDir: "/dst"})
	out := outBuf.String()
	assert.Contains(t, out, "Uploaded zip")
}

func TestBrowsersFSWriteFile_FromBase64_And_FromInput(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeFSService{WriteFileFunc: func(ctx context.Context, id string, contents io.Reader, body kernel.BrowserFWriteFileParams, opts ...option.RequestOption) error {
		return nil
	}}
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	b := BrowsersCmd{browsers: fakeBrowsers, fs: fake}
	// input mode
	p := __writeTempFile(t, "hello")
	_ = b.FSWriteFile(context.Background(), BrowsersFSWriteFileInput{Identifier: "id", DestPath: "/y", SourcePath: p, Mode: "644"})
	out := outBuf.String()
	assert.Contains(t, out, "Wrote file to /y")
}

// helper to create temp file with contents
func __writeTempFile(t *testing.T, data string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "cli-test-*")
	assert.NoError(t, err)
	_, err = f.WriteString(data)
	assert.NoError(t, err)
	_ = f.Close()
	return f.Name()
}

// --- Tests for Computer ---

func TestBrowsersComputerClickMouse_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerClickMouse(context.Background(), BrowsersComputerClickMouseInput{Identifier: "id", X: 10, Y: 20, NumClicks: 2, Button: string(kernel.BrowserComputerClickMouseParamsButtonLeft), ClickType: string(kernel.BrowserComputerClickMouseParamsClickTypeClick), HoldKeys: []string{"shift"}})
	out := outBuf.String()
	assert.Contains(t, out, "Clicked mouse at (10,20)")
}

func TestBrowsersComputerMoveMouse_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerMoveMouse(context.Background(), BrowsersComputerMoveMouseInput{Identifier: "id", X: 5, Y: 6})
	out := outBuf.String()
	assert.Contains(t, out, "Moved mouse to (5,6)")
}

func TestBrowsersComputerMoveMouse_SmoothFalse(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	var capturedBody kernel.BrowserComputerMoveMouseParams
	fakeComp := &FakeComputerService{
		MoveMouseFunc: func(ctx context.Context, id string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) error {
			capturedBody = body
			return nil
		},
	}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	smooth := false
	_ = b.ComputerMoveMouse(context.Background(), BrowsersComputerMoveMouseInput{Identifier: "id", X: 100, Y: 200, Smooth: &smooth})
	extras := capturedBody.ExtraFields()
	assert.Contains(t, extras, "smooth")
	assert.Equal(t, false, extras["smooth"])
}

func TestBrowsersComputerMoveMouse_DurationMs(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	var capturedBody kernel.BrowserComputerMoveMouseParams
	fakeComp := &FakeComputerService{
		MoveMouseFunc: func(ctx context.Context, id string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) error {
			capturedBody = body
			return nil
		},
	}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	smooth := true
	dur := int64(1500)
	_ = b.ComputerMoveMouse(context.Background(), BrowsersComputerMoveMouseInput{Identifier: "id", X: 100, Y: 200, Smooth: &smooth, DurationMs: &dur})
	extras := capturedBody.ExtraFields()
	assert.Contains(t, extras, "smooth")
	assert.Equal(t, true, extras["smooth"])
	assert.Contains(t, extras, "duration_ms")
	assert.Equal(t, int64(1500), extras["duration_ms"])
}

func TestBrowsersComputerMoveMouse_NoSmoothFlag(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	var capturedBody kernel.BrowserComputerMoveMouseParams
	fakeComp := &FakeComputerService{
		MoveMouseFunc: func(ctx context.Context, id string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) error {
			capturedBody = body
			return nil
		},
	}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerMoveMouse(context.Background(), BrowsersComputerMoveMouseInput{Identifier: "id", X: 100, Y: 200})
	extras := capturedBody.ExtraFields()
	assert.Empty(t, extras)
}

func TestBrowsersComputerDragMouse_SmoothFalse(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	var capturedBody kernel.BrowserComputerDragMouseParams
	fakeComp := &FakeComputerService{
		DragMouseFunc: func(ctx context.Context, id string, body kernel.BrowserComputerDragMouseParams, opts ...option.RequestOption) error {
			capturedBody = body
			return nil
		},
	}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	smooth := false
	_ = b.ComputerDragMouse(context.Background(), BrowsersComputerDragMouseInput{
		Identifier: "id",
		Path:       [][]int64{{100, 200}, {300, 400}},
		Smooth:     &smooth,
	})
	extras := capturedBody.ExtraFields()
	assert.Contains(t, extras, "smooth")
	assert.Equal(t, false, extras["smooth"])
}

func TestBrowsersComputerDragMouse_DurationMs(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	var capturedBody kernel.BrowserComputerDragMouseParams
	fakeComp := &FakeComputerService{
		DragMouseFunc: func(ctx context.Context, id string, body kernel.BrowserComputerDragMouseParams, opts ...option.RequestOption) error {
			capturedBody = body
			return nil
		},
	}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	smooth := true
	dur := int64(3000)
	_ = b.ComputerDragMouse(context.Background(), BrowsersComputerDragMouseInput{
		Identifier: "id",
		Path:       [][]int64{{100, 200}, {300, 400}},
		Smooth:     &smooth,
		DurationMs: &dur,
	})
	extras := capturedBody.ExtraFields()
	assert.Contains(t, extras, "smooth")
	assert.Equal(t, true, extras["smooth"])
	assert.Contains(t, extras, "duration_ms")
	assert.Equal(t, int64(3000), extras["duration_ms"])
}

func TestBrowsersComputerScreenshot_SavesFile(t *testing.T) {
	setupStdoutCapture(t)
	dir := t.TempDir()
	outPath := filepath.Join(dir, "shot.png")
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{CaptureScreenshotFunc: func(ctx context.Context, id string, body kernel.BrowserComputerCaptureScreenshotParams, opts ...option.RequestOption) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("pngDATA"))}, nil
	}}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerScreenshot(context.Background(), BrowsersComputerScreenshotInput{Identifier: "id", X: 0, Y: 0, Width: 10, Height: 10, To: outPath})
	data, err := os.ReadFile(outPath)
	assert.NoError(t, err)
	assert.Equal(t, "pngDATA", string(data))
}

func TestBrowsersComputerPressKey_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerPressKey(context.Background(), BrowsersComputerPressKeyInput{Identifier: "id", Keys: []string{"Return", "Shift"}, Duration: 25, HoldKeys: []string{"Ctrl"}})
	out := outBuf.String()
	assert.Contains(t, out, "Pressed keys: Return,Shift")
}

func TestBrowsersComputerScroll_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	_ = b.ComputerScroll(context.Background(), BrowsersComputerScrollInput{Identifier: "id", X: 100, Y: 200, DeltaY: 120, DeltaYSet: true})
	out := outBuf.String()
	assert.Contains(t, out, "Scrolled at (100,200)")
}

func TestBrowsersComputerDragMouse_PrintsSuccess(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeComp := &FakeComputerService{}
	b := BrowsersCmd{browsers: fakeBrowsers, computer: fakeComp}
	path := [][]int64{{0, 0}, {50, 50}, {100, 100}}
	_ = b.ComputerDragMouse(context.Background(), BrowsersComputerDragMouseInput{Identifier: "id", Path: path, Delay: 50, Button: string(kernel.BrowserComputerDragMouseParamsButtonLeft)})
	out := outBuf.String()
	assert.Contains(t, out, "Dragged mouse over 3 points")
}

func TestParseViewport_ValidFormats(t *testing.T) {
	tests := []struct {
		input       string
		wantWidth   int64
		wantHeight  int64
		wantRefresh int64
	}{
		{"1920x1080@25", 1920, 1080, 25},
		{"2560x1440@10", 2560, 1440, 10},
		{"1024x768@60", 1024, 768, 60},
		{"1920x1080", 1920, 1080, 0},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			w, h, r, err := parseViewport(tt.input)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantWidth, w)
			assert.Equal(t, tt.wantHeight, h)
			assert.Equal(t, tt.wantRefresh, r)
		})
	}
}

func TestParseViewport_InvalidFormats(t *testing.T) {
	tests := []struct {
		input string
		desc  string
	}{
		{"1920", "missing height"},
		{"1920x", "incomplete dimension"},
		{"x1080", "missing width"},
		{"1920x1080@", "missing refresh rate"},
		{"1920x1080@abc", "non-numeric refresh rate"},
		{"abcxdef", "non-numeric dimensions"},
		{"1920x1080@25@30", "too many @ signs"},
	}

	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			_, _, _, err := parseViewport(tt.input)
			assert.Error(t, err)
		})
	}
}

func TestGetAvailableViewports_ReturnsExpectedOptions(t *testing.T) {
	viewports := getAvailableViewports()
	assert.Len(t, viewports, 7)
	assert.Contains(t, viewports, "2560x1440@10")
	assert.Contains(t, viewports, "1920x1080@25")
	assert.Contains(t, viewports, "1920x1200@25")
	assert.Contains(t, viewports, "1440x900@25")
	assert.Contains(t, viewports, "1280x800@60")
	assert.Contains(t, viewports, "1200x800@60")
	assert.Contains(t, viewports, "1024x768@60")
}

func TestBrowsersCreate_WithViewport(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{
		Viewport: "1920x1080@25",
	})

	assert.NoError(t, err)
	assert.Equal(t, int64(1920), captured.Viewport.Width)
	assert.Equal(t, int64(1080), captured.Viewport.Height)
	assert.True(t, captured.Viewport.RefreshRate.Valid())
	assert.Equal(t, int64(25), captured.Viewport.RefreshRate.Value)
}

func TestBrowsersCreate_WithViewportNoRefreshRate(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{
		Viewport: "1920x1080",
	})

	assert.NoError(t, err)
	assert.Equal(t, int64(1920), captured.Viewport.Width)
	assert.Equal(t, int64(1080), captured.Viewport.Height)
	assert.False(t, captured.Viewport.RefreshRate.Valid())
}

func TestBrowsersCreate_WithStartURL(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{
		StartURL: "https://example.com",
	})

	assert.NoError(t, err)
	assert.True(t, captured.StartURL.Valid())
	assert.Equal(t, "https://example.com", captured.StartURL.Value)
}

func TestBrowsersCreate_RejectsStartURLFlagToken(t *testing.T) {
	called := false
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		called = true
		return &kernel.BrowserNewResponse{}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{
		StartURL: "--headless",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--start-url requires a URL value")
	assert.False(t, called)
}

func TestBrowsersCreate_WithLocation(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		var resp kernel.BrowserNewResponse
		require.NoError(t, json.Unmarshal([]byte(`{"session_id":"session123","cdp_ws_url":"ws://example","location":{"timezone":"Europe/Berlin","locale":"de-DE","timezone_source":"override","locale_source":"override"}}`), &resp))
		return &resp, nil
	}}
	b := BrowsersCmd{browsers: fake}

	require.NoError(t, b.Create(context.Background(), BrowsersCreateInput{Timezone: "Europe/Berlin", Locale: "de-DE"}))

	raw, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"location":{"locale":"de-DE","timezone":"Europe/Berlin"}`)
	assert.Contains(t, outBuf.String(), "Europe/Berlin (override)")
	assert.Contains(t, outBuf.String(), "de-DE (override)")
}

func TestBrowsersCreate_WithoutLocation_NotSent(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	require.NoError(t, b.Create(context.Background(), BrowsersCreateInput{}))

	raw, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"location"`)
	assert.NotContains(t, outBuf.String(), "Timezone")
}

// A clear flag sends null for that override; an omitted flag leaves it unchanged.
func TestBrowsersUpdate_Location(t *testing.T) {
	tests := []struct {
		name string
		in   BrowsersUpdateInput
		want string
	}{
		{"sets timezone only", BrowsersUpdateInput{Timezone: "America/Los_Angeles", SetTimezone: true}, `{"timezone":"America/Los_Angeles"}`},
		{"sets locale only", BrowsersUpdateInput{Locale: "ja-JP", SetLocale: true}, `{"locale":"ja-JP"}`},
		{"clears timezone", BrowsersUpdateInput{ClearTimezone: true}, `{"timezone":null}`},
		{"clears both", BrowsersUpdateInput{ClearTimezone: true, ClearLocale: true}, `{"locale":null,"timezone":null}`},
		{"clears one and sets the other", BrowsersUpdateInput{ClearTimezone: true, Locale: "fr-FR", SetLocale: true}, `{"locale":"fr-FR","timezone":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)
			fake, captured := captureUpdateParams(t)
			b := BrowsersCmd{browsers: fake}

			tt.in.Identifier = "session123"
			require.NoError(t, b.Update(context.Background(), tt.in))

			raw, err := json.Marshal(*captured)
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"location":`+tt.want)
		})
	}
}

func TestBrowsersUpdate_LocationFlagErrors(t *testing.T) {
	tests := []struct {
		name    string
		in      BrowsersUpdateInput
		wantErr string
	}{
		{"empty timezone", BrowsersUpdateInput{SetTimezone: true}, "--timezone requires a non-empty value; use --clear-timezone to remove the override"},
		{"empty locale", BrowsersUpdateInput{SetLocale: true}, "--locale requires a non-empty value; use --clear-locale to remove the override"},
		{"timezone and clear", BrowsersUpdateInput{Timezone: "Europe/Berlin", SetTimezone: true, ClearTimezone: true}, "cannot specify both --timezone and --clear-timezone"},
		{"locale and clear", BrowsersUpdateInput{Locale: "de-DE", SetLocale: true, ClearLocale: true}, "cannot specify both --locale and --clear-locale"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
				t.Fatal("Update should not be called")
				return nil, nil
			}}
			tt.in.Identifier = "session123"
			assert.EqualError(t, (BrowsersCmd{browsers: fake}).Update(context.Background(), tt.in), tt.wantErr)
		})
	}
}

func TestBrowsersUpdate_OmitLocation_NotSent(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	require.NoError(t, b.Update(context.Background(), BrowsersUpdateInput{Identifier: "session123", Name: "renamed", SetName: true}))

	raw, err := json.Marshal(*captured)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"location"`)
}

// Exercise the flag wiring through the run function and check what reaches the API.
func TestBrowsersUpdateCommand_ClearTimezoneAndSetLocale(t *testing.T) {
	setupStdoutCapture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/browsers/sess-1", r.URL.Path)
		payload, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"location":{"timezone":null,"locale":"de-DE"}}`, string(payload))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"session_id":"sess-1","location":{"timezone":"America/New_York","locale":"de-DE","timezone_source":"default","locale_source":"override"}}`)
	}))
	t.Cleanup(server.Close)
	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	cmd := &cobra.Command{Use: "update"}
	cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
	cmd.Flags().String("timezone", "", "")
	cmd.Flags().Bool("clear-timezone", false, "")
	cmd.Flags().String("locale", "", "")
	cmd.Flags().Bool("clear-locale", false, "")
	addJSONOutputFlag(cmd)
	require.NoError(t, cmd.ParseFlags([]string{"--clear-timezone", "--locale", "de-DE"}))

	require.NoError(t, runBrowsersUpdate(cmd, []string{"sess-1"}))
	assert.Contains(t, outBuf.String(), "Timezone: America/New_York (default)")
	assert.Contains(t, outBuf.String(), "Locale: de-DE (override)")
}

func TestBrowsersBandwidthFlags(t *testing.T) {
	for _, tt := range []struct {
		name    string
		update  bool
		flags   []string
		body    string
		wantErr string
	}{
		{name: "create with both limits", flags: []string{"--bandwidth-download-mbps=50", "--bandwidth-upload-mbps=20"}, body: `{"bandwidth":{"download_mbps":50,"upload_mbps":20}}`},
		{name: "create without limits", body: `{}`},
		{name: "update download only", update: true, flags: []string{"--bandwidth-download-mbps=1"}, body: `{"bandwidth":{"download_mbps":1}}`},
		{name: "reset upload only", update: true, flags: []string{"--bandwidth-upload-mbps=300"}, body: `{"bandwidth":{"upload_mbps":300}}`},
		{name: "update without limits", update: true, flags: []string{"--name=renamed"}, body: `{"name":"renamed"}`},
		{name: "reject explicit zero", flags: []string{"--bandwidth-download-mbps=0"}, wantErr: "invalid --bandwidth-download-mbps value"},
		{name: "reject above maximum", update: true, flags: []string{"--bandwidth-upload-mbps=301"}, wantErr: "invalid --bandwidth-upload-mbps value"},
		{name: "reject a pool by ID", flags: []string{"--pool-id=pool-1", "--bandwidth-download-mbps=50", "--yes"}, wantErr: "require a new browser"},
		{name: "reject a pool by name", flags: []string{"--pool-name=pool", "--bandwidth-upload-mbps=20"}, wantErr: "require a new browser"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)
			command, run := browsersCreateCmd, runBrowsersCreate
			method, path := http.MethodPost, "/browsers"
			var args []string
			if tt.update {
				command, run = browsersUpdateCmd, runBrowsersUpdate
				method, path, args = http.MethodPatch, "/browsers/sess-1", []string{"sess-1"}
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, method, r.Method)
				assert.Equal(t, path, r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tt.body, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"session_id":"sess-1"}`)
			}))
			t.Cleanup(server.Close)
			client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
			cmd := &cobra.Command{Use: command.Use}
			cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
			for _, name := range []string{"bandwidth-download-mbps", "bandwidth-upload-mbps"} {
				def, err := command.Flags().GetInt64(name)
				require.NoError(t, err)
				cmd.Flags().Int64(name, def, "")
			}
			cmd.Flags().String("name", "", "")
			cmd.Flags().String("pool-id", "", "")
			cmd.Flags().String("pool-name", "", "")
			cmd.Flags().Bool("yes", false, "")
			require.NoError(t, cmd.ParseFlags(tt.flags))

			err := run(cmd, args)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Zero(t, calls.Load())
				return
			}
			require.NoError(t, err)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestBrowsersUpdateCommand_ChallengeHandling(t *testing.T) {
	for _, name := range []string{"challenge-handling", "captcha-solver"} {
		flag := browsersUpdateCmd.Flags().Lookup(name)
		require.NotNil(t, flag)
		assert.Equal(t, "true", flag.NoOptDefVal)
	}

	const mismatchWarning = "requested enabled=false, but the browser reports enabled=true"
	for _, tt := range []struct {
		name, body, response string
		args                 []string
	}{
		{"enabled", `{"captcha_solver_enabled":true}`, `{"session_id":"sess-1","captcha_solver":{"enabled":true}}`, []string{"--captcha-solver"}},
		{"disabled", `{"captcha_solver_enabled":false}`, `{"session_id":"sess-1","captcha_solver":{"enabled":false}}`, []string{"--captcha-solver=false"}},
		{"canonical enabled", `{"challenge_handling_enabled":true}`, `{"session_id":"sess-1","challenge_handling":{"enabled":true}}`, []string{"--challenge-handling"}},
		{"canonical false takes precedence", `{"challenge_handling_enabled":false,"proxy":{"mode":"auto"}}`, `{"session_id":"sess-1","challenge_handling":{"enabled":false},"captcha_solver":{"enabled":true}}`, []string{"--challenge-handling=false", "--proxy-mode=auto"}},
		{"not confirmed", `{"name":"new-name","captcha_solver_enabled":false}`, `{"session_id":"sess-1","name":"new-name","captcha_solver":{"enabled":true}}`, []string{"--captcha-solver=false", "--name", "new-name"}},
		{"not confirmed json", `{"captcha_solver_enabled":false}`, `{"session_id":"sess-1","captcha_solver":{"enabled":true}}`, []string{"--captcha-solver=false", "-o", "json"}},
		{"omitted", `{"name":"new-name"}`, `{"session_id":"sess-1","name":"new-name"}`, []string{"--name", "new-name"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			buf := capturePtermOutput(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPatch, r.Method)
				assert.Equal(t, "/browsers/sess-1", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tt.body, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.response)
			}))
			t.Cleanup(server.Close)
			client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
			cmd := &cobra.Command{Use: "update"}
			cmd.SetContext(context.WithValue(context.Background(), util.KernelClientKey, client))
			cmd.Flags().Bool("captcha-solver", false, "")
			cmd.Flags().Bool("challenge-handling", false, "")
			cmd.Flags().String("proxy-mode", "", "")
			cmd.Flags().String("name", "", "")
			addJSONOutputFlag(cmd)
			require.NoError(t, cmd.ParseFlags(tt.args))

			var err error
			var stderr string
			stdout := captureStdout(t, func() {
				stderr = captureStderr(t, func() { err = runBrowsersUpdate(cmd, []string{"sess-1"}) })
			})
			require.NoError(t, err)
			switch tt.name {
			case "enabled":
				assert.Contains(t, buf.String(), "CAPTCHA Solver: true")
				assert.Empty(t, stderr)
			case "disabled":
				assert.Contains(t, buf.String(), "CAPTCHA Solver: false")
				assert.Empty(t, stderr)
			case "canonical enabled":
				assert.Contains(t, buf.String(), "Challenge Handling: true")
				assert.Empty(t, stderr)
			case "canonical false takes precedence":
				assert.Contains(t, buf.String(), "Challenge Handling: false")
				assert.NotContains(t, buf.String(), "CAPTCHA Solver:")
				assert.Empty(t, stderr)
			case "not confirmed":
				// The applied result is still printed, and the mismatch is a warning on stderr.
				assert.Contains(t, buf.String(), "Updated browser sess-1")
				assert.Contains(t, buf.String(), "Name: new-name")
				assert.Contains(t, buf.String(), "CAPTCHA Solver: true")
				assert.NotContains(t, buf.String(), mismatchWarning)
				assert.Contains(t, stderr, mismatchWarning)
			case "not confirmed json":
				var got map[string]any
				require.NoError(t, json.Unmarshal([]byte(stdout), &got), "stdout must be valid JSON: %q", stdout)
				assert.Equal(t, map[string]any{"enabled": true}, got["captcha_solver"])
				assert.Contains(t, stderr, mismatchWarning)
			default:
				assert.NotContains(t, buf.String(), "CAPTCHA Solver:")
				assert.Empty(t, stderr)
			}
		})
	}
}

func TestLocationFlagsRegistered(t *testing.T) {
	for _, path := range [][]string{{"browsers", "create"}, {"browsers", "update"}} {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err)
		assert.NotNil(t, cmd.Flags().Lookup("timezone"))
		assert.NotNil(t, cmd.Flags().Lookup("locale"))
	}
	update, _, err := rootCmd.Find([]string{"browsers", "update"})
	require.NoError(t, err)
	assert.NotNil(t, update.Flags().Lookup("clear-timezone"))
	assert.NotNil(t, update.Flags().Lookup("clear-locale"))
}

func TestBrowsersGet_ShowsLocation(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{
		GetFunc: func(_ context.Context, _ string, _ kernel.BrowserGetParams, _ ...option.RequestOption) (*kernel.BrowserGetResponse, error) {
			var resp kernel.BrowserGetResponse
			err := json.Unmarshal([]byte(`{"session_id":"sess-1","location":{"timezone":"Europe/Berlin","locale":"en-US","timezone_source":"override","locale_source":"default"}}`), &resp)
			require.NoError(t, err)
			return &resp, nil
		},
	}
	b := BrowsersCmd{browsers: fake}

	require.NoError(t, b.Get(context.Background(), BrowsersGetInput{Identifier: "sess-1"}))
	assert.Contains(t, outBuf.String(), "Europe/Berlin (override)")
	assert.Contains(t, outBuf.String(), "en-US (default)")
}

func TestBrowsersCreate_WithTelemetry(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{Telemetry: "all"})

	assert.NoError(t, err)
	assert.True(t, captured.Telemetry.Enabled.Valid())
	assert.True(t, captured.Telemetry.Enabled.Value)
}

func TestBrowsersCreate_WithTelemetryCategories(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{Telemetry: "network,page"})

	assert.NoError(t, err)
	assert.False(t, captured.Telemetry.Enabled.Valid(), "an opt-in selection must omit Enabled so the API captures exactly the listed categories")
	assert.True(t, captured.Telemetry.Browser.Network.Enabled.Valid())
	assert.True(t, captured.Telemetry.Browser.Network.Enabled.Value)
	assert.True(t, captured.Telemetry.Browser.Page.Enabled.Valid())
	assert.True(t, captured.Telemetry.Browser.Page.Enabled.Value)
	assert.False(t, captured.Telemetry.Browser.Console.Enabled.Valid(), "unlisted categories stay omitted")
	assert.False(t, captured.Telemetry.Browser.Interaction.Enabled.Valid(), "unlisted categories stay omitted")
}

func TestBrowsersCreate_WithTelemetryOff(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{Telemetry: "off"})

	assert.NoError(t, err)
	assert.True(t, captured.Telemetry.Enabled.Valid())
	assert.False(t, captured.Telemetry.Enabled.Value)
}

func TestBrowsersCreate_WithoutTelemetry(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserNewParams
	fake := &FakeBrowsersService{NewFunc: func(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (*kernel.BrowserNewResponse, error) {
		captured = body
		return &kernel.BrowserNewResponse{SessionID: "session123", CdpWsURL: "ws://example"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{})

	assert.NoError(t, err)
	assert.False(t, captured.Telemetry.Enabled.Valid())
}

func TestBrowsersCreate_WithInvalidViewport(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Create(context.Background(), BrowsersCreateInput{
		Viewport: "invalid",
	})

	assert.NoError(t, err)
	out := outBuf.String()
	assert.Contains(t, out, "Invalid viewport format")
}

func TestBrowsersUpdate_WithViewportAndForce(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserUpdateParams
	fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
		captured = body
		return &kernel.BrowserUpdateResponse{SessionID: "session123"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Viewport:   "1920x1080@25",
		Force:      true,
	})

	assert.NoError(t, err)
	assert.Equal(t, int64(1920), captured.Viewport.Width)
	assert.Equal(t, int64(1080), captured.Viewport.Height)
	assert.True(t, captured.Viewport.RefreshRate.Valid())
	assert.Equal(t, int64(25), captured.Viewport.RefreshRate.Value)
	assert.True(t, captured.Viewport.Force.Valid())
	assert.True(t, captured.Viewport.Force.Value)
}

func TestBrowsersUpdate_WithViewportNoForce(t *testing.T) {
	setupStdoutCapture(t)
	var captured kernel.BrowserUpdateParams
	fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
		captured = body
		return &kernel.BrowserUpdateResponse{SessionID: "session123"}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Viewport:   "1920x1080@25",
		Force:      false,
	})

	assert.NoError(t, err)
	assert.Equal(t, int64(1920), captured.Viewport.Width)
	assert.Equal(t, int64(1080), captured.Viewport.Height)
	assert.False(t, captured.Viewport.Force.Valid())
}

// --disable-default-proxy and --clear-proxy are older spellings of a proxy mode
// change, so both are sent as the mode the API now takes.
func TestBrowsersUpdate_LegacyProxyFlagsMapToMode(t *testing.T) {
	setupStdoutCapture(t)
	for _, tc := range []struct {
		name string
		in   BrowsersUpdateInput
		want kernel.BrowserProxyMode
	}{
		{"disable default proxy", BrowsersUpdateInput{DisableDefaultProxy: BoolFlag{Set: true, Value: true}}, kernel.BrowserProxyModeDirect},
		{"re-enable default proxy", BrowsersUpdateInput{DisableDefaultProxy: BoolFlag{Set: true, Value: false}}, kernel.BrowserProxyModeAuto},
		{"clear proxy", BrowsersUpdateInput{ClearProxy: true}, kernel.BrowserProxyModeAuto},
		{"deprecated default mode", BrowsersUpdateInput{ProxyMode: "default"}, kernel.BrowserProxyModeDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, captured := captureUpdateParams(t)
			b := BrowsersCmd{browsers: fake}

			tc.in.Identifier = "session123"
			require.NoError(t, b.Update(context.Background(), tc.in))
			assert.Equal(t, tc.want, captured.Proxy.Mode)
		})
	}
}

// A selected proxy and a mode are two ways to say the same thing, so combining
// them is a user error rather than a request the API has to reject.
func TestBrowsersUpdate_ConflictingProxyFlags_Error(t *testing.T) {
	setupStdoutCapture(t)
	for _, tc := range []struct {
		name string
		in   BrowsersUpdateInput
	}{
		{"id and name", BrowsersUpdateInput{ProxyID: "proxy-123", ProxyName: "my-proxy"}},
		{"id and mode", BrowsersUpdateInput{ProxyID: "proxy-123", ProxyMode: "direct"}},
		{"id and clear", BrowsersUpdateInput{ProxyID: "proxy-123", ClearProxy: true}},
		{"mode and disable default", BrowsersUpdateInput{ProxyMode: "direct", DisableDefaultProxy: BoolFlag{Set: true, Value: true}}},
		{"clear and disable default", BrowsersUpdateInput{ClearProxy: true, DisableDefaultProxy: BoolFlag{Set: true, Value: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := BrowsersCmd{browsers: &FakeBrowsersService{}}
			tc.in.Identifier = "session123"
			assert.Error(t, b.Update(context.Background(), tc.in))
		})
	}
}

func TestBrowsersUpdate_UnknownProxyMode_Errors(t *testing.T) {
	setupStdoutCapture(t)
	b := BrowsersCmd{browsers: &FakeBrowsersService{}}

	err := b.Update(context.Background(), BrowsersUpdateInput{Identifier: "session123", ProxyMode: "bogus"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown proxy mode")
}

func TestBrowsersUpdate_ProxyName_Forwarded(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{Identifier: "session123", ProxyName: "my-proxy"})

	require.NoError(t, err)
	assert.Equal(t, "my-proxy", captured.Proxy.Name.Value)
}

func TestBrowsersUpdate_ForceWithoutViewport_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Force:      true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "--force requires --viewport")
}

func TestBrowsersUpdate_ForceWithProxyButNoViewport_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		ProxyID:    "proxy-123",
		Force:      true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "--force requires --viewport")
}

func captureUpdateParams(t *testing.T) (*FakeBrowsersService, *kernel.BrowserUpdateParams) {
	t.Helper()
	captured := &kernel.BrowserUpdateParams{}
	fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
		*captured = body
		return &kernel.BrowserUpdateResponse{
			SessionID: "session123",
			Name:      body.Name.Value,
			Tags:      body.Tags,
			Platform:  kernel.BrowserPlatform{Os: kernel.BrowserOsMacos},
			LeasedAt:  time.Date(2033, 6, 7, 8, 9, 10, 0, time.UTC),
		}, nil
	}}
	return fake, captured
}

func TestBrowsersUpdate_WithName_ForwardsParam(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "new-name",
		SetName:    true,
	})

	assert.NoError(t, err)
	assert.True(t, captured.Name.Valid())
	assert.Equal(t, "new-name", captured.Name.Value)
	assert.Contains(t, outBuf.String(), "Host OS")
	assert.Contains(t, outBuf.String(), "macos")
	assert.Contains(t, outBuf.String(), "Leased At")
	assert.Contains(t, outBuf.String(), "2033")
}

func TestBrowsersUpdate_ClearName_SendsEmptyName(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		ClearName:  true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"name":""`)
}

func TestBrowsersUpdate_WithTags_ReplacesTagSet(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Tags:       map[string]string{"team": "backend", "env": "staging"},
	})

	assert.NoError(t, err)
	assert.Equal(t, "backend", captured.Tags["team"])
	assert.Equal(t, "staging", captured.Tags["env"])
	assert.Len(t, captured.Tags, 2)
}

func TestBrowsersUpdate_ClearTags_SendsEmptyObject(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		ClearTags:  true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"tags":{}`)
}

func TestBrowsersUpdate_NameAndClearName_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "x",
		SetName:    true,
		ClearName:  true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both --name and --clear-name")
}

func TestBrowsersUpdate_TagAndClearTags_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Tags:       map[string]string{"a": "1"},
		ClearTags:  true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both --tag and --clear-tags")
}

func TestBrowsersUpdate_EmptyName_WithoutClear_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "",
		SetName:    true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "use --clear-name")
}

func TestBrowsersUpdate_NameOnly_SatisfiesAtLeastOne(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "renamed",
		SetName:    true,
	})

	assert.NoError(t, err)
	assert.Equal(t, "renamed", captured.Name.Value)
}

func TestBrowsersUpdate_WithStartURL_ForwardsParam(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		StartURL:   "https://example.com",
	})

	assert.NoError(t, err)
	assert.True(t, captured.StartURL.Valid())
	assert.Equal(t, "https://example.com", captured.StartURL.Value)
}

// An omitted --start-url must stay out of the request body so an unrelated
// update (a rename, say) does not renavigate the session.
func TestBrowsersUpdate_OmitStartURL_NotSent(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "new-name",
		SetName:    true,
	})

	assert.NoError(t, err)
	assert.False(t, captured.StartURL.Valid())
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(raw), "start_url")
}

func TestBrowsersUpdate_RejectsStartURLFlagToken(t *testing.T) {
	setupStdoutCapture(t)
	called := false
	fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, idOrName string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
		called = true
		return &kernel.BrowserUpdateResponse{}, nil
	}}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		StartURL:   "--clear-name",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--start-url requires a URL value")
	assert.False(t, called)
}

// --start-url on its own is a complete update, so it must satisfy the
// at-least-one-option guard.
func TestBrowsersUpdate_StartURLOnly_SatisfiesAtLeastOne(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		StartURL:   "https://example.com",
	})

	assert.NoError(t, err)
	assert.Equal(t, "https://example.com", captured.StartURL.Value)
}

func TestBrowsersUpdate_NoOptions_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{Identifier: "session123"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must specify at least one")
}

func TestBrowsersUpdate_NameAndTagsWithProxy_AllForwarded(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:   "session123",
		ProxyID:      "proxy-123",
		Name:         "combo",
		SetName:      true,
		Tags:         map[string]string{"k": "v"},
		TagsProvided: true,
	})

	assert.NoError(t, err)
	assert.Equal(t, "combo", captured.Name.Value)
	assert.Equal(t, "v", captured.Tags["k"])
	assert.Equal(t, "proxy-123", captured.Proxy.ID.Value)
}

// Regression guard: a non-name/non-tags update must omit both fields entirely
// (omit = leave unchanged), never sending an accidental empty name or tags.
func TestBrowsersUpdate_OmitNameAndTags_NotSent(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		ProxyID:    "proxy-123",
	})

	assert.NoError(t, err)
	assert.False(t, captured.Name.Valid())
	assert.Nil(t, captured.Tags)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(raw), `"name"`)
	assert.NotContains(t, string(raw), `"tags"`)
}

func TestBrowsersUpdate_ClearNameWithSetTags_BothForwarded(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:   "session123",
		ClearName:    true,
		Tags:         map[string]string{"env": "prod"},
		TagsProvided: true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"name":""`)
	assert.Contains(t, string(raw), `"env":"prod"`)
}

func TestBrowsersUpdate_SetNameWithClearTags_BothForwarded(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "renamed",
		SetName:    true,
		ClearTags:  true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"name":"renamed"`)
	assert.Contains(t, string(raw), `"tags":{}`)
}

// A malformed-only --tag (tagsFromFlag drops it to nil) combined with
// --clear-tags must still be rejected as contradictory, not silently clear.
func TestBrowsersUpdate_MalformedTagWithClearTags_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:   "session123",
		TagsProvided: true, // --tag was provided...
		Tags:         nil,  // ...but every value was malformed and dropped
		ClearTags:    true,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both --tag and --clear-tags")
}

// --tag provided but every value malformed (parsed to zero pairs) is a user
// error, not a no-op or a misleading "must specify at least one" message.
func TestBrowsersUpdate_AllMalformedTags_Errors(t *testing.T) {
	setupStdoutCapture(t)
	fake := &FakeBrowsersService{}
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:   "session123",
		TagsProvided: true,
		Tags:         nil,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no valid --tag")
}

// --- Tests for REPL ---

func mustReplContent(t *testing.T, raw string) kernel.BrowserReplContentUnion {
	t.Helper()
	var content kernel.BrowserReplContentUnion
	require.NoError(t, json.Unmarshal([]byte(raw), &content))
	return content
}

func TestBrowsersRepl_PrintsResultAndTextOutput(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeBrowsers.ReplFunc = func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
		assert.Equal(t, "repl.help()", body.BrowserReplRequest.Code)
		assert.False(t, body.BrowserReplRequest.Reset.Valid())
		assert.False(t, body.BrowserReplRequest.TimeoutSec.Valid())
		return &kernel.BrowserReplResult{
			ReplID:     "abcdefghijklmnopqrstuvwx",
			Success:    true,
			DurationMs: 42,
			Content: []kernel.BrowserReplContentUnion{
				mustReplContent(t, `{"type":"text","channel":"write","text":"hello repl\n"}`),
			},
		}, nil
	}

	b := BrowsersCmd{browsers: fakeBrowsers}
	require.NoError(t, b.Repl(context.Background(), BrowsersReplInput{Identifier: "id", Code: "repl.help()"}))

	out := outBuf.String()
	assert.Contains(t, out, "abcdefghijklmnopqrstuvwx")
	assert.Contains(t, out, "42ms")
	assert.Contains(t, out, "hello repl")
}

func TestBrowsersRepl_SendsResetAndTimeout(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeBrowsers.ReplFunc = func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
		assert.True(t, body.BrowserReplRequest.Reset.Value)
		assert.Equal(t, int64(5), body.BrowserReplRequest.TimeoutSec.Value)
		return &kernel.BrowserReplResult{ReplID: "r1", Success: true}, nil
	}

	b := BrowsersCmd{browsers: fakeBrowsers}
	require.NoError(t, b.Repl(context.Background(), BrowsersReplInput{Identifier: "id", Reset: true, TimeoutSec: 5}))
	assert.Contains(t, outBuf.String(), "r1")
}

func TestBrowsersRepl_DoesNotRetryExecution(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cdp_ws_url":"ws://localhost","created_at":"2026-01-01T00:00:00Z","headless":true,"memory":"1GiB","region":"us-east","session_id":"session123","stealth":false,"timeout_seconds":60,"webdriver_ws_url":"ws://localhost"}`))
			return
		}

		calls++
		w.Header().Set("x-should-retry", "true")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"temporary failure"}`))
	}))
	t.Cleanup(server.Close)

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	b := BrowsersCmd{browsers: &client.Browsers}

	err := b.Repl(context.Background(), BrowsersReplInput{Identifier: "session123", Code: "sideEffect()"})
	require.Error(t, err)
	assert.Equal(t, 1, calls)
}

func TestBrowsersRepl_RequiresCodeUnlessReset(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeBrowsers.ReplFunc = func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
		t.Fatal("Repl should not be called without code")
		return nil, nil
	}

	b := BrowsersCmd{browsers: fakeBrowsers}
	require.NoError(t, b.Repl(context.Background(), BrowsersReplInput{Identifier: "id"}))
	assert.Contains(t, outBuf.String(), "no code provided")
}

func TestBrowsersRepl_SavesImagesToImageDir(t *testing.T) {
	setupStdoutCapture(t)
	dir := filepath.Join(t.TempDir(), "images")
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeBrowsers.ReplFunc = func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
		return &kernel.BrowserReplResult{
			ReplID:  "r1",
			Success: true,
			Content: []kernel.BrowserReplContentUnion{
				mustReplContent(t, `{"type":"image","mime_type":"image/png","data_b64":"aGVsbG8="}`),
			},
		}, nil
	}

	b := BrowsersCmd{browsers: fakeBrowsers}
	require.NoError(t, b.Repl(context.Background(), BrowsersReplInput{Identifier: "id", Code: "repl.emitImage(buf)", ImageDir: dir}))

	saved := filepath.Join(dir, "repl-image-1.png")
	data, err := os.ReadFile(saved)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
	assert.Contains(t, outBuf.String(), saved)
}

func TestBrowsersRepl_ReportsFailureAndTermination(t *testing.T) {
	setupStdoutCapture(t)
	fakeBrowsers := newFakeBrowsersServiceWithSimpleGet()
	fakeBrowsers.ReplFunc = func(ctx context.Context, id string, body kernel.BrowserReplParams, opts ...option.RequestOption) (*kernel.BrowserReplResult, error) {
		return &kernel.BrowserReplResult{
			ReplID:           "r1",
			Success:          false,
			Error:            "boom",
			Stack:            "Error: boom\n    at <anonymous>",
			ContentTruncated: true,
			ReplTerminated:   true,
		}, nil
	}

	b := BrowsersCmd{browsers: fakeBrowsers}
	require.NoError(t, b.Repl(context.Background(), BrowsersReplInput{Identifier: "id", Code: "throw new Error('boom')"}))

	out := outBuf.String()
	assert.Contains(t, out, "boom")
	assert.Contains(t, out, "truncated")
	assert.Contains(t, out, "terminated")
}

func TestBrowsersUpdate_WithAllowedHosts_ForwardsParam(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:           "session123",
		AllowedHosts:         []string{" example.com ", "", "*.example.com"},
		AllowedHostsProvided: true,
	})

	assert.NoError(t, err)
	assert.Equal(t, []string{"example.com", "*.example.com"}, captured.Network.AllowedHosts)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"network":{"allowed_hosts":["example.com","*.example.com"]}`)
}

func TestBrowsersUpdate_ConditionalAllowedHosts_ForwardsPrecondition(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:                "session123",
		AllowedHosts:              []string{"example.com"},
		AllowedHostsProvided:      true,
		ExpectedAllowlistRevision: "rev-123",
		MutationID:                "mutation-123",
	})

	require.NoError(t, err)
	assert.Equal(t, "rev-123", captured.Network.ExpectedAllowlistRevision.Value)
	assert.Equal(t, "mutation-123", captured.Network.MutationID.Value)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"expected_allowlist_revision":"rev-123"`)
	assert.Contains(t, string(raw), `"mutation_id":"mutation-123"`)
}

func TestBrowsersUpdate_ClearAllowedHosts_SendsNull(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier:        "session123",
		ClearAllowedHosts: true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(raw), `"network":{"allowed_hosts":null}`)
}

// An unrelated update must not touch the allowlist.
func TestBrowsersUpdate_OmitAllowedHosts_NotSent(t *testing.T) {
	setupStdoutCapture(t)
	fake, captured := captureUpdateParams(t)
	b := BrowsersCmd{browsers: fake}

	err := b.Update(context.Background(), BrowsersUpdateInput{
		Identifier: "session123",
		Name:       "new-name",
		SetName:    true,
	})

	assert.NoError(t, err)
	raw, marshalErr := json.Marshal(*captured)
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(raw), "network")
}

func TestBrowsersUpdate_AllowedHostsValidation(t *testing.T) {
	tooMany := make([]string, maxAllowedHosts+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("host%d.example.com", i)
	}
	tests := []struct {
		name    string
		in      BrowsersUpdateInput
		wantErr string
	}{
		{
			name:    "both set and clear",
			in:      BrowsersUpdateInput{Identifier: "s", AllowedHosts: []string{"example.com"}, AllowedHostsProvided: true, ClearAllowedHosts: true},
			wantErr: "cannot specify both --allowed-host and --clear-allowed-hosts",
		},
		{
			name:    "entries without the provided flag and clear",
			in:      BrowsersUpdateInput{Identifier: "s", AllowedHosts: []string{"example.com"}, ClearAllowedHosts: true},
			wantErr: "cannot specify both --allowed-host and --clear-allowed-hosts",
		},
		{
			name:    "only empty entries",
			in:      BrowsersUpdateInput{Identifier: "s", AllowedHosts: []string{" ", ""}, AllowedHostsProvided: true},
			wantErr: "at least one --allowed-host entry is required",
		},
		{
			name:    "too many entries",
			in:      BrowsersUpdateInput{Identifier: "s", AllowedHosts: tooMany, AllowedHostsProvided: true},
			wantErr: "too many --allowed-host entries",
		},
		{
			name:    "revision without mutation id",
			in:      BrowsersUpdateInput{Identifier: "s", AllowedHosts: []string{"example.com"}, ExpectedAllowlistRevision: "rev-1"},
			wantErr: "--expected-allowlist-revision and --mutation-id must be passed together",
		},
		{
			name:    "conditional fields without allowlist change",
			in:      BrowsersUpdateInput{Identifier: "s", Name: "new-name", SetName: true, ExpectedAllowlistRevision: "rev-1", MutationID: "mutation-1"},
			wantErr: "require --allowed-host or --clear-allowed-hosts",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)
			called := false
			fake := &FakeBrowsersService{UpdateFunc: func(ctx context.Context, idOrName string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (*kernel.BrowserUpdateResponse, error) {
				called = true
				return &kernel.BrowserUpdateResponse{}, nil
			}}
			b := BrowsersCmd{browsers: fake}

			err := b.Update(context.Background(), tt.in)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.False(t, called)
		})
	}
}
