package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FakeBrowserPoolsService is a configurable fake implementing BrowserPoolsService.
type FakeBrowserPoolsService struct {
	AcquireFunc func(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error)
	GetFunc     func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserPool, error)
	ListFunc    func(ctx context.Context, query kernel.BrowserPoolListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.BrowserPool], error)
	NewFunc     func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error)
	UpdateFunc  func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error)
}

func (f *FakeBrowserPoolsService) List(ctx context.Context, query kernel.BrowserPoolListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.BrowserPool], error) {
	if f.ListFunc != nil {
		return f.ListFunc(ctx, query, opts...)
	}
	return &pagination.OffsetPagination[kernel.BrowserPool]{Items: []kernel.BrowserPool{}}, nil
}

func (f *FakeBrowserPoolsService) New(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
	if f.NewFunc != nil {
		return f.NewFunc(ctx, body, opts...)
	}
	return &kernel.BrowserPool{}, nil
}

func (f *FakeBrowserPoolsService) Get(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
	if f.GetFunc != nil {
		return f.GetFunc(ctx, id, opts...)
	}
	return &kernel.BrowserPool{}, nil
}

func (f *FakeBrowserPoolsService) Update(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
	if f.UpdateFunc != nil {
		return f.UpdateFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserPool{}, nil
}

func (f *FakeBrowserPoolsService) Delete(ctx context.Context, id string, body kernel.BrowserPoolDeleteParams, opts ...option.RequestOption) error {
	return nil
}

func (f *FakeBrowserPoolsService) Acquire(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error) {
	if f.AcquireFunc != nil {
		return f.AcquireFunc(ctx, id, body, opts...)
	}
	return &kernel.BrowserPoolAcquireResponse{}, nil
}

func (f *FakeBrowserPoolsService) Release(ctx context.Context, id string, body kernel.BrowserPoolReleaseParams, opts ...option.RequestOption) error {
	return nil
}

func (f *FakeBrowserPoolsService) Flush(ctx context.Context, id string, opts ...option.RequestOption) error {
	return nil
}

func TestBrowserPoolsAcquire_WithNameAndTags(t *testing.T) {
	setupStdoutCapture(t)

	var capturedID string
	var captured kernel.BrowserPoolAcquireParams
	fake := &FakeBrowserPoolsService{
		AcquireFunc: func(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error) {
			capturedID = id
			captured = body
			return &kernel.BrowserPoolAcquireResponse{
				SessionID: "sess-acq",
				CdpWsURL:  "ws://cdp-acq",
				Name:      "lease-name",
				Tags:      kernel.Tags{"env": "prod"},
				LeasedAt:  time.Date(2032, 6, 7, 8, 9, 10, 0, time.UTC),
			}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Acquire(context.Background(), BrowserPoolsAcquireInput{
		IDOrName: "my-pool",
		Name:     "lease-name",
		Tags:     map[string]string{"env": "prod"},
	})
	assert.NoError(t, err)

	// Pool lookup is by id or name; name + tags are forwarded per-lease.
	assert.Equal(t, "my-pool", capturedID)
	assert.True(t, captured.Name.Valid())
	assert.Equal(t, "lease-name", captured.Name.Value)
	assert.Equal(t, "prod", captured.Tags["env"])

	// And surfaced in the acquired-session table.
	out := outBuf.String()
	assert.Contains(t, out, "lease-name")
	assert.Contains(t, out, "Tags")
	assert.Contains(t, out, "env=prod")
	assert.Contains(t, out, "Leased At")
	assert.Contains(t, out, "2032")
}

func TestBrowserPoolsList_ForwardsLimitOffset(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolListParams
	fake := &FakeBrowserPoolsService{
		ListFunc: func(ctx context.Context, query kernel.BrowserPoolListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.BrowserPool], error) {
			captured = query
			return &pagination.OffsetPagination[kernel.BrowserPool]{Items: []kernel.BrowserPool{}}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.List(context.Background(), BrowserPoolsListInput{Limit: 4, Offset: 8})

	assert.NoError(t, err)
	assert.Equal(t, int64(4), captured.Limit.Value)
	assert.Equal(t, int64(8), captured.Offset.Value)
}

func TestBrowserPoolsList_ForwardsRegion(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolListParams
	fake := &FakeBrowserPoolsService{
		ListFunc: func(ctx context.Context, query kernel.BrowserPoolListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.BrowserPool], error) {
			captured = query
			return &pagination.OffsetPagination[kernel.BrowserPool]{Items: []kernel.BrowserPool{
				{ID: "pool-1", Region: kernel.BrowserPoolRegionApSoutheast},
			}}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.List(context.Background(), BrowserPoolsListInput{Region: "ap-southeast"})

	assert.NoError(t, err)
	assert.Equal(t, kernel.BrowserPoolListParamsRegionApSoutheast, captured.Region)
	assert.Contains(t, outBuf.String(), "ap-southeast")

	err = c.List(context.Background(), BrowserPoolsListInput{Region: "us-west"})
	assert.NoError(t, err)
	assert.Equal(t, kernel.BrowserPoolListParamsRegionUsWest, captured.Region)

	// Omitting the flag leaves the param unset, so all regions are listed.
	captured = kernel.BrowserPoolListParams{}
	err = c.List(context.Background(), BrowserPoolsListInput{})
	assert.NoError(t, err)
	assert.Empty(t, captured.Region)

	// An unknown region is rejected before the request is made.
	err = c.List(context.Background(), BrowserPoolsListInput{Region: "emea"})
	assert.Error(t, err)
}

func TestBrowserPoolsCreate_WithRegion(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-1", Region: kernel.BrowserPoolRegionApSoutheast}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Region: "ap-southeast"}))
	assert.Equal(t, kernel.BrowserPoolNewParamsRegionApSoutheast, captured.Region)

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Region: "us-west"}))
	assert.Equal(t, kernel.BrowserPoolNewParamsRegionUsWest, captured.Region)

	// Omitting the flag leaves the region unset so the API default applies.
	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1}))
	assert.Empty(t, string(captured.Region))

	assert.Error(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Region: "emea"}))
}

