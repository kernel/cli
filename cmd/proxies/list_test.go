package proxies

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyList_Empty(t *testing.T) {
	buf := captureOutput(t)
	p := ProxyCmd{proxies: &FakeProxyService{}}
	err := p.List(context.Background(), ProxyListInput{})

	assert.NoError(t, err)
	assert.Contains(t, buf.String(), "No proxy configurations found")
	assert.Contains(t, buf.String(), "Items this page: 0 Has more: no")
	assert.NotContains(t, buf.String(), "Next:")
}

func TestProxyList_WithProxies(t *testing.T) {
	buf := captureOutput(t)

	proxies := []kernel.ProxyListResponse{
		createISPProxy("isp-us", "US ISP", "US"),
		createResidentialProxy("res-1", "SF Residential", "US", "sanfrancisco", "CA"),
		createCustomProxy("custom-1", "My Proxy", "proxy.example.com", 8080),
		{
			ID:          "mobile-1",
			Name:        "Mobile Proxy",
			Type:        kernel.ProxyListResponseTypeMobile,
			BypassHosts: []string{"abc"},
			Config: kernel.ProxyListResponseConfigUnion{
				Country: "US",
				City:    "sanfrancisco",
			},
		},
		{
			ID:   "isp-1",
			Name: "", // Test empty name
			Type: kernel.ProxyListResponseTypeIsp,
			Config: kernel.ProxyListResponseConfigUnion{
				Country: "EU",
			},
		},
	}

	fake := &FakeProxyService{
		ListFunc: func(ctx context.Context, query kernel.ProxyListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.ProxyListResponse], error) {
			return &pagination.PageTokenPagination[kernel.ProxyListResponse]{Items: proxies}, nil
		},
	}

	p := ProxyCmd{proxies: fake}
	err := p.List(context.Background(), ProxyListInput{})

	assert.NoError(t, err)
	output := buf.String()

	// Check table headers (Config may be truncated in narrow terminals)
	assert.Contains(t, output, "ID")
	assert.Contains(t, output, "Name")
	assert.Contains(t, output, "Type")
	assert.Contains(t, output, "Protocol")
	assert.Contains(t, output, "Status")

	// Check proxy data - verify IDs and short columns are fully visible
	assert.Contains(t, output, "isp-us")
	assert.Contains(t, output, "https") // Protocol is shown
	assert.Contains(t, output, "isp")

	assert.Contains(t, output, "res-1")
	assert.Contains(t, output, "residential")

	assert.Contains(t, output, "custom-1")
	assert.Contains(t, output, "My Proxy")
	assert.Contains(t, output, "custom")

	assert.Contains(t, output, "mobile-1")
	assert.Contains(t, output, "mobile")
	assert.Contains(t, output, "abc")

	assert.Contains(t, output, "isp-1")
	assert.Contains(t, output, "-") // Empty name shows as "-"
	assert.Contains(t, output, "isp")
}

func TestProxyList_Error(t *testing.T) {
	_ = captureOutput(t)

	fake := &FakeProxyService{
		ListFunc: func(ctx context.Context, query kernel.ProxyListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.ProxyListResponse], error) {
			return nil, errors.New("API error")
		},
	}

	p := ProxyCmd{proxies: fake}
	err := p.List(context.Background(), ProxyListInput{})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API error")
}

func TestProxyList_ForwardsLimitOffset(t *testing.T) {
	_ = captureOutput(t)

	var captured kernel.ProxyListParams
	fake := &FakeProxyService{
		ListFunc: func(ctx context.Context, query kernel.ProxyListParams, opts ...option.RequestOption) (*pagination.PageTokenPagination[kernel.ProxyListResponse], error) {
			captured = query
			return &pagination.PageTokenPagination[kernel.ProxyListResponse]{}, nil
		},
	}

	p := ProxyCmd{proxies: fake}
	err := p.List(context.Background(), ProxyListInput{IPAddress: "203.0.113.10", Limit: 5, Offset: 10})

	assert.NoError(t, err)
	assert.Equal(t, "203.0.113.10", captured.IPAddress.Value)
	assert.Equal(t, int64(5), captured.Limit.Value)
	assert.Equal(t, int64(10), captured.Offset.Value)
}

func TestProxyList_CursorContinuesFromEmptyPage(t *testing.T) {
	buf := captureOutput(t)
	const token = "next+/="
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/proxies", r.URL.Path)
		q := r.URL.Query()
		assert.Equal(t, "1", q.Get("limit"))
		assert.Equal(t, "Example Proxy", q.Get("name"))
		assert.Equal(t, `find '$Example!'`, q.Get("query"))
		assert.Equal(t, "203.0.113.10", q.Get("ip_address"))
		w.Header().Set("Content-Type", "application/json")
		if !q.Has("page_token") {
			assert.Equal(t, "4", q.Get("offset"))
			w.Header().Set("X-Next-Page-Token", token)
			_, _ = io.WriteString(w, `[]`)
			return
		}
		assert.Equal(t, token, q.Get("page_token"))
		assert.False(t, q.Has("offset"))
		_, _ = io.WriteString(w, `[{"id":"proxy_1","name":"Example Proxy","type":"isp"}]`)
	}))
	defer server.Close()

	client := kernel.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	p := ProxyCmd{proxies: &client.Proxies}
	in := ProxyListInput{Limit: 1, Offset: 4, Name: "Example Proxy", Query: `find '$Example!'`, IPAddress: "203.0.113.10", Project: "My Project"}
	require.NoError(t, p.List(context.Background(), in))
	assert.Contains(t, buf.String(), "Items this page: 0 Has more: yes")
	assert.Contains(t, buf.String(), `Next: kernel proxies list --page-token 'next+/=' --limit 1 --name 'Example Proxy' --query 'find '\''$Example!'\''' --ip-address '203.0.113.10' --project 'My Project'`)

	buf.Reset()
	in.PageToken = token
	require.NoError(t, p.List(context.Background(), in))
	assert.Contains(t, buf.String(), "proxy_1")
	assert.Contains(t, buf.String(), "Items this page: 1 Has more: no")
	assert.NotContains(t, buf.String(), "Next:")
}
