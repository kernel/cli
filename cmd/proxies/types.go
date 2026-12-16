package proxies

import (
	"context"

	"github.com/kernel/cli/pkg/interactive"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
)

// proxyTypeDatacenter is the deprecated datacenter proxy type. The SDK no longer
// exposes it, but the API still accepts it and returns it for existing proxies.
const proxyTypeDatacenter = "datacenter"

// ProxyService defines the subset of the Kernel SDK proxy client that we use.
// List returns one page of proxies without the SDK's page type, so the CLI
// keeps compiling when the SDK changes how proxies.list paginates.
type ProxyService interface {
	List(ctx context.Context, query kernel.ProxyListParams, opts ...option.RequestOption) ([]kernel.ProxyListResponse, error)
	Get(ctx context.Context, id string, opts ...option.RequestOption) (res *kernel.ProxyGetResponse, err error)
	New(ctx context.Context, body kernel.ProxyNewParams, opts ...option.RequestOption) (res *kernel.ProxyNewResponse, err error)
	Update(ctx context.Context, id string, body kernel.ProxyUpdateParams, opts ...option.RequestOption) (res *kernel.ProxyUpdateResponse, err error)
	Delete(ctx context.Context, id string, opts ...option.RequestOption) (err error)
	Check(ctx context.Context, id string, body kernel.ProxyCheckParams, opts ...option.RequestOption) (res *kernel.ProxyCheckResponse, err error)
}

// sdkProxyService adapts the SDK proxy client to ProxyService.
type sdkProxyService struct {
	*kernel.ProxyService
}

func (s sdkProxyService) List(ctx context.Context, query kernel.ProxyListParams, opts ...option.RequestOption) ([]kernel.ProxyListResponse, error) {
	page, err := s.ProxyService.List(ctx, query, opts...)
	if err != nil || page == nil {
		return nil, err
	}
	return page.Items, nil
}

// ProxyIPService defines the subset of the Kernel SDK reserved proxy IP client
// used by the CLI.
type ProxyIPService interface {
	List(ctx context.Context, query kernel.ProxyIPListParams, opts ...option.RequestOption) (res *pagination.OffsetPagination[kernel.ProxyIP], err error)
	Get(ctx context.Context, ipAddress string, opts ...option.RequestOption) (res *kernel.ProxyIPDetail, err error)
}

// ProxyCmd handles proxy operations independent of cobra.
type ProxyCmd struct {
	proxies  ProxyService
	prompter interactive.Prompter
}

// Input types for proxy operations
type ProxyListInput struct {
	Name      string
	Query     string
	IPAddress string
	Limit     int
	Offset    int
	Output    string
}

type ProxyGetInput struct {
	ID     string
	Output string
}

type ProxyCreateInput struct {
	Name      string
	Type      string
	Protocol  string
	IPAddress string
	// Hostnames that should bypass the parent proxy and connect directly.
	BypassHosts []string
	// ISP config
	Country string
	// Residential/Mobile config
	City  string
	State string
	Zip   string
	ASN   string
	OS    string
	// Custom proxy config
	Host         string
	Port         int
	Username     string
	Password     string
	CaBundleFile string
	Output       string
}

type ProxyUpdateInput struct {
	ID        string
	Name      string
	IPAddress string
	Output    string
}

type ProxyDeleteInput struct {
	ID          string
	SkipConfirm bool
}

type ProxyCheckInput struct {
	ID     string
	URL    string
	Output string
}

type ProxyIPListInput struct {
	Country string
	Status  string
	Page    int
	PerPage int
	Output  string
}

type ProxyIPGetInput struct {
	IPAddress string
	Output    string
}