func TestBrowserPoolsCreateAndUpdate_ChallengeHandlingAndLegacySolver(t *testing.T) {
	setupStdoutCapture(t)

	var created kernel.BrowserPoolNewParams
	var updated kernel.BrowserPoolUpdateParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			created = body
			return &kernel.BrowserPool{ID: "pool-1"}, nil
		},
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			updated = body
			return &kernel.BrowserPool{ID: id}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:          1,
		CaptchaSolver: BoolFlag{Set: true, Value: true},
	}))
	createdJSON, err := json.Marshal(created)
	require.NoError(t, err)
	assert.Contains(t, string(createdJSON), `"captcha_solver":{"enabled":true}`)

	require.NoError(t, c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:      "pool-1",
		CaptchaSolver: BoolFlag{Set: true, Value: false},
	}))
	updatedJSON, err := json.Marshal(updated)
	require.NoError(t, err)
	assert.Contains(t, string(updatedJSON), `"captcha_solver":{"enabled":false}`)

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:              1,
		ChallengeHandling: BoolFlag{Set: true, Value: false},
		ProxyMode:         "auto",
	}))
	createdJSON, err = json.Marshal(created)
	require.NoError(t, err)
	assert.Contains(t, string(createdJSON), `"challenge_handling":{"enabled":false}`)
	assert.Contains(t, string(createdJSON), `"proxy":{"mode":"auto"}`)
	assert.NotContains(t, string(createdJSON), `"captcha_solver"`)

	require.NoError(t, c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:          "pool-1",
		ChallengeHandling: BoolFlag{Set: true, Value: true},
	}))
	updatedJSON, err = json.Marshal(updated)
	require.NoError(t, err)
	assert.Contains(t, string(updatedJSON), `"challenge_handling":{"enabled":true}`)
	assert.NotContains(t, string(updatedJSON), `"captcha_solver"`)

	err = c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:          1,
		Stealth:       BoolFlag{Set: true, Value: true},
		CaptchaSolver: BoolFlag{Set: true, Value: false},
	})
	require.ErrorContains(t, err, "--stealth=true")
}

func TestBrowserPoolsCreate_FillRate(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	calls := 0
	c := BrowserPoolsCmd{client: &FakeBrowserPoolsService{
		NewFunc: func(_ context.Context, params kernel.BrowserPoolNewParams, _ ...option.RequestOption) (*kernel.BrowserPool, error) {
			calls++
			captured = params
			return &kernel.BrowserPool{ID: "pool-1"}, nil
		},
	}}
	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1}))
	assert.False(t, captured.FillRatePerMinute.Valid(), "omit the field to use the API default")

	in := BrowserPoolsCreateInput{Size: 1, FillRate: Int64Flag{Set: true}}
	require.NoError(t, c.Create(context.Background(), in))
	encoded, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.JSONEq(t, `{"size":1,"fill_rate_per_minute":0}`, string(encoded))

	in.FillRate.Value = -1
	require.ErrorContains(t, c.Create(context.Background(), in), "--fill-rate must be zero or greater")
	assert.Equal(t, 2, calls, "invalid fill rates must not reach the API")
}

func TestBrowserPoolsCreateAndUpdate_Proxy(t *testing.T) {
	setupStdoutCapture(t)

	for _, tt := range []struct {
		name, id, proxyName, mode, wantProxy string
	}{
		{name: "by ID", id: "proxy-1", wantProxy: `{"id":"proxy-1"}`},
		{name: "by name", proxyName: "my-proxy", wantProxy: `{"name":"my-proxy"}`},
		{name: "direct", mode: "direct", wantProxy: `{"mode":"direct"}`},
		{name: "default", mode: "default", wantProxy: `{"mode":"default"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var created kernel.BrowserPoolNewParams
			var updated kernel.BrowserPoolUpdateParams
			fake := &FakeBrowserPoolsService{
				NewFunc: func(_ context.Context, body kernel.BrowserPoolNewParams, _ ...option.RequestOption) (*kernel.BrowserPool, error) {
					created = body
					return &kernel.BrowserPool{ID: "pool-1"}, nil
				},
				UpdateFunc: func(_ context.Context, id string, body kernel.BrowserPoolUpdateParams, _ ...option.RequestOption) (*kernel.BrowserPool, error) {
					updated = body
					return &kernel.BrowserPool{ID: id}, nil
				},
			}
			c := BrowserPoolsCmd{client: fake}
			require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, ProxyID: tt.id, ProxyName: tt.proxyName, ProxyMode: tt.mode}))
			body, err := json.Marshal(created)
			require.NoError(t, err)
			assert.JSONEq(t, `{"size":1,"proxy":`+tt.wantProxy+`}`, string(body))
			require.NoError(t, c.Update(context.Background(), BrowserPoolsUpdateInput{IDOrName: "pool-1", ProxyID: tt.id, ProxyName: tt.proxyName, ProxyMode: tt.mode}))
			body, err = json.Marshal(updated)
			require.NoError(t, err)
			assert.JSONEq(t, `{"proxy":`+tt.wantProxy+`}`, string(body))
		})
	}
}

func TestBrowserPoolsGet_ShowsResolvedProxyOrLegacyID(t *testing.T) {
	for _, tt := range []struct{ config, want string }{
		{`{"proxy":{"name":"my-proxy","id":"proxy-1"}}`, "my-proxy (proxy-1)"},
		{`{"proxy":{"mode":"direct"}}`, "direct"},
		{`{"proxy_id":"proxy-legacy"}`, "proxy-legacy"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			setupStdoutCapture(t)
			client := &FakeBrowserPoolsService{GetFunc: func(_ context.Context, _ string, _ ...option.RequestOption) (*kernel.BrowserPool, error) {
				var pool kernel.BrowserPool
				err := json.Unmarshal([]byte(`{"browser_pool_config":`+tt.config+`}`), &pool)
				return &pool, err
			}}
			require.NoError(t, (BrowserPoolsCmd{client: client}).Get(context.Background(), BrowserPoolsGetInput{IDOrName: "pool-1"}))
			assert.Contains(t, outBuf.String(), tt.want)
		})
	}
}

func TestBrowserPoolsGet_ShowsFillRate(t *testing.T) {
	for _, tt := range []struct{ name, config, want string }{
		{"zero", `{"fill_rate_per_minute":0}`, "0%"},
		{"set", `{"fill_rate_per_minute":25}`, "25%"},
		{"absent", `{}`, "-"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)
			client := &FakeBrowserPoolsService{GetFunc: func(_ context.Context, _ string, _ ...option.RequestOption) (*kernel.BrowserPool, error) {
				var pool kernel.BrowserPool
				err := json.Unmarshal([]byte(`{"browser_pool_config":`+tt.config+`}`), &pool)
				return &pool, err
			}}
			require.NoError(t, (BrowserPoolsCmd{client: client}).Get(context.Background(), BrowserPoolsGetInput{IDOrName: "pool-1"}))
			assert.Regexp(t, `Fill Rate\s+\|\s+`+regexp.QuoteMeta(tt.want)+`\s`, pterm.RemoveColorFromString(outBuf.String()))
		})
	}
}

func TestBrowserPoolsGet_ShowsRegion(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowserPoolsService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			return &kernel.BrowserPool{ID: id, Name: "eu-pool", Region: kernel.BrowserPoolRegionEuWest}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	require.NoError(t, c.Get(context.Background(), BrowserPoolsGetInput{IDOrName: "pool-1"}))

	out := outBuf.String()
	assert.Contains(t, out, "Region")
	assert.Contains(t, out, "eu-pool")
	assert.Contains(t, out, "eu-west")
}

func TestBrowserPoolsCreate_PrivateHostNormalization(t *testing.T) {
	setupStdoutCapture(t)

	var gotJSON []byte
	var marshalErr error
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			gotJSON, marshalErr = json.Marshal(body)
			return &kernel.BrowserPool{ID: "pool-1"}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	// Blank entries from a trailing comma are dropped before the request.
	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:         1,
		PrivateHosts: []string{"*.example.ts.net", " "},
	}))
	require.NoError(t, marshalErr)
	assert.Contains(t, string(gotJSON), `"network":{"private_hosts":["*.example.ts.net"]}`)

	// Omitting the flag leaves network out of the request entirely, so the API
	// keeps its default private ranges.
	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1}))
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(gotJSON), "network")

	// The API's 32-entry cap is enforced client-side.
	tooMany := make([]string, maxPrivateHosts+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("host-%d.internal", i)
	}
	assert.Error(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, PrivateHosts: tooMany}))
}

func TestBuildAcquireParams(t *testing.T) {
	p, err := buildAcquireParams(BrowserPoolsAcquireInput{
		Name:           "lease",
		Tags:           map[string]string{"env": "prod"},
		TimeoutSeconds: 30,
		Telemetry:      "console,network",
		StartURL:       "https://example.com",
		StartReplay:    BoolFlag{Set: true, Value: true},
		ProfileName:    "my-profile",
		Locale:         "de-DE",
	})
	require.NoError(t, err)
	assert.True(t, p.Name.Valid())
	assert.Equal(t, "lease", p.Name.Value)
	assert.Equal(t, "prod", p.Tags["env"])
	assert.True(t, p.AcquireTimeoutSeconds.Valid())
	assert.Equal(t, int64(30), p.AcquireTimeoutSeconds.Value)
	assert.True(t, p.StartURL.Valid())
	assert.Equal(t, "https://example.com", p.StartURL.Value)
	assert.True(t, p.StartReplay.Valid())
	assert.True(t, p.StartReplay.Value)
	assert.True(t, p.Telemetry.Browser.Console.Enabled.Value)
	assert.True(t, p.Telemetry.Browser.Network.Enabled.Value)
	assert.Equal(t, "my-profile", p.Profile.Name.Value)

	// Unset inputs produce an empty params struct (nothing forwarded).
	empty, err := buildAcquireParams(BrowserPoolsAcquireInput{})
	require.NoError(t, err)
	body, err := json.Marshal(empty)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(body))
	assert.False(t, empty.Name.Valid())
	assert.Len(t, empty.Tags, 0)
	assert.False(t, empty.AcquireTimeoutSeconds.Valid())
	assert.False(t, empty.StartURL.Valid())
	assert.False(t, empty.StartReplay.Valid())
	assert.False(t, empty.Profile.ID.Valid())
	assert.False(t, empty.Profile.Name.Valid())

	// An omitted location field is not sent when the other one is set.
	body, err = json.Marshal(p.Location)
	require.NoError(t, err)
	assert.JSONEq(t, `{"locale":"de-DE"}`, string(body))

	// An invalid category surfaces an error rather than a partial param.
	_, err = buildAcquireParams(BrowserPoolsAcquireInput{Telemetry: "bogus"})
	assert.Error(t, err)
}

func TestBuildAcquireProfileParam(t *testing.T) {
	p, err := buildAcquireProfileParam("prof-1", "", true)
	assert.NoError(t, err)
	assert.Equal(t, "prof-1", p.ID.Value)
	assert.False(t, p.Name.Valid())
	assert.True(t, p.SaveChanges.Value)

	p, err = buildAcquireProfileParam("", "my-profile", false)
	assert.NoError(t, err)
	assert.Equal(t, "my-profile", p.Name.Value)
	assert.True(t, p.SaveChanges.Valid())
	assert.False(t, p.SaveChanges.Value)

	empty, err := buildAcquireProfileParam("", "", false)
	assert.NoError(t, err)
	assert.False(t, empty.ID.Valid())
	assert.False(t, empty.Name.Valid())
	assert.False(t, empty.SaveChanges.Valid())

	_, err = buildAcquireProfileParam("prof-1", "my-profile", false)
	assert.Error(t, err)
	_, err = buildAcquireProfileParam("", "", true)
	assert.Error(t, err)
}

func TestBrowserPoolsAcquire_WithProfile(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolAcquireParams
	fake := &FakeBrowserPoolsService{
		AcquireFunc: func(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error) {
			captured = body
			return &kernel.BrowserPoolAcquireResponse{
				SessionID:          "sess-1",
				Profile:            kernel.Profile{ID: "prof-1", Name: "my-profile"},
				ProfileSaveChanges: true,
			}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Acquire(context.Background(), BrowserPoolsAcquireInput{
		IDOrName:           "pool-1",
		ProfileName:        "my-profile",
		ProfileSaveChanges: true,
	})
	assert.NoError(t, err)
	assert.Equal(t, "my-profile", captured.Profile.Name.Value)
	assert.True(t, captured.Profile.SaveChanges.Value)

	out := outBuf.String()
	assert.Contains(t, out, "Profile")
	assert.Contains(t, out, "my-profile")
}

func TestBrowserPoolsCreate_WithRefreshOnProfileUpdate(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-ropu"}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:                   1,
		RefreshOnProfileUpdate: BoolFlag{Set: true, Value: true},
	})
	assert.NoError(t, err)
	assert.True(t, captured.RefreshOnProfileUpdate.Valid())
	assert.True(t, captured.RefreshOnProfileUpdate.Value)
}

func TestBrowserPoolsUpdate_WithRefreshOnProfileUpdate(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolUpdateParams
	fake := &FakeBrowserPoolsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: id}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:               "pool-1",
		RefreshOnProfileUpdate: BoolFlag{Set: true, Value: false},
	})
	assert.NoError(t, err)
	assert.True(t, captured.RefreshOnProfileUpdate.Valid())
	assert.False(t, captured.RefreshOnProfileUpdate.Value)
}

func TestBrowserPoolsStartReplayParams(t *testing.T) {
	setupStdoutCapture(t)

	var created kernel.BrowserPoolNewParams
	var updated kernel.BrowserPoolUpdateParams
	var acquired kernel.BrowserPoolAcquireParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			created = body
			return &kernel.BrowserPool{ID: "pool-1"}, nil
		},
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			updated = body
			return &kernel.BrowserPool{ID: id}, nil
		},
		AcquireFunc: func(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error) {
			acquired = body
			return &kernel.BrowserPoolAcquireResponse{
				SessionID: "sess-1",
				Replay: kernel.BrowserPoolAcquireResponseReplay{
					ReplayID:      "replay-1",
					ReplayViewURL: "https://replays.example/replay-1",
				},
			}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:        1,
		StartReplay: BoolFlag{Set: true, Value: true},
	}))
	require.True(t, created.StartReplay.Valid())
	assert.True(t, created.StartReplay.Value)

	require.NoError(t, c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:    "pool-1",
		StartReplay: BoolFlag{Set: true, Value: false},
	}))
	require.True(t, updated.StartReplay.Valid())
	assert.False(t, updated.StartReplay.Value)

	require.NoError(t, c.Acquire(context.Background(), BrowserPoolsAcquireInput{
		IDOrName:    "pool-1",
		StartReplay: BoolFlag{Set: true, Value: true},
	}))
	require.True(t, acquired.StartReplay.Valid())
	assert.True(t, acquired.StartReplay.Value)
	assert.Contains(t, outBuf.String(), "replay-1")
	assert.Contains(t, outBuf.String(), "https://replays.example/replay-1")

	for _, command := range []*cobra.Command{browserPoolsCreateCmd, browserPoolsUpdateCmd, browserPoolsAcquireCmd} {
		flag := command.Flags().Lookup("start-replay")
		require.NotNil(t, flag)
		assert.Contains(t, flag.Usage, "replay")
	}
}

func TestBrowserPoolsUpdate_WithExpectedNetwork(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolUpdateParams
	fake := &FakeBrowserPoolsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: id}, nil
		},
	}

	rawNetwork := `{"private_hosts":[],"allowed_hosts":["example.com"],"proxy_routes":[{"hosts":["api.example.com"],"proxy":{"id":"proxy-1"}}]}`
	c := BrowserPoolsCmd{client: fake}
	err := c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:           "pool-1",
		Name:               "new-name",
		ExpectedNetwork:    rawNetwork,
		ExpectedNetworkSet: true,
	})
	require.NoError(t, err)
	body, err := json.Marshal(captured)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"new-name","expected_network":`+rawNetwork+`}`, string(body))

	for _, raw := range []string{"", "null", "[]", "not-json"} {
		called := false
		fake.UpdateFunc = func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			called = true
			return &kernel.BrowserPool{ID: id}, nil
		}
		err := c.Update(context.Background(), BrowserPoolsUpdateInput{IDOrName: "pool-1", ExpectedNetwork: raw, ExpectedNetworkSet: true})
		require.ErrorContains(t, err, "--expected-network")
		assert.False(t, called)
	}
}

func TestBrowserPoolsCreate_WithChromePolicy(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-cp"}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:         1,
		ChromePolicy: `{"BookmarkBarEnabled": false}`,
	})
	assert.NoError(t, err)
	assert.Equal(t, map[string]any{"BookmarkBarEnabled": false}, captured.ChromePolicy)
}

func TestBrowserPoolsCreate_ChromePolicyEmptyObjectOmitted(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-cp"}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, ChromePolicy: "{}"})
	assert.NoError(t, err)
	assert.Nil(t, captured.ChromePolicy)
}

func TestBrowserPoolsUpdate_WithChromePolicy(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolUpdateParams
	fake := &FakeBrowserPoolsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: id}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:     "pool-1",
		ChromePolicy: `{"BookmarkBarEnabled": false}`,
	})
	assert.NoError(t, err)
	assert.Equal(t, map[string]any{"BookmarkBarEnabled": false}, captured.ChromePolicy)
}

func TestBrowserPoolsUpdate_DurableClearAndZeroStates(t *testing.T) {
	policyDir := t.TempDir()
	emptyObjectPolicyFile := filepath.Join(policyDir, "empty-object.json")
	require.NoError(t, os.WriteFile(emptyObjectPolicyFile, []byte(`{}`), 0o600))
	blankPolicyFile := filepath.Join(policyDir, "blank.json")
	require.NoError(t, os.WriteFile(blankPolicyFile, []byte("\n"), 0o600))

	tests := []struct {
		name     string
		input    BrowserPoolsUpdateInput
		wantJSON string
	}{
		{
			name:     "durable fields omitted",
			input:    BrowserPoolsUpdateInput{},
			wantJSON: `{}`,
		},
		{
			name: "fill rate zero",
			input: BrowserPoolsUpdateInput{
				FillRate: Int64Flag{Set: true, Value: 0},
			},
			wantJSON: `{"fill_rate_per_minute":0}`,
		},
		{
			name: "clear proxy",
			input: BrowserPoolsUpdateInput{
				ClearProxy: true,
			},
			wantJSON: `{"proxy_id":""}`,
		},
		{
			name: "clear profile",
			input: BrowserPoolsUpdateInput{
				ClearProfile: true,
			},
			wantJSON: `{"profile":{"id":""}}`,
		},
		{
			name: "clear start URL",
			input: BrowserPoolsUpdateInput{
				ClearStartURL: true,
			},
			wantJSON: `{"start_url":""}`,
		},
		{
			name: "clear extensions",
			input: BrowserPoolsUpdateInput{
				ClearExtensions: true,
			},
			wantJSON: `{"extensions":[]}`,
		},
		{
			name: "clear Chrome policy",
			input: BrowserPoolsUpdateInput{
				ClearChromePolicy: true,
			},
			wantJSON: `{"chrome_policy":{}}`,
		},
		{
			name: "empty inline Chrome policy",
			input: BrowserPoolsUpdateInput{
				ChromePolicy: `{}`,
			},
			wantJSON: `{"chrome_policy":{}}`,
		},
		{
			name: "empty object Chrome policy file",
			input: BrowserPoolsUpdateInput{
				ChromePolicyFile: emptyObjectPolicyFile,
			},
			wantJSON: `{"chrome_policy":{}}`,
		},
		{
			name: "blank Chrome policy file",
			input: BrowserPoolsUpdateInput{
				ChromePolicyFile: blankPolicyFile,
			},
			wantJSON: `{}`,
		},
		{
			name: "replace private hosts",
			input: BrowserPoolsUpdateInput{
				PrivateHosts: []string{" preview.internal ", "", "10.0.0.0/8"},
			},
			wantJSON: `{"network":{"private_hosts":["preview.internal","10.0.0.0/8"]}}`,
		},
		{
			// An empty object removes the network configuration entirely, so the
			// default private ranges come back.
			name: "clear private hosts",
			input: BrowserPoolsUpdateInput{
				ClearPrivateHosts: true,
			},
			wantJSON: `{"network":{}}`,
		},
		{
			name: "all durable clear states",
			input: BrowserPoolsUpdateInput{
				FillRate:          Int64Flag{Set: true, Value: 0},
				ClearProfile:      true,
				ClearProxy:        true,
				ClearStartURL:     true,
				ClearExtensions:   true,
				ClearChromePolicy: true,
				ClearPrivateHosts: true,
			},
			wantJSON: `{"fill_rate_per_minute":0,"profile":{"id":""},"proxy_id":"","start_url":"","extensions":[],"chrome_policy":{},"network":{}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)

			var gotJSON []byte
			var marshalErr error
			fake := &FakeBrowserPoolsService{
				UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
					gotJSON, marshalErr = json.Marshal(body)
					return &kernel.BrowserPool{ID: id}, nil
				},
			}

			tt.input.IDOrName = "pool-1"
			err := (BrowserPoolsCmd{client: fake}).Update(context.Background(), tt.input)
			require.NoError(t, err)
			require.NoError(t, marshalErr)
			assert.JSONEq(t, tt.wantJSON, string(gotJSON))
		})
	}
}

func TestBrowserPoolsUpdate_RejectsInvalidDurableInputs(t *testing.T) {
	tooManyHosts := make([]string, maxAllowedHosts+1)
	for i := range tooManyHosts {
		tooManyHosts[i] = fmt.Sprintf("h%d.example.com", i)
	}
	tests := []struct {
		name    string
		input   BrowserPoolsUpdateInput
		wantErr string
	}{
		{
			name:    "legacy clear with proxy ID",
			input:   BrowserPoolsUpdateInput{ProxyID: "proxy-1", ClearProxy: true},
			wantErr: "cannot combine --clear-proxy with --proxy-id, --proxy-name, or --proxy-mode",
		},
		{
			name:    "legacy clear with proxy name",
			input:   BrowserPoolsUpdateInput{ProxyName: "my-proxy", ClearProxy: true},
			wantErr: "cannot combine --clear-proxy with --proxy-id, --proxy-name, or --proxy-mode",
		},
		{
			name:    "conflicting proxy selection and mode",
			input:   BrowserPoolsUpdateInput{ProxyName: "my-proxy", ProxyMode: "direct"},
			wantErr: "must specify at most one of --proxy-name, --proxy-mode",
		},
		{
			name:    "invalid proxy mode",
			input:   BrowserPoolsUpdateInput{ProxyMode: "bogus"},
			wantErr: `unknown proxy mode "bogus": must be one of direct, auto, default`,
		},
		{
			name:    "conflicting start URL flags",
			input:   BrowserPoolsUpdateInput{StartURL: "https://example.com", ClearStartURL: true},
			wantErr: "cannot specify both --start-url and --clear-start-url",
		},
		{
			name:    "conflicting profile flags",
			input:   BrowserPoolsUpdateInput{ProfileID: "profile-1", ClearProfile: true},
			wantErr: "cannot specify --clear-profile with --profile-id or --profile-name",
		},
		{
			name:    "conflicting extension flags",
			input:   BrowserPoolsUpdateInput{Extensions: []string{"extension-1"}, ClearExtensions: true},
			wantErr: "cannot specify both --extension and --clear-extensions",
		},
		{
			name:    "conflicting Chrome policy flags",
			input:   BrowserPoolsUpdateInput{ChromePolicy: `{}`, ClearChromePolicy: true},
			wantErr: "cannot specify --clear-chrome-policy with --chrome-policy or --chrome-policy-file",
		},
		{
			name:    "negative fill rate",
			input:   BrowserPoolsUpdateInput{FillRate: Int64Flag{Set: true, Value: -1}},
			wantErr: "--fill-rate must be zero or greater",
		},
		{
			name:    "conflicting private host modes",
			input:   BrowserPoolsUpdateInput{PrivateHosts: []string{"internal.example"}, ClearPrivateHosts: true},
			wantErr: "cannot specify both --private-host and --clear-private-hosts",
		},
		{
			name:    "conflicting proxy route modes",
			input:   BrowserPoolsUpdateInput{ProxyRoutes: []string{"a.example=proxy-1"}, ClearProxyRoutes: true},
			wantErr: "cannot specify both --proxy-route and --clear-proxy-routes",
		},
		{
			name:    "conflicting allowed host modes",
			input:   BrowserPoolsUpdateInput{AllowedHosts: []string{"example.com"}, AllowedHostsProvided: true, ClearAllowedHosts: true},
			wantErr: "cannot specify both --allowed-host and --clear-allowed-hosts",
		},
		{
			name:    "allowed hosts without the provided flag and clear",
			input:   BrowserPoolsUpdateInput{AllowedHosts: []string{"example.com"}, ClearAllowedHosts: true},
			wantErr: "cannot specify both --allowed-host and --clear-allowed-hosts",
		},
		{
			name:    "allowed hosts with clear private hosts",
			input:   BrowserPoolsUpdateInput{AllowedHosts: []string{"example.com"}, AllowedHostsProvided: true, ClearPrivateHosts: true},
			wantErr: "cannot specify both --allowed-host and --clear-private-hosts",
		},
		{
			name:    "only empty allowed hosts",
			input:   BrowserPoolsUpdateInput{AllowedHosts: []string{" ", ""}, AllowedHostsProvided: true},
			wantErr: "at least one --allowed-host entry is required; use --clear-allowed-hosts to remove the pool's allowlist",
		},
		{
			name:    "too many allowed hosts",
			input:   BrowserPoolsUpdateInput{AllowedHosts: tooManyHosts, AllowedHostsProvided: true},
			wantErr: "too many --allowed-host entries: 101 (maximum 100)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &FakeBrowserPoolsService{
				UpdateFunc: func(context.Context, string, kernel.BrowserPoolUpdateParams, ...option.RequestOption) (*kernel.BrowserPool, error) {
					t.Fatal("Update should not be called for invalid input")
					return nil, nil
				},
			}

			tt.input.IDOrName = "pool-1"
			err := (BrowserPoolsCmd{client: fake}).Update(context.Background(), tt.input)
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

func TestBrowserPoolsCreate_WithPrivateHosts(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-network"}, nil
		},
	}

	err := (BrowserPoolsCmd{client: fake}).Create(context.Background(), BrowserPoolsCreateInput{
		Size:         1,
		PrivateHosts: []string{"*.example.ts.net", "100.64.0.0/10"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"*.example.ts.net", "100.64.0.0/10"}, captured.Network.PrivateHosts)
}

func TestBrowserPoolsCreate_WithProxyRoutes(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-routes"}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:        1,
		ProxyRoutes: []string{"api.ipify.org,*.ipify.org=name:my-dc-proxy", "other.example=proxy-456"},
	}))
	require.Len(t, captured.Network.ProxyRoutes, 2)
	assert.Equal(t, []string{"api.ipify.org", "*.ipify.org"}, captured.Network.ProxyRoutes[0].Hosts)
	assert.Equal(t, "my-dc-proxy", captured.Network.ProxyRoutes[0].Proxy.Name.Value)
	assert.Equal(t, "proxy-456", captured.Network.ProxyRoutes[1].Proxy.ID.Value)
	assert.Empty(t, captured.Network.PrivateHosts)

	assert.Error(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, ProxyRoutes: []string{"host="}}))
}

func TestBrowserPoolsGet_ShowsProxyRoutes(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowserPoolsService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			var pool kernel.BrowserPool
			err := json.Unmarshal([]byte(`{"id":"pool-1","browser_pool_config":{"size":1,"network":{"proxy_routes":[{"hosts":["*.ipify.org"],"proxy":{"name":"my-dc-proxy"}}]}}}`), &pool)
			return &pool, err
		},
	}
	require.NoError(t, (BrowserPoolsCmd{client: fake}).Get(context.Background(), BrowserPoolsGetInput{IDOrName: "pool-1"}))

	out := outBuf.String()
	assert.Contains(t, out, "Proxy Routes")
	assert.Contains(t, out, "*.ipify.org = my-dc-proxy")
}

func TestBrowserPoolsUpdate_PrivateHostModes(t *testing.T) {
	tests := []struct {
		name     string
		input    BrowserPoolsUpdateInput
		wantJSON string
	}{
		{
			name:     "replace",
			input:    BrowserPoolsUpdateInput{PrivateHosts: []string{"*.example.ts.net"}},
			wantJSON: `"network":{"private_hosts":["*.example.ts.net"]}`,
		},
		{
			name:     "restore defaults",
			input:    BrowserPoolsUpdateInput{ClearPrivateHosts: true},
			wantJSON: `"network":{}`,
		},
		{
			name:     "replace proxy routes",
			input:    BrowserPoolsUpdateInput{ProxyRoutes: []string{"*.ipify.org=name:dc"}},
			wantJSON: `"network":{"proxy_routes":[{"hosts":["*.ipify.org"],"proxy":{"name":"dc"}}]}`,
		},
		{
			name:     "routes with private hosts",
			input:    BrowserPoolsUpdateInput{PrivateHosts: []string{"10.0.0.0/8"}, ProxyRoutes: []string{"a.example=proxy-1"}},
			wantJSON: `"network":{"private_hosts":["10.0.0.0/8"],"proxy_routes":[{"hosts":["a.example"],"proxy":{"id":"proxy-1"}}]}`,
		},
		{
			name:     "clear proxy routes",
			input:    BrowserPoolsUpdateInput{ClearProxyRoutes: true},
			wantJSON: `"network":{"proxy_routes":[]}`,
		},
		{
			name:     "clear proxy routes keeps private hosts",
			input:    BrowserPoolsUpdateInput{PrivateHosts: []string{"10.0.0.0/8"}, ClearProxyRoutes: true},
			wantJSON: `"network":{"private_hosts":["10.0.0.0/8"],"proxy_routes":[]}`,
		},
		{
			name:     "replace allowed hosts",
			input:    BrowserPoolsUpdateInput{AllowedHosts: []string{" example.com ", "", "*.example.com"}, AllowedHostsProvided: true},
			wantJSON: `"network":{"allowed_hosts":["example.com","*.example.com"]}`,
		},
		{
			name:     "clear allowed hosts",
			input:    BrowserPoolsUpdateInput{ClearAllowedHosts: true},
			wantJSON: `"network":{}`,
		},
		{
			name:     "clear allowed hosts keeps private hosts",
			input:    BrowserPoolsUpdateInput{PrivateHosts: []string{"10.0.0.0/8"}, ClearAllowedHosts: true},
			wantJSON: `"network":{"private_hosts":["10.0.0.0/8"]}`,
		},
		{
			name:     "clear allowed hosts keeps proxy routes",
			input:    BrowserPoolsUpdateInput{ProxyRoutes: []string{"api.ipify.org=name:my-dc-proxy"}, ClearAllowedHosts: true},
			wantJSON: `"network":{"proxy_routes":[{"hosts":["api.ipify.org"],"proxy":{"name":"my-dc-proxy"}}]}`,
		},
		{
			name:     "clear proxy routes keeps allowed hosts",
			input:    BrowserPoolsUpdateInput{AllowedHosts: []string{"example.com"}, AllowedHostsProvided: true, ClearProxyRoutes: true},
			wantJSON: `"network":{"allowed_hosts":["example.com"],"proxy_routes":[]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStdoutCapture(t)
			var captured kernel.BrowserPoolUpdateParams
			fake := &FakeBrowserPoolsService{
				UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
					captured = body
					return &kernel.BrowserPool{ID: id}, nil
				},
			}
			tt.input.IDOrName = "pool-network"
			require.NoError(t, (BrowserPoolsCmd{client: fake}).Update(context.Background(), tt.input))
			raw, err := captured.MarshalJSON()
			require.NoError(t, err)
			assert.Contains(t, string(raw), tt.wantJSON)
		})
	}
}

func TestBrowserPoolsCreate_WithTelemetry(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-tel"}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:      1,
		Telemetry: "console,network",
	})
	assert.NoError(t, err)
	assert.True(t, captured.Telemetry.Browser.Console.Enabled.Value)
	assert.True(t, captured.Telemetry.Browser.Network.Enabled.Value)
	assert.False(t, captured.Telemetry.Enabled.Valid())
}

func TestBrowserPoolsCreate_TelemetryAllAndOff(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-tel"}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	assert.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Telemetry: "all"}))
	assert.True(t, captured.Telemetry.Enabled.Value)

	assert.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Telemetry: "off"}))
	assert.True(t, captured.Telemetry.Enabled.Valid())
	assert.False(t, captured.Telemetry.Enabled.Value)
}

func TestBrowserPoolsCreate_TelemetryInvalidCategory(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			t.Fatal("New should not be called when telemetry parsing fails")
			return nil, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}
	err := c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, Telemetry: "bogus"})
	assert.Error(t, err)
}

func TestBrowserPoolsUpdate_WithTelemetry(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolUpdateParams
	fake := &FakeBrowserPoolsService{
		UpdateFunc: func(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: id}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Update(context.Background(), BrowserPoolsUpdateInput{
		IDOrName:  "pool-1",
		Telemetry: "off",
	})
	assert.NoError(t, err)
	assert.True(t, captured.Telemetry.Enabled.Valid())
	assert.False(t, captured.Telemetry.Enabled.Value)
}

func TestBrowserPoolsAcquire_WithTelemetryOverride(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolAcquireParams
	fake := &FakeBrowserPoolsService{
		AcquireFunc: func(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (*kernel.BrowserPoolAcquireResponse, error) {
			captured = body
			return &kernel.BrowserPoolAcquireResponse{SessionID: "sess-1"}, nil
		},
	}

	c := BrowserPoolsCmd{client: fake}
	err := c.Acquire(context.Background(), BrowserPoolsAcquireInput{
		IDOrName:  "pool-1",
		Telemetry: "page",
	})
	assert.NoError(t, err)
	assert.True(t, captured.Telemetry.Browser.Page.Enabled.Value)
}

func TestBrowserPoolsCreate_WithAllowedHosts(t *testing.T) {
	setupStdoutCapture(t)

	var captured kernel.BrowserPoolNewParams
	fake := &FakeBrowserPoolsService{
		NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			captured = body
			return &kernel.BrowserPool{ID: "pool-allow"}, nil
		},
	}
	c := BrowserPoolsCmd{client: fake}

	require.NoError(t, c.Create(context.Background(), BrowserPoolsCreateInput{
		Size:         1,
		AllowedHosts: []string{" example.com ", "", "*.example.com"},
	}))
	assert.Equal(t, []string{"example.com", "*.example.com"}, captured.Network.AllowedHosts)
	raw, err := captured.MarshalJSON()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"network":{"allowed_hosts":["example.com","*.example.com"]}`)

	tooMany := make([]string, maxAllowedHosts+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("h%d.example.com", i)
	}
	assert.Error(t, c.Create(context.Background(), BrowserPoolsCreateInput{Size: 1, AllowedHosts: tooMany}))
}

func TestBrowserPoolsCreate_EmptyAllowedHostsRejected(t *testing.T) {
	for name, in := range map[string]BrowserPoolsCreateInput{
		"no entries":                              {Size: 1, AllowedHosts: []string{}, AllowedHostsProvided: true},
		"blank entries with private host":         {Size: 1, AllowedHosts: []string{" ", ""}, AllowedHostsProvided: true, PrivateHosts: []string{"10.0.0.0/8"}},
		"blank entries without the provided flag": {Size: 1, AllowedHosts: []string{" "}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &FakeBrowserPoolsService{
				NewFunc: func(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
					t.Fatal("New should not be called for an empty allowlist")
					return nil, nil
				},
			}
			assert.ErrorContains(t, (BrowserPoolsCmd{client: fake}).Create(context.Background(), in), "at least one --allowed-host entry is required")
		})
	}
}

func TestBrowserPoolsGet_ShowsAllowedHosts(t *testing.T) {
	setupStdoutCapture(t)

	fake := &FakeBrowserPoolsService{
		GetFunc: func(ctx context.Context, id string, opts ...option.RequestOption) (*kernel.BrowserPool, error) {
			var pool kernel.BrowserPool
			err := json.Unmarshal([]byte(`{"id":"pool-1","browser_pool_config":{"size":1,"network":{"allowed_hosts":["example.com","*.example.com"]}}}`), &pool)
			return &pool, err
		},
	}
	require.NoError(t, (BrowserPoolsCmd{client: fake}).Get(context.Background(), BrowserPoolsGetInput{IDOrName: "pool-1"}))

	out := outBuf.String()
	assert.Contains(t, out, "Allowed Hosts")
	assert.Contains(t, out, "example.com, *.example.com")
}
