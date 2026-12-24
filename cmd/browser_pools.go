package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/param"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

// BrowserPoolsService defines the subset of the Kernel SDK browser pools client that we use.
type BrowserPoolsService interface {
	List(ctx context.Context, query kernel.BrowserPoolListParams, opts ...option.RequestOption) (res *pagination.OffsetPagination[kernel.BrowserPool], err error)
	New(ctx context.Context, body kernel.BrowserPoolNewParams, opts ...option.RequestOption) (res *kernel.BrowserPool, err error)
	Get(ctx context.Context, id string, opts ...option.RequestOption) (res *kernel.BrowserPool, err error)
	Update(ctx context.Context, id string, body kernel.BrowserPoolUpdateParams, opts ...option.RequestOption) (res *kernel.BrowserPool, err error)
	Delete(ctx context.Context, id string, body kernel.BrowserPoolDeleteParams, opts ...option.RequestOption) (err error)
	Acquire(ctx context.Context, id string, body kernel.BrowserPoolAcquireParams, opts ...option.RequestOption) (res *kernel.BrowserPoolAcquireResponse, err error)
	Release(ctx context.Context, id string, body kernel.BrowserPoolReleaseParams, opts ...option.RequestOption) (err error)
	Flush(ctx context.Context, id string, opts ...option.RequestOption) (err error)
}

type BrowserPoolsCmd struct {
	client BrowserPoolsService
}

type BrowserPoolsListInput struct {
	Name   string
	Query  string
	Limit  int
	Offset int
	Region string
	Output string
}

func (c BrowserPoolsCmd) List(ctx context.Context, in BrowserPoolsListInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	params := kernel.BrowserPoolListParams{}
	if in.Name != "" {
		params.Name = kernel.String(in.Name)
	}
	if in.Query != "" {
		params.Query = kernel.String(in.Query)
	}
	if in.Limit > 0 {
		params.Limit = kernel.Int(int64(in.Limit))
	}
	if in.Offset > 0 {
		params.Offset = kernel.Int(int64(in.Offset))
	}
	region, err := parseRegionFlag(in.Region)
	if err != nil {
		return err
	}
	if region != "" {
		params.Region = kernel.BrowserPoolListParamsRegion(region)
	}

	page, err := c.client.List(ctx, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	var pools []kernel.BrowserPool
	if page != nil {
		pools = page.Items
	}

	if in.Output == "json" {
		if len(pools) == 0 {
			fmt.Println("[]")
			return nil
		}
		return util.PrintPrettyJSONSlice(pools)
	}

	if len(pools) == 0 {
		pterm.Info.Println("No browser pools found")
		return nil
	}

	tableData := pterm.TableData{
		{"ID", "Name", "Available", "Acquired", "Created At", "Region", "Size"},
	}

	for _, p := range pools {
		tableData = append(tableData, []string{
			p.ID,
			util.OrDash(p.Name),
			fmt.Sprintf("%d", p.AvailableCount),
			fmt.Sprintf("%d", p.AcquiredCount),
			util.FormatLocal(p.CreatedAt),
			util.OrDash(string(p.Region)),
			fmt.Sprintf("%d", p.BrowserPoolConfig.Size),
		})
	}

	PrintTableNoPad(tableData, true)
	return nil
}

// buildPoolNewTelemetryParam converts --telemetry and --telemetry-cdp-exclude flag
// values to the pool create param.
func buildPoolNewTelemetryParam(s, cdpExclude string) (kernel.BrowserPoolNewParamsTelemetry, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	return kernel.BrowserPoolNewParamsTelemetry{Enabled: enabled, Browser: browser}, err
}

// buildPoolUpdateTelemetryParam converts --telemetry and --telemetry-cdp-exclude flag
// values to the pool update param.
func buildPoolUpdateTelemetryParam(s, cdpExclude string) (kernel.BrowserPoolUpdateParamsTelemetry, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	return kernel.BrowserPoolUpdateParamsTelemetry{Enabled: enabled, Browser: browser}, err
}

// buildPoolAcquireTelemetryParam converts --telemetry and --telemetry-cdp-exclude flag
// values to the acquire override param.
func buildPoolAcquireTelemetryParam(s, cdpExclude string) (kernel.BrowserPoolAcquireParamsTelemetry, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	return kernel.BrowserPoolAcquireParamsTelemetry{Enabled: enabled, Browser: browser}, err
}

// formatPoolTelemetry renders a pool's active telemetry config for the details table.
func formatPoolTelemetry(cfg kernel.BrowserTelemetryConfig) string {
	on := telemetryEnabledCategories(cfg)
	if len(on) == 0 {
		return "disabled"
	}
	base := strings.Join(on, ", ")
	if ex := formatCdpExcludedMethods(cfg.Browser.Control.Cdp.ExcludedMethods); ex != "" {
		return base + " (excluding CDP methods: " + ex + ")"
	}
	return base
}

type BrowserPoolsCreateInput struct {
	Name                   string
	Size                   int64
	FillRate               Int64Flag
	TimeoutSeconds         int64
	StandbyIdleTimeout     Int64Flag
	Stealth                BoolFlag
	CaptchaSolver          BoolFlag
	ChallengeHandling      BoolFlag
	Headless               BoolFlag
	Kiosk                  BoolFlag
	Memory                 string
	RefreshOnProfileUpdate BoolFlag
	StartReplay            BoolFlag
	ProfileID              string
	ProfileName            string
	ProxyID                string
	ProxyName              string
	ProxyMode              string
	Region                 string
	PrivateHosts           []string
	ProxyRoutes            []string
	AllowedHosts           []string
	AllowedHostsProvided   bool
	StartURL               string
	Extensions             []string
	Viewport               string
	ChromePolicy           string
	ChromePolicyFile       string
	Telemetry              string
	TelemetryCdpExclude    string
	Output                 string
}

func (c BrowserPoolsCmd) Create(ctx context.Context, in BrowserPoolsCreateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if err := validateStartURLFlag(in.StartURL); err != nil {
		return err
	}
	if err := validateChallengeHandlingFlags(in.Stealth, in.ChallengeHandling, in.CaptchaSolver); err != nil {
		return err
	}

	proxy, err := buildProxyConfigParam(proxySelection{ID: in.ProxyID, Name: in.ProxyName, Mode: in.ProxyMode})
	if err != nil {
		return err
	}
	params := kernel.BrowserPoolNewParams{
		Size:  in.Size,
		Proxy: proxy,
	}
	params.StandbyIdleTimeoutSeconds, err = parseStandbyIdleTimeout(in.StandbyIdleTimeout)
	if err != nil {
		return err
	}

	if in.Name != "" {
		params.Name = kernel.String(in.Name)
	}
	if in.FillRate.Set {
		if in.FillRate.Value < 0 {
			return fmt.Errorf("--fill-rate must be zero or greater")
		}
		params.FillRatePerMinute = kernel.Int(in.FillRate.Value)
	}
	if in.TimeoutSeconds > 0 {
		params.TimeoutSeconds = kernel.Int(in.TimeoutSeconds)
	}
	if in.Stealth.Set {
		params.Stealth = kernel.Bool(in.Stealth.Value)
	}
	if in.ChallengeHandling.Set {
		params.ChallengeHandling = browserChallengeHandlingParam(in.ChallengeHandling.Value)
	} else if in.CaptchaSolver.Set {
		params.CaptchaSolver = browserCaptchaSolverParam(in.CaptchaSolver.Value)
	}
	if in.Headless.Set {
		params.Headless = kernel.Bool(in.Headless.Value)
	}
	if in.Kiosk.Set {
		params.KioskMode = kernel.Bool(in.Kiosk.Value)
	}
	memory, err := parseMemoryFlag(in.Memory)
	if err != nil {
		return err
	}
	if memory != "" {
		params.Memory = memory
	}
	if in.RefreshOnProfileUpdate.Set {
		params.RefreshOnProfileUpdate = kernel.Bool(in.RefreshOnProfileUpdate.Value)
	}
	if in.StartReplay.Set {
		params.StartReplay = kernel.Bool(in.StartReplay.Value)
	}

	profileID, profileName, profileSet, err := resolvePoolProfile(in.ProfileID, in.ProfileName)
	if err != nil {
		pterm.Error.Println(err.Error())
		return nil
	}
	if profileSet {
		if profileID != "" {
			params.Profile.ID = kernel.String(profileID)
		} else {
			params.Profile.Name = kernel.String(profileName)
		}
	}

	if in.StartURL != "" {
		params.StartURL = kernel.String(in.StartURL)
	}

	region, err := parseRegionFlag(in.Region)
	if err != nil {
		return err
	}
	if region != "" {
		params.Region = kernel.BrowserPoolNewParamsRegion(region)
	}

	network, err := buildNetworkParam(in.PrivateHosts)
	if err != nil {
		return err
	}
	routes, err := parseProxyRoutes(in.ProxyRoutes)
	if err != nil {
		return err
	}
	if len(routes) > 0 {
		network.ProxyRoutes = routes
	}
	allowedHosts, err := normalizeAllowedHosts(in.AllowedHosts, in.AllowedHostsProvided, "omit --allowed-host for unfiltered egress")
	if err != nil {
		return err
	}
	if len(allowedHosts) > 0 {
		network.AllowedHosts = allowedHosts
	}
	if len(network.PrivateHosts) > 0 || len(network.ProxyRoutes) > 0 || len(network.AllowedHosts) > 0 {
		params.Network = network
	}

	params.Extensions = buildExtensionsParam(in.Extensions)

	viewport, err := buildViewportParam(in.Viewport)
	if err != nil {
		pterm.Error.Println(err.Error())
		return nil
	}
	if viewport != nil {
		params.Viewport = *viewport
	}

	chromePolicy, err := parseChromePolicy(in.ChromePolicy, in.ChromePolicyFile)
	if err != nil {
		return err
	}
	if len(chromePolicy) > 0 {
		params.ChromePolicy = chromePolicy
	}

	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		t, err := buildPoolNewTelemetryParam(in.Telemetry, in.TelemetryCdpExclude)
		if err != nil {
			return err
		}
		params.Telemetry = t
	}

	pool, err := c.client.New(ctx, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(pool)
	}

	if pool.Name != "" {
		pterm.Success.Printf("Created browser pool %s (%s)\n", pool.Name, pool.ID)
	} else {
		pterm.Success.Printf("Created browser pool %s\n", pool.ID)
	}
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		printTelemetrySummary(pool.BrowserPoolConfig.Telemetry)
	}
	return nil
}

type BrowserPoolsGetInput struct {
	IDOrName string
	Output   string
}

func (c BrowserPoolsCmd) Get(ctx context.Context, in BrowserPoolsGetInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	pool, err := c.client.Get(ctx, in.IDOrName)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(pool)
	}

	cfg := pool.BrowserPoolConfig
	proxy := formatBrowserProxy(cfg.Proxy)
	if proxy == "" {
		proxy = cfg.ProxyID
	}
	challengeLabel, enabled := reportedChallengeHandling(cfg.ChallengeHandling, cfg.CaptchaSolver)
	challengeValue := "-"
	if challengeLabel == "" {
		challengeLabel = "Challenge Handling"
	} else {
		challengeValue = fmt.Sprintf("%t", enabled)
	}

	rows := pterm.TableData{
		{"Property", "Value"},
		{"ID", pool.ID},
		{"Name", util.OrDash(pool.Name)},
		{"Created At", util.FormatLocal(pool.CreatedAt)},
		{"Region", util.OrDash(string(pool.Region))},
		{"Size", fmt.Sprintf("%d", cfg.Size)},
		{"Available", fmt.Sprintf("%d", pool.AvailableCount)},
		{"Acquired", fmt.Sprintf("%d", pool.AcquiredCount)},
		{"Fill Rate", formatFillRate(cfg.FillRatePerMinute, cfg.JSON.FillRatePerMinute.Valid())},
		{"Timeout", fmt.Sprintf("%d seconds", cfg.TimeoutSeconds)},
		{"Headless", fmt.Sprintf("%t", cfg.Headless)},
		{"Stealth (deprecated)", fmt.Sprintf("%t", cfg.Stealth)},
		{challengeLabel, challengeValue},
		{"Kiosk Mode", fmt.Sprintf("%t", cfg.KioskMode)},
		{"Memory", util.OrDash(string(cfg.Memory))},
		{"Refresh On Profile Update", fmt.Sprintf("%t", cfg.RefreshOnProfileUpdate)},
		{"Start Replay", fmt.Sprintf("%t", cfg.StartReplay)},
		{"Profile", formatProfile(cfg.Profile)},
		{"Proxy", util.OrDash(proxy)},
		{"Start URL", util.OrDash(cfg.StartURL)},
		{"Extensions", formatExtensions(cfg.Extensions)},
		{"Viewport", formatViewport(cfg.Viewport)},
		{"Private Hosts", formatPrivateHosts(cfg.Network)},
		{"Proxy Routes", formatProxyRoutes(cfg.Network)},
		{"Allowed Hosts", formatAllowedHosts(cfg.Network)},
		{"Telemetry", formatPoolTelemetry(cfg.Telemetry)},
	}
	rows = appendStandbyIdleTimeoutRow(rows, cfg.StandbyIdleTimeoutSeconds)

	PrintTableNoPad(rows, true)
	return nil
}

type BrowserPoolsUpdateInput struct {
	IDOrName               string
	Name                   string
	Size                   int64
	FillRate               Int64Flag
	TimeoutSeconds         int64
	StandbyIdleTimeout     Int64Flag
	Stealth                BoolFlag
	CaptchaSolver          BoolFlag
	ChallengeHandling      BoolFlag
	Headless               BoolFlag
	Kiosk                  BoolFlag
	Memory                 string
	RefreshOnProfileUpdate BoolFlag
	StartReplay            BoolFlag
	ProfileID              string
	ProfileName            string
	ClearProfile           bool
	ProxyID                string
	ProxyName              string
	ProxyMode              string
	ClearProxy             bool
	StartURL               string
	ClearStartURL          bool
	Extensions             []string
	ClearExtensions        bool
	PrivateHosts           []string
	ClearPrivateHosts      bool
	ProxyRoutes            []string
	ClearProxyRoutes       bool
	AllowedHosts           []string
	AllowedHostsProvided   bool
	ClearAllowedHosts      bool
	ExpectedNetwork        string
	ExpectedNetworkSet     bool
	Viewport               string
	ChromePolicy           string
	ChromePolicyFile       string
	ClearChromePolicy      bool
	Telemetry              string
	TelemetryCdpExclude    string
	DiscardAllIdle         BoolFlag
	Output                 string
}

func parseExpectedPoolNetwork(raw string, set bool) (kernel.BrowserNetworkConfigParam, bool, error) {
	if !set {
		return kernel.BrowserNetworkConfigParam{}, false, nil
	}
	if strings.TrimSpace(raw) == "" {
		return kernel.BrowserNetworkConfigParam{}, false, fmt.Errorf("--expected-network requires a JSON object; use '{}' when the last pool response had no network configuration")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &object); err != nil || object == nil {
		return kernel.BrowserNetworkConfigParam{}, false, fmt.Errorf("--expected-network must be the network JSON object from the last pool response")
	}
	return param.Override[kernel.BrowserNetworkConfigParam](json.RawMessage(raw)), true, nil
}

func validateBrowserPoolUpdateInput(in BrowserPoolsUpdateInput) error {
	if in.StartURL != "" && in.ClearStartURL {
		return fmt.Errorf("cannot specify both --start-url and --clear-start-url")
	}
	if in.FillRate.Set && in.FillRate.Value < 0 {
		return fmt.Errorf("--fill-rate must be zero or greater")
	}
	if in.ClearProxy && (in.ProxyID != "" || in.ProxyName != "" || in.ProxyMode != "") {
		return fmt.Errorf("cannot combine --clear-proxy with --proxy-id, --proxy-name, or --proxy-mode")
	}
	if (in.ProfileID != "" || in.ProfileName != "") && in.ClearProfile {
		return fmt.Errorf("cannot specify --clear-profile with --profile-id or --profile-name")
	}
	if len(in.Extensions) > 0 && in.ClearExtensions {
		return fmt.Errorf("cannot specify both --extension and --clear-extensions")
	}
	if (in.ChromePolicy != "" || in.ChromePolicyFile != "") && in.ClearChromePolicy {
		return fmt.Errorf("cannot specify --clear-chrome-policy with --chrome-policy or --chrome-policy-file")
	}
	if len(normalizePrivateHosts(in.PrivateHosts)) > 0 && in.ClearPrivateHosts {
		return fmt.Errorf("cannot specify both --private-host and --clear-private-hosts")
	}
	if len(in.ProxyRoutes) > 0 && in.ClearProxyRoutes {
		return fmt.Errorf("cannot specify both --proxy-route and --clear-proxy-routes")
	}
	allowedHostsSet := in.AllowedHostsProvided || len(in.AllowedHosts) > 0
	if allowedHostsSet && in.ClearAllowedHosts {
		return fmt.Errorf("cannot specify both --allowed-host and --clear-allowed-hosts")
	}
	if allowedHostsSet && in.ClearPrivateHosts {
		return fmt.Errorf("cannot specify both --allowed-host and --clear-private-hosts")
	}
	return nil
}

func (c BrowserPoolsCmd) Update(ctx context.Context, in BrowserPoolsUpdateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if err := validateStartURLFlag(in.StartURL); err != nil {
		return err
	}
	if err := validateBrowserPoolUpdateInput(in); err != nil {
		return err
	}
	if err := validateChallengeHandlingFlags(in.Stealth, in.ChallengeHandling, in.CaptchaSolver); err != nil {
		return err
	}
	allowedHosts, err := normalizeAllowedHosts(in.AllowedHosts, in.AllowedHostsProvided, "use --clear-allowed-hosts to remove the pool's allowlist")
	if err != nil {
		return err
	}

	proxy, err := buildProxyConfigParam(proxySelection{ID: in.ProxyID, Name: in.ProxyName, Mode: in.ProxyMode})
	if err != nil {
		return err
	}
	params := kernel.BrowserPoolUpdateParams{Proxy: proxy}
	params.StandbyIdleTimeoutSeconds, err = parseStandbyIdleTimeout(in.StandbyIdleTimeout)
	if err != nil {
		return err
	}
	expectedNetwork, expectedNetworkSet, err := parseExpectedPoolNetwork(in.ExpectedNetwork, in.ExpectedNetworkSet)
	if err != nil {
		return err
	}
	if expectedNetworkSet {
		params.ExpectedNetwork = expectedNetwork
	}

	if in.Name != "" {
		params.Name = kernel.String(in.Name)
	}
	if in.Size > 0 {
		params.Size = kernel.Int(in.Size)
	}
	if in.FillRate.Set {
		params.FillRatePerMinute = kernel.Int(in.FillRate.Value)
	}
	if in.TimeoutSeconds > 0 {
		params.TimeoutSeconds = kernel.Int(in.TimeoutSeconds)
	}
	if in.Stealth.Set {
		params.Stealth = kernel.Bool(in.Stealth.Value)
	}
	if in.ChallengeHandling.Set {
		params.ChallengeHandling = browserChallengeHandlingParam(in.ChallengeHandling.Value)
	} else if in.CaptchaSolver.Set {
		params.CaptchaSolver = browserCaptchaSolverParam(in.CaptchaSolver.Value)
	}
	if in.Headless.Set {
		params.Headless = kernel.Bool(in.Headless.Value)
	}
	if in.Kiosk.Set {
		params.KioskMode = kernel.Bool(in.Kiosk.Value)
	}
	memory, err := parseMemoryFlag(in.Memory)
	if err != nil {
		return err
	}
	if memory != "" {
		params.Memory = kernel.BrowserPoolUpdateParamsMemory(memory)
	}
	if in.DiscardAllIdle.Set {
		params.DiscardAllIdle = kernel.Bool(in.DiscardAllIdle.Value)
	}
	if in.RefreshOnProfileUpdate.Set {
		params.RefreshOnProfileUpdate = kernel.Bool(in.RefreshOnProfileUpdate.Value)
	}
	if in.StartReplay.Set {
		params.StartReplay = kernel.Bool(in.StartReplay.Value)
	}

	profileID, profileName, profileSet, err := resolvePoolProfile(in.ProfileID, in.ProfileName)
	if err != nil {
		pterm.Error.Println(err.Error())
		return nil
	}
	if in.ClearProfile {
		params.Profile.ID = kernel.String("")
	} else if profileSet {
		if profileID != "" {
			params.Profile.ID = kernel.String(profileID)
		} else {
			params.Profile.Name = kernel.String(profileName)
		}
	}

	if in.ClearProxy {
		// Preserve the legacy clear operation rather than forcing a new egress mode.
		params.ProxyID = kernel.String("")
	}
	if in.ClearStartURL {
		params.StartURL = kernel.String("")
	} else if in.StartURL != "" {
		params.StartURL = kernel.String(in.StartURL)
	}

	params.Extensions = buildExtensionsParam(in.Extensions)

	viewport, err := buildViewportParam(in.Viewport)
	if err != nil {
		pterm.Error.Println(err.Error())
		return nil
	}
	if viewport != nil {
		params.Viewport = *viewport
	}

	chromePolicy, err := parseChromePolicy(in.ChromePolicy, in.ChromePolicyFile)
	if err != nil {
		return err
	}
	if len(chromePolicy) > 0 {
		params.ChromePolicy = chromePolicy
	}
	network, err := buildNetworkParam(in.PrivateHosts)
	if err != nil {
		return err
	}
	routes, err := parseProxyRoutes(in.ProxyRoutes)
	if err != nil {
		return err
	}
	if len(routes) > 0 {
		network.ProxyRoutes = routes
	}
	if len(allowedHosts) > 0 {
		network.AllowedHosts = allowedHosts
	}
	if len(network.PrivateHosts) > 0 || len(network.ProxyRoutes) > 0 || len(network.AllowedHosts) > 0 {
		params.Network = network
	}

	extraFields := map[string]any{}
	// The SDK's omitzero encoder drops empty collections, so explicit clears use
	// its extra-fields escape hatch to preserve {} and [] on the wire.
	if in.ClearExtensions {
		extraFields["extensions"] = []kernel.BrowserExtensionParam{}
	}
	if in.ClearChromePolicy || (chromePolicy != nil && len(chromePolicy) == 0) {
		extraFields["chrome_policy"] = map[string]any{}
	}
	if in.ClearPrivateHosts {
		extraFields["network"] = map[string]any{}
	} else if in.ClearProxyRoutes || in.ClearAllowedHosts {
		// The API replaces the whole network object, so keep any other network
		// flags alongside the cleared fields. An omitted allowed_hosts removes the
		// allowlist; proxy_routes needs an explicit empty list.
		replacement := map[string]any{}
		if in.ClearProxyRoutes {
			replacement["proxy_routes"] = []any{}
		} else if len(network.ProxyRoutes) > 0 {
			replacement["proxy_routes"] = network.ProxyRoutes
		}
		if len(network.PrivateHosts) > 0 {
			replacement["private_hosts"] = network.PrivateHosts
		}
		if len(network.AllowedHosts) > 0 {
			replacement["allowed_hosts"] = network.AllowedHosts
		}
		extraFields["network"] = replacement
	}
	if len(extraFields) > 0 {
		params.SetExtraFields(extraFields)
	}

	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		t, err := buildPoolUpdateTelemetryParam(in.Telemetry, in.TelemetryCdpExclude)
		if err != nil {
			return err
		}
		params.Telemetry = t
	}

	pool, err := c.client.Update(ctx, in.IDOrName, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(pool)
	}

	if pool.Name != "" {
		pterm.Success.Printf("Updated browser pool %s (%s)\n", pool.Name, pool.ID)
	} else {
		pterm.Success.Printf("Updated browser pool %s\n", pool.ID)
	}
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		printTelemetrySummary(pool.BrowserPoolConfig.Telemetry)
	}
	return nil
}

type BrowserPoolsDeleteInput struct {
	IDOrName string
	Force    bool
}

func (c BrowserPoolsCmd) Delete(ctx context.Context, in BrowserPoolsDeleteInput) error {
	params := kernel.BrowserPoolDeleteParams{}
	if in.Force {
		params.Force = kernel.Bool(true)
	}
	err := c.client.Delete(ctx, in.IDOrName, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Deleted browser pool %s\n", in.IDOrName)
	return nil
}

type BrowserPoolsAcquireInput struct {
	IDOrName            string
	TimeoutSeconds      int64
	Name                string
	StartURL            string
	Tags                map[string]string
	Telemetry           string
	TelemetryCdpExclude string
	StartReplay         BoolFlag
	ProfileID           string
	ProfileName         string
	ProfileSaveChanges  bool
	Timezone            string
	Locale              string
	Vaults              []string
	Output              string
}

// buildAcquireProfileParam validates the --profile-id/--profile-name/--save-changes
// flags for a pool acquire and converts them to the per-lease profile param.
// Browsers loaded with an acquire-time profile are destroyed on release rather
// than returned to the pool.
func buildAcquireProfileParam(profileID, profileName string, saveChanges bool) (kernel.BrowserProfileParam, error) {
	if profileID != "" && profileName != "" {
		return kernel.BrowserProfileParam{}, fmt.Errorf("must specify at most one of --profile-id or --profile-name")
	}
	if profileID == "" && profileName == "" {
		if saveChanges {
			return kernel.BrowserProfileParam{}, fmt.Errorf("--save-changes requires --profile-id or --profile-name")
		}
		return kernel.BrowserProfileParam{}, nil
	}
	profile := kernel.BrowserProfileParam{SaveChanges: kernel.Opt(saveChanges)}
	if profileID != "" {
		profile.ID = kernel.Opt(profileID)
	} else {
		profile.Name = kernel.Opt(profileName)
	}
	return profile, nil
}

// buildAcquireParams is shared by `browser-pools acquire` and pooled `browsers create`.
func buildAcquireParams(in BrowserPoolsAcquireInput) (kernel.BrowserPoolAcquireParams, error) {
	profile, err := buildAcquireProfileParam(in.ProfileID, in.ProfileName, in.ProfileSaveChanges)
	if err != nil {
		return kernel.BrowserPoolAcquireParams{}, err
	}
	vaults, err := buildBrowserVaults(in.Vaults)
	if err != nil {
		return kernel.BrowserPoolAcquireParams{}, err
	}
	params := kernel.BrowserPoolAcquireParams{Profile: profile, Vaults: vaults}
	if in.Timezone != "" {
		params.Location.Timezone = kernel.Opt(in.Timezone)
	}
	if in.Locale != "" {
		params.Location.Locale = kernel.Opt(in.Locale)
	}
	if in.TimeoutSeconds > 0 {
		params.AcquireTimeoutSeconds = kernel.Int(in.TimeoutSeconds)
	}
	if in.Name != "" {
		params.Name = kernel.Opt(in.Name)
	}
	if in.StartURL != "" {
		params.StartURL = kernel.Opt(in.StartURL)
	}
	if in.StartReplay.Set {
		params.StartReplay = kernel.Opt(in.StartReplay.Value)
	}
	if len(in.Tags) > 0 {
		params.Tags = in.Tags
	}
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		t, err := buildPoolAcquireTelemetryParam(in.Telemetry, in.TelemetryCdpExclude)
		if err != nil {
			return kernel.BrowserPoolAcquireParams{}, err
		}
		params.Telemetry = t
	}
	return params, nil
}

func (c BrowserPoolsCmd) Acquire(ctx context.Context, in BrowserPoolsAcquireInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	params, err := buildAcquireParams(in)
	if err != nil {
		return err
	}
	resp, err := c.client.Acquire(ctx, in.IDOrName, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if resp == nil {
		if in.Output == "json" {
			fmt.Println("null")
			return nil
		}
		pterm.Warning.Println("Acquire request timed out (no browser available). Retry to continue waiting.")
		return nil
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(resp)
	}

	tableData := pterm.TableData{
		{"Property", "Value"},
		{"Session ID", resp.SessionID},
	}
	tableData = appendBrowserLeasedAtRow(tableData, resp.LeasedAt)
	tableData = appendStandbyIdleTimeoutRow(tableData, resp.StandbyIdleTimeoutSeconds)
	tableData = appendReplayRows(tableData, resp.Replay.ReplayID, resp.Replay.ReplayViewURL, resp.Replay.StartedAt, resp.Replay.FinishedAt)
	if resp.Name != "" {
		tableData = append(tableData, []string{"Name", resp.Name})
	}
	tableData = append(tableData,
		[]string{"CDP WebSocket URL", resp.CdpWsURL},
		[]string{"Live View URL", resp.BrowserLiveViewURL},
	)
	if resp.StartURL != "" {
		tableData = append(tableData, []string{"Start URL", resp.StartURL})
	}
	if resp.Profile.ID != "" || resp.Profile.Name != "" {
		profVal := resp.Profile.Name
		if profVal == "" {
			profVal = resp.Profile.ID
		}
		tableData = append(tableData,
			[]string{"Profile", profVal},
			[]string{"Profile Save Changes", fmt.Sprintf("%t", resp.ProfileSaveChanges)},
		)
	}
	if len(resp.Tags) > 0 {
		tableData = append(tableData, []string{"Tags", formatTags(resp.Tags)})
	}
	tableData = append(tableData, browserLocationRows(resp.Location)...)
	if vaults := formatVaultReferences(resp.Vaults); vaults != "" {
		tableData = append(tableData, []string{"Vaults", vaults})
	}
	PrintTableNoPad(tableData, true)
	return nil
}

type BrowserPoolsReleaseInput struct {
	IDOrName  string
	SessionID string
	Reuse     BoolFlag
}

func (c BrowserPoolsCmd) Release(ctx context.Context, in BrowserPoolsReleaseInput) error {
	params := kernel.BrowserPoolReleaseParams{
		SessionID: in.SessionID,
	}
	if in.Reuse.Set {
		params.Reuse = kernel.Bool(in.Reuse.Value)
	}
	err := c.client.Release(ctx, in.IDOrName, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Reuse.Set && !in.Reuse.Value {
		pterm.Success.Printf("Deleted browser %s from pool %s\n", in.SessionID, in.IDOrName)
	} else {
		pterm.Success.Printf("Released browser %s back to pool %s\n", in.SessionID, in.IDOrName)
	}
	return nil
}

type BrowserPoolsFlushInput struct {
	IDOrName string
}

func (c BrowserPoolsCmd) Flush(ctx context.Context, in BrowserPoolsFlushInput) error {
	err := c.client.Flush(ctx, in.IDOrName)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Flushed idle browsers from pool %s\n", in.IDOrName)
	return nil
}

var browserPoolsCmd = &cobra.Command{
	Use:     "browser-pools",
	Aliases: []string{"browser-pool", "pool", "pools"},
	Short:   "Manage browser pools",
	Long:    "Commands for managing Kernel browser pools",
}

var browserPoolsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List browser pools",
	RunE:  runBrowserPoolsList,
}

const poolProxyHelp = `To configure egress, use only one of --proxy-id, --proxy-name, or --proxy-mode.
Changing the proxy does not change challenge handling.`

const poolViewportFlagHelp = "Linux browser window WIDTHxHEIGHT[@RATE] in pixels and Hz (positive dimensions; headful: at least 64x64). Omit @RATE to derive it from the size"

var browserPoolsCreateCmd = &cobra.Command{
	Use:   "create [name]",
	Short: "Create a new browser pool",
	Long: `Create a browser pool with the specified size and configuration.

` + poolProxyHelp + ` If no proxy flag is set, the pool uses direct egress unless
--stealth=true selects Kernel's default stealth proxy. Both stealth mode and
challenge handling are off by default. --stealth=true enables challenge handling
and cannot be combined with --challenge-handling=false.

Use --standby-idle-timeout-seconds to set how long an acquired browser waits
before entering standby after its last connection closes. Idle browsers in the
pool use the platform default, and released browsers return to it. Use
'kernel browsers update' to override the timeout on an acquired browser.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runBrowserPoolsCreate,
}

var browserPoolsGetCmd = &cobra.Command{
	Use:   "get <id-or-name>",
	Short: "Get details of a browser pool",
	Long: `Show a browser pool's configuration and browser counts.

The standby idle timeout measures how long an acquired browser waits after its
last connection closes before entering standby. It is omitted when the pool uses
the platform default.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowserPoolsGet,
}

var browserPoolsUpdateCmd = &cobra.Command{
	Use:   "update <id-or-name>",
	Short: "Update a browser pool",
	Long: `Update a browser pool. Omitted fields leave existing values unchanged.

` + poolProxyHelp + ` Proxy changes apply to browsers warmed after the update.
Use --clear-proxy to remove a previously selected proxy; do not combine it with
other proxy flags. Enabling --challenge-handling on a pool with direct egress
keeps that egress unless you also change the proxy or use --stealth=true.
Without a proxy flag, --stealth=true moves a pool on direct egress to Kernel's
default stealth proxy. Do not combine it with --challenge-handling=false.

Changes to --standby-idle-timeout-seconds apply only to browsers acquired after
this update.

Network flags replace the pool's whole network object. Use --expected-network with the
exact network object from the last 'browser-pools get -o json' response (or '{}' when it
had none) to make the entire update conditional. A changed saved network returns 409
stale_network without applying any field. Explicit empty lists differ from omitted lists,
and proxy-route targets must use the resolved IDs returned by the API, not equivalent names.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowserPoolsUpdate,
}

var browserPoolsDeleteCmd = &cobra.Command{
	Use:   "delete <id-or-name>",
	Short: "Delete a browser pool",
	Args:  cobra.ExactArgs(1),
	RunE:  runBrowserPoolsDelete,
}

var browserPoolsAcquireCmd = &cobra.Command{
	Use:   "acquire <id-or-name>",
	Short: "Acquire a browser from the pool",
	Long: `Wait for a browser from the pool. If the request times out, rerun it to keep
waiting. The acquired browser uses the pool's idle timeout and standby idle
timeout. Use --standby-idle-timeout-seconds with 'kernel browsers update' to
override the standby timeout on the acquired browser.

Use --timezone or --locale to override the browser's location before it is
returned. Each omitted flag keeps the browser's current value. The starting
location comes from the pool proxy's configured geography when available, or
from the browser region's default. A reused browser keeps its location for the
next lease.

Use --vault to link project-scoped vaults for the lease. Links cannot change
during the lease. On release, a browser with vaults is destroyed and replaced,
not reused.

Loading a profile from your organization's own storage bucket fails with
profile_storage_unavailable if the storage is paused, removed, or unreachable,
or if the object lacks a profile archive header or is larger than 4 GiB.
If Kernel detects the unavailable storage before taking a browser, it does not
lease one.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowserPoolsAcquire,
}

var browserPoolsReleaseCmd = &cobra.Command{
	Use:   "release <id-or-name>",
	Short: "Release a browser back to the pool",
	Long: `Release a browser back to the pool. Reused browsers keep the configuration
they were created with. To rebuild with the current pool configuration, set
--reuse=false or run 'kernel browser-pools flush' afterward.

A browser loaded with an acquire-time profile or linked to vaults is always
destroyed and replaced on release, even if --reuse is true.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowserPoolsRelease,
}

var browserPoolsFlushCmd = &cobra.Command{
	Use:   "flush <id-or-name>",
	Short: "Flush idle browsers from the pool",
	Args:  cobra.ExactArgs(1),
	RunE:  runBrowserPoolsFlush,
}

func init() {
	addJSONOutputFlag(browserPoolsListCmd)
	browserPoolsListCmd.Flags().String("name", "", "Filter by exact browser pool name")
	browserPoolsListCmd.Flags().String("query", "", "Search browser pools by name (IDs match by exact value)")
	browserPoolsListCmd.Flags().Int("limit", 0, "Maximum number of pools to return")
	browserPoolsListCmd.Flags().Int("offset", 0, "Number of pools to skip (for pagination)")
	browserPoolsListCmd.Flags().String("region", "", "Filter by geographic region: 'us-east', 'us-west', 'eu-west', or 'ap-southeast' (omit to list pools in all regions)")

	addJSONOutputFlag(browserPoolsCreateCmd)
	browserPoolsCreateCmd.Flags().String("name", "", "Optional unique name for the pool")
	browserPoolsCreateCmd.Flags().Int64("size", 0, "Number of browsers in the pool")
	_ = browserPoolsCreateCmd.MarkFlagRequired("size")
	browserPoolsCreateCmd.Flags().Int64("fill-rate", 0, "Percentage of the pool to fill per minute (default 25; most organizations are capped at 25). The pool always adds at least one browser per minute, so 0 fills at that minimum rate")
	browserPoolsCreateCmd.Flags().Int64("timeout", 0, "Idle timeout in seconds")
	browserPoolsCreateCmd.Flags().Int64(standbyIdleTimeoutFlag, 0, "Seconds after an acquired browser's last connection closes before standby (10-300); omit to use the platform default")
	browserPoolsCreateCmd.Flags().Bool("stealth", false, "Deprecated: enable challenge handling and use Kernel's default stealth proxy if no proxy is set; prefer --challenge-handling and --proxy-mode")
	browserPoolsCreateCmd.Flags().Bool("challenge-handling", false, "Automatically handle challenges such as CAPTCHAs for pool browsers (off by default); does not select a proxy")
	browserPoolsCreateCmd.Flags().Bool("captcha-solver", false, captchaSolverAliasHelp)
	browserPoolsCreateCmd.Flags().Bool("headless", false, "Enable headless mode")
	browserPoolsCreateCmd.Flags().Bool("kiosk", false, "Enable kiosk mode")
	browserPoolsCreateCmd.Flags().String("memory", "", "Memory for browsers in the pool. Headless: '1GiB' (default), '2GiB' or '4GiB'. Headful: '8GiB' (default) or '16GiB'")
	browserPoolsCreateCmd.Flags().Bool("refresh-on-profile-update", false, "Flush idle browsers when the pool's profile is updated")
	browserPoolsCreateCmd.Flags().Bool("start-replay", false, "Start replay recording automatically whenever a browser is acquired from this pool")
	browserPoolsCreateCmd.Flags().String("profile-id", "", "Profile ID")
	browserPoolsCreateCmd.Flags().String("profile-name", "", "Profile name")
	browserPoolsCreateCmd.Flags().String("proxy-id", "", "ID of a proxy in the pool's project (mutually exclusive with --proxy-name and --proxy-mode)")
	browserPoolsCreateCmd.Flags().String("proxy-name", "", "Name of exactly one active proxy in the pool's project (mutually exclusive with --proxy-id and --proxy-mode)")
	browserPoolsCreateCmd.Flags().String("proxy-mode", "", proxyModeHelp)
	browserPoolsCreateCmd.Flags().String("region", "", "Geographic region for the pool: 'us-east', 'us-west', 'eu-west', or 'ap-southeast'. Fixed once the pool is created; requires a Start-Up or Enterprise plan and defaults to us-east")
	browserPoolsCreateCmd.Flags().StringSlice("private-host", nil, "Destinations browsers in the pool reach directly through their own network instead of Kernel-managed egress, for private hosts on a VPN or tunnel they join (repeat or comma-separated, max 32). Accepts hostname patterns ('*.example.ts.net'), IPs ('10.1.30.63', '[fd00::1]'), and private CIDRs ('100.64.0.0/10'). Replaces the default private ranges (RFC1918, 100.64.0.0/10, fc00::/7); omit to keep them")
	browserPoolsCreateCmd.Flags().StringArray("proxy-route", nil, "Route HOST[,HOST...]=PROXY through a proxy for browsers in the pool (repeatable, max 10 routes and 50 hosts per route). PROXY is an ID by default; use id:ID or name:NAME explicitly. Exact hosts beat wildcards (longer suffixes win); *.example.com excludes example.com. Unmatched hosts use the pool's selected proxy or egress mode. Requires proxy v3")
	browserPoolsCreateCmd.Flags().StringSlice("allowed-host", nil, "Set an egress allowlist for browsers in the pool: the only destinations they may reach through Kernel-managed egress (repeat or comma-separated, max 100); anything else is refused with a 403 (network_policy_denied). Accepts the same entries as 'browsers create --allowed-host'. Leased browsers can replace or remove it with 'browsers update'; per-lease changes are reset to the pool's allowlist on release (or the browser is replaced). Requires proxy v3")
	browserPoolsCreateCmd.Flags().String("start-url", "", "Initial page to open for new browsers")
	browserPoolsCreateCmd.Flags().StringSlice("extension", []string{}, "Extension IDs or names")
	browserPoolsCreateCmd.Flags().String("viewport", "", poolViewportFlagHelp+". Omit the flag to use the image default (1920x1080 at 25 Hz)")
	browserPoolsCreateCmd.Flags().String("chrome-policy", "", "Custom Chrome enterprise policy as a JSON object")
	browserPoolsCreateCmd.Flags().String("chrome-policy-file", "", "Read Chrome enterprise policy (JSON object) from a file (use '-' for stdin)")
	browserPoolsCreateCmd.Flags().String("telemetry", "", "Configure telemetry for browsers warmed into the pool (opt-in): --telemetry=all (default set), --telemetry=off (disable), or a comma-separated category list that overrides the default set. "+telemetryCategoryFlagHelp)
	browserPoolsCreateCmd.Flags().String("telemetry-cdp-exclude", "", "Leave the named CDP methods out of control telemetry's cdp_command events, comma-separated (e.g. Input.dispatchMouseEvent,Page.captureScreenshot); --telemetry-cdp-exclude=none clears the list. Excluded commands are still relayed to the browser, they just produce no event")
	browserPoolsCreateCmd.MarkFlagsMutuallyExclusive("chrome-policy", "chrome-policy-file")

	addJSONOutputFlag(browserPoolsGetCmd)

	browserPoolsUpdateCmd.Flags().String("name", "", "Update the pool name")
	browserPoolsUpdateCmd.Flags().Int64("size", 0, "Number of browsers in the pool")
	browserPoolsUpdateCmd.Flags().Int64("fill-rate", 0, "Replace the percentage of the pool to fill per minute (most organizations are capped at 25); omit to leave unchanged. The pool always adds at least one browser per minute, so 0 fills at that minimum rate")
	browserPoolsUpdateCmd.Flags().Int64("timeout", 0, "Idle timeout in seconds")
	browserPoolsUpdateCmd.Flags().Int64(standbyIdleTimeoutFlag, 0, "Seconds after an acquired browser's last connection closes before standby (10-300); omit to leave unchanged")
	browserPoolsUpdateCmd.Flags().Bool("stealth", false, "Deprecated: enable challenge handling and, without a proxy flag, move direct egress to Kernel's default stealth proxy; prefer --challenge-handling and --proxy-mode")
	browserPoolsUpdateCmd.Flags().Bool("challenge-handling", false, "Set automatic challenge handling for newly warmed browsers; use --challenge-handling=false to disable, or omit to leave unchanged")
	browserPoolsUpdateCmd.Flags().Bool("captcha-solver", false, captchaSolverAliasHelp)
	browserPoolsUpdateCmd.Flags().Bool("headless", false, "Enable headless mode")
	browserPoolsUpdateCmd.Flags().Bool("kiosk", false, "Enable kiosk mode")
	browserPoolsUpdateCmd.Flags().String("memory", "", "Memory for newly-warmed browsers in the pool. Headless: '1GiB', '2GiB' or '4GiB'. Headful: '8GiB' or '16GiB'. Existing browsers keep their allocation; use --discard-all-idle to replace idle browsers")
	browserPoolsUpdateCmd.Flags().Bool("refresh-on-profile-update", false, "Flush idle browsers when the pool's profile is updated")
	browserPoolsUpdateCmd.Flags().Bool("start-replay", false, "Set whether replay recording starts automatically for future acquired browsers; use --start-replay=false to disable")
	browserPoolsUpdateCmd.Flags().String("profile-id", "", "Profile ID")
	browserPoolsUpdateCmd.Flags().String("profile-name", "", "Profile name")
	browserPoolsUpdateCmd.Flags().Bool("clear-profile", false, "Remove the pool profile")
	browserPoolsUpdateCmd.Flags().String("proxy-id", "", "ID of a proxy in the pool's project (mutually exclusive with --proxy-name, --proxy-mode, and --clear-proxy)")
	browserPoolsUpdateCmd.Flags().String("proxy-name", "", "Name of exactly one active proxy in the pool's project (mutually exclusive with --proxy-id, --proxy-mode, and --clear-proxy)")
	browserPoolsUpdateCmd.Flags().String("proxy-mode", "", proxyModeHelp+"; omit all proxy flags to keep the current proxy configuration")
	browserPoolsUpdateCmd.Flags().Bool("clear-proxy", false, "Remove the previously selected proxy (mutually exclusive with --proxy-id, --proxy-name, and --proxy-mode)")
	browserPoolsUpdateCmd.Flags().String("start-url", "", "Initial page to open for new browsers")
	browserPoolsUpdateCmd.Flags().Bool("clear-start-url", false, "Clear the pool start URL")
	browserPoolsUpdateCmd.Flags().StringSlice("extension", []string{}, "Extension IDs or names")
	browserPoolsUpdateCmd.Flags().Bool("clear-extensions", false, "Remove all pool extensions")
	browserPoolsUpdateCmd.Flags().StringSlice("private-host", nil, "Replace the destinations browsers in the pool reach directly through their own network instead of Kernel-managed egress (repeat or comma-separated, max 32). Accepts hostname patterns ('*.example.ts.net'), IPs ('10.1.30.63', '[fd00::1]'), and private CIDRs ('100.64.0.0/10'). Network flags replace the pool's whole network configuration, so pass --proxy-route and --allowed-host too to keep them; an omitted --allowed-host removes the pool's allowlist. Only applies to browsers created after the update")
	browserPoolsUpdateCmd.Flags().Bool("clear-private-hosts", false, "Remove the pool's network configuration (private-host override, proxy routes, and egress allowlist) and restore the default private ranges")
	browserPoolsUpdateCmd.Flags().StringArray("proxy-route", nil, "Replace the pool's proxy routes with HOST[,HOST...]=PROXY (repeatable, max 10 routes and 50 hosts per route). PROXY is an ID by default; use id:ID or name:NAME explicitly. Network flags replace the pool's whole network configuration, so pass --private-host and --allowed-host too to keep them; an omitted --allowed-host removes the pool's allowlist. Only applies to browsers created after the update. Requires proxy v3")
	browserPoolsUpdateCmd.Flags().Bool("clear-proxy-routes", false, "Remove the pool's proxy routes (combine with --private-host or --allowed-host to keep those settings; an omitted --allowed-host removes the pool's allowlist)")
	browserPoolsUpdateCmd.Flags().StringSlice("allowed-host", nil, "Set or replace the pool's egress allowlist (repeat or comma-separated, max 100), using the same entry rules as 'browsers create --allowed-host'. An empty list is invalid. Changing the allowlist automatically replaces idle browsers; leased browsers keep theirs until release, when it is reset to the new list or the browser is replaced. Network flags replace the pool's whole network configuration, so pass --private-host and --proxy-route too to keep them. Requires proxy v3")
	browserPoolsUpdateCmd.Flags().Bool("clear-allowed-hosts", false, "Remove the pool's egress allowlist and replace idle browsers (combine with --private-host or --proxy-route to keep those settings)")
	browserPoolsUpdateCmd.Flags().String("expected-network", "", "Optimistic concurrency precondition: exact network JSON object from the last pool response, or '{}' when it had none. Omit for an unconditional update")
	browserPoolsUpdateCmd.Flags().String("viewport", "", poolViewportFlagHelp+". Omit the flag to keep the current viewport")
	browserPoolsUpdateCmd.Flags().String("chrome-policy", "", "Custom Chrome enterprise policy as a JSON object")
	browserPoolsUpdateCmd.Flags().String("chrome-policy-file", "", "Read Chrome enterprise policy (JSON object) from a file (use '-' for stdin)")
	browserPoolsUpdateCmd.Flags().Bool("clear-chrome-policy", false, "Remove the pool's custom Chrome enterprise policy")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("chrome-policy", "chrome-policy-file")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("private-host", "clear-private-hosts")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("proxy-route", "clear-proxy-routes")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("proxy-route", "clear-private-hosts")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("clear-proxy-routes", "clear-private-hosts")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("allowed-host", "clear-allowed-hosts")
	browserPoolsUpdateCmd.MarkFlagsMutuallyExclusive("allowed-host", "clear-private-hosts")
	browserPoolsUpdateCmd.Flags().String("telemetry", "", "Update pool telemetry: --telemetry=all (reset to default set), --telemetry=off (disable), or merge a comma-separated category list into the current selection. Applies only to browsers warmed after the update. "+telemetryCategoryFlagHelp)
	browserPoolsUpdateCmd.Flags().String("telemetry-cdp-exclude", "", "Leave the named CDP methods out of control telemetry's cdp_command events, comma-separated (e.g. Input.dispatchMouseEvent,Page.captureScreenshot); --telemetry-cdp-exclude=none clears the list. Excluded commands are still relayed to the browser, they just produce no event")
	browserPoolsUpdateCmd.Flags().Bool("discard-all-idle", false, "Discard all idle browsers")
	addJSONOutputFlag(browserPoolsUpdateCmd)

	browserPoolsDeleteCmd.Flags().Bool("force", false, "Force delete even if browsers are leased")

	browserPoolsAcquireCmd.Flags().Int64("timeout", 0, "Acquire timeout in seconds")
	browserPoolsAcquireCmd.Flags().String("name", "", "Optional name for the acquired session (applies to this lease; cleared on release)")
	browserPoolsAcquireCmd.Flags().String("start-url", "", "URL to navigate the acquired browser to, overriding the pool's start URL for this acquire only (best-effort)")
	browserPoolsAcquireCmd.Flags().Bool("start-replay", false, "Start replay recording immediately for this acquired browser; omit to use the pool's configured default, or use --start-replay=false to disable it for this lease")
	browserPoolsAcquireCmd.Flags().StringArray("tag", nil, "Set a tag KEY=VALUE on the acquired session (repeatable; applies to this lease)")
	browserPoolsAcquireCmd.Flags().String("telemetry", "", "Telemetry override for this lease only: --telemetry=all (reset to default set), --telemetry=off (disable), or merge a comma-separated category list into the pool's config. "+telemetryCategoryFlagHelp)
	browserPoolsAcquireCmd.Flags().String("profile-id", "", "Profile ID to load into the acquired browser for this lease (mutually exclusive with --profile-name; the browser is destroyed and replaced on release)")
	browserPoolsAcquireCmd.Flags().String("profile-name", "", "Profile name to load into the acquired browser for this lease (mutually exclusive with --profile-id; the browser is destroyed and replaced on release)")
	browserPoolsAcquireCmd.Flags().Bool("save-changes", false, "If set, save changes back to the acquire-time profile when the session ends")
	browserPoolsAcquireCmd.Flags().String("timezone", "", "Override the session timezone (IANA, e.g. Europe/Berlin); omit to keep the browser's current timezone")
	browserPoolsAcquireCmd.Flags().String("locale", "", "Override the session locale (supported canonical BCP 47, e.g. de-DE); omit to keep the browser's current locale")
	browserPoolsAcquireCmd.Flags().StringArray("vault", nil, "Project vault ID or name to link to the lease (repeatable, max 20; the browser is replaced on release)")
	browserPoolsAcquireCmd.Flags().String("telemetry-cdp-exclude", "", "Leave the named CDP methods out of control telemetry's cdp_command events, comma-separated (e.g. Input.dispatchMouseEvent,Page.captureScreenshot); --telemetry-cdp-exclude=none clears the list. Excluded commands are still relayed to the browser, they just produce no event")
	addJSONOutputFlag(browserPoolsAcquireCmd)

	browserPoolsReleaseCmd.Flags().String("session-id", "", "Browser session ID to release")
	_ = browserPoolsReleaseCmd.MarkFlagRequired("session-id")
	browserPoolsReleaseCmd.Flags().Bool("reuse", true, "Reuse the browser unless it has an acquire-time profile or linked vaults; false always replaces it")

	browserPoolsCmd.AddCommand(browserPoolsListCmd)
	browserPoolsCmd.AddCommand(browserPoolsCreateCmd)
	browserPoolsCmd.AddCommand(browserPoolsGetCmd)
	browserPoolsCmd.AddCommand(browserPoolsUpdateCmd)
	browserPoolsCmd.AddCommand(browserPoolsDeleteCmd)
	browserPoolsCmd.AddCommand(browserPoolsAcquireCmd)
	browserPoolsCmd.AddCommand(browserPoolsReleaseCmd)
	browserPoolsCmd.AddCommand(browserPoolsFlushCmd)
}

func runBrowserPoolsList(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	out, _ := cmd.Flags().GetString("output")
	name, _ := cmd.Flags().GetString("name")
	query, _ := cmd.Flags().GetString("query")
	limit, _ := cmd.Flags().GetInt("limit")
	offset, _ := cmd.Flags().GetInt("offset")
	region, _ := cmd.Flags().GetString("region")
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.List(cmd.Context(), BrowserPoolsListInput{Name: name, Query: query, Limit: limit, Offset: offset, Region: region, Output: out})
}

func runBrowserPoolsCreate(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)

	name, _ := cmd.Flags().GetString("name")
	if len(args) > 0 && args[0] != "" {
		if cmd.Flags().Changed("name") {
			return fmt.Errorf("cannot specify pool name as both a positional argument and --name flag")
		}
		name = args[0]
	}
	size, _ := cmd.Flags().GetInt64("size")
	fillRate, _ := cmd.Flags().GetInt64("fill-rate")
	timeout, _ := cmd.Flags().GetInt64("timeout")
	stealth, _ := cmd.Flags().GetBool("stealth")
	headless, _ := cmd.Flags().GetBool("headless")
	kiosk, _ := cmd.Flags().GetBool("kiosk")
	memory, _ := cmd.Flags().GetString("memory")
	refreshOnProfileUpdate, _ := cmd.Flags().GetBool("refresh-on-profile-update")
	startReplay, _ := cmd.Flags().GetBool("start-replay")
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")
	proxyID, _ := cmd.Flags().GetString("proxy-id")
	proxyName, _ := cmd.Flags().GetString("proxy-name")
	proxyMode, _ := cmd.Flags().GetString("proxy-mode")
	region, _ := cmd.Flags().GetString("region")
	privateHosts, _ := cmd.Flags().GetStringSlice("private-host")
	proxyRoutes, _ := cmd.Flags().GetStringArray("proxy-route")
	allowedHosts, _ := cmd.Flags().GetStringSlice("allowed-host")
	startURL, _ := cmd.Flags().GetString("start-url")
	extensions, _ := cmd.Flags().GetStringSlice("extension")
	viewport, _ := cmd.Flags().GetString("viewport")
	chromePolicy, _ := cmd.Flags().GetString("chrome-policy")
	chromePolicyFile, _ := cmd.Flags().GetString("chrome-policy-file")
	telemetry, _ := cmd.Flags().GetString("telemetry")
	telemetryCdpExclude, _ := cmd.Flags().GetString("telemetry-cdp-exclude")
	output, _ := cmd.Flags().GetString("output")

	in := BrowserPoolsCreateInput{
		Name:                   name,
		Size:                   size,
		FillRate:               Int64Flag{Set: cmd.Flags().Changed("fill-rate"), Value: fillRate},
		TimeoutSeconds:         timeout,
		StandbyIdleTimeout:     readInt64Flag(cmd.Flags(), standbyIdleTimeoutFlag),
		Stealth:                BoolFlag{Set: cmd.Flags().Changed("stealth"), Value: stealth},
		CaptchaSolver:          readBoolFlag(cmd.Flags(), "captcha-solver"),
		ChallengeHandling:      readBoolFlag(cmd.Flags(), "challenge-handling"),
		Headless:               BoolFlag{Set: cmd.Flags().Changed("headless"), Value: headless},
		Kiosk:                  BoolFlag{Set: cmd.Flags().Changed("kiosk"), Value: kiosk},
		Memory:                 memory,
		RefreshOnProfileUpdate: BoolFlag{Set: cmd.Flags().Changed("refresh-on-profile-update"), Value: refreshOnProfileUpdate},
		StartReplay:            BoolFlag{Set: cmd.Flags().Changed("start-replay"), Value: startReplay},
		ProfileID:              profileID,
		ProfileName:            profileName,
		ProxyID:                proxyID,
		ProxyName:              proxyName,
		ProxyMode:              proxyMode,
		Region:                 region,
		PrivateHosts:           privateHosts,
		ProxyRoutes:            proxyRoutes,
		AllowedHosts:           allowedHosts,
		AllowedHostsProvided:   cmd.Flags().Changed("allowed-host"),
		StartURL:               startURL,
		Extensions:             extensions,
		Viewport:               viewport,
		ChromePolicy:           chromePolicy,
		ChromePolicyFile:       chromePolicyFile,
		Telemetry:              telemetry,
		TelemetryCdpExclude:    telemetryCdpExclude,
		Output:                 output,
	}

	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Create(cmd.Context(), in)
}

func runBrowserPoolsGet(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	out, _ := cmd.Flags().GetString("output")
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Get(cmd.Context(), BrowserPoolsGetInput{IDOrName: args[0], Output: out})
}

func runBrowserPoolsUpdate(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)

	name, _ := cmd.Flags().GetString("name")
	size, _ := cmd.Flags().GetInt64("size")
	fillRate, _ := cmd.Flags().GetInt64("fill-rate")
	timeout, _ := cmd.Flags().GetInt64("timeout")
	stealth, _ := cmd.Flags().GetBool("stealth")
	headless, _ := cmd.Flags().GetBool("headless")
	kiosk, _ := cmd.Flags().GetBool("kiosk")
	memory, _ := cmd.Flags().GetString("memory")
	refreshOnProfileUpdate, _ := cmd.Flags().GetBool("refresh-on-profile-update")
	startReplay, _ := cmd.Flags().GetBool("start-replay")
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")
	clearProfile, _ := cmd.Flags().GetBool("clear-profile")
	proxyID, _ := cmd.Flags().GetString("proxy-id")
	proxyName, _ := cmd.Flags().GetString("proxy-name")
	proxyMode, _ := cmd.Flags().GetString("proxy-mode")
	clearProxy, _ := cmd.Flags().GetBool("clear-proxy")
	startURL, _ := cmd.Flags().GetString("start-url")
	clearStartURL, _ := cmd.Flags().GetBool("clear-start-url")
	extensions, _ := cmd.Flags().GetStringSlice("extension")
	clearExtensions, _ := cmd.Flags().GetBool("clear-extensions")
	privateHosts, _ := cmd.Flags().GetStringSlice("private-host")
	clearPrivateHosts, _ := cmd.Flags().GetBool("clear-private-hosts")
	proxyRoutes, _ := cmd.Flags().GetStringArray("proxy-route")
	clearProxyRoutes, _ := cmd.Flags().GetBool("clear-proxy-routes")
	allowedHosts, _ := cmd.Flags().GetStringSlice("allowed-host")
	clearAllowedHosts, _ := cmd.Flags().GetBool("clear-allowed-hosts")
	expectedNetwork, _ := cmd.Flags().GetString("expected-network")
	viewport, _ := cmd.Flags().GetString("viewport")
	chromePolicy, _ := cmd.Flags().GetString("chrome-policy")
	chromePolicyFile, _ := cmd.Flags().GetString("chrome-policy-file")
	clearChromePolicy, _ := cmd.Flags().GetBool("clear-chrome-policy")
	telemetry, _ := cmd.Flags().GetString("telemetry")
	telemetryCdpExclude, _ := cmd.Flags().GetString("telemetry-cdp-exclude")
	discardIdle, _ := cmd.Flags().GetBool("discard-all-idle")
	output, _ := cmd.Flags().GetString("output")

	in := BrowserPoolsUpdateInput{
		IDOrName:               args[0],
		Name:                   name,
		Size:                   size,
		FillRate:               Int64Flag{Set: cmd.Flags().Changed("fill-rate"), Value: fillRate},
		TimeoutSeconds:         timeout,
		StandbyIdleTimeout:     readInt64Flag(cmd.Flags(), standbyIdleTimeoutFlag),
		Stealth:                BoolFlag{Set: cmd.Flags().Changed("stealth"), Value: stealth},
		CaptchaSolver:          readBoolFlag(cmd.Flags(), "captcha-solver"),
		ChallengeHandling:      readBoolFlag(cmd.Flags(), "challenge-handling"),
		Headless:               BoolFlag{Set: cmd.Flags().Changed("headless"), Value: headless},
		Kiosk:                  BoolFlag{Set: cmd.Flags().Changed("kiosk"), Value: kiosk},
		Memory:                 memory,
		RefreshOnProfileUpdate: BoolFlag{Set: cmd.Flags().Changed("refresh-on-profile-update"), Value: refreshOnProfileUpdate},
		StartReplay:            BoolFlag{Set: cmd.Flags().Changed("start-replay"), Value: startReplay},
		ProfileID:              profileID,
		ProfileName:            profileName,
		ClearProfile:           clearProfile,
		ProxyID:                proxyID,
		ProxyName:              proxyName,
		ProxyMode:              proxyMode,
		ClearProxy:             clearProxy,
		StartURL:               startURL,
		ClearStartURL:          clearStartURL,
		Extensions:             extensions,
		ClearExtensions:        clearExtensions,
		PrivateHosts:           privateHosts,
		ClearPrivateHosts:      clearPrivateHosts,
		ProxyRoutes:            proxyRoutes,
		ClearProxyRoutes:       clearProxyRoutes,
		AllowedHosts:           allowedHosts,
		AllowedHostsProvided:   cmd.Flags().Changed("allowed-host"),
		ClearAllowedHosts:      clearAllowedHosts,
		ExpectedNetwork:        expectedNetwork,
		ExpectedNetworkSet:     cmd.Flags().Changed("expected-network"),
		Viewport:               viewport,
		ChromePolicy:           chromePolicy,
		ChromePolicyFile:       chromePolicyFile,
		ClearChromePolicy:      clearChromePolicy,
		Telemetry:              telemetry,
		TelemetryCdpExclude:    telemetryCdpExclude,
		DiscardAllIdle:         BoolFlag{Set: cmd.Flags().Changed("discard-all-idle"), Value: discardIdle},
		Output:                 output,
	}

	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Update(cmd.Context(), in)
}

func runBrowserPoolsDelete(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	force, _ := cmd.Flags().GetBool("force")
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Delete(cmd.Context(), BrowserPoolsDeleteInput{IDOrName: args[0], Force: force})
}

func runBrowserPoolsAcquire(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	timeout, _ := cmd.Flags().GetInt64("timeout")
	name, _ := cmd.Flags().GetString("name")
	startURL, _ := cmd.Flags().GetString("start-url")
	startReplay, _ := cmd.Flags().GetBool("start-replay")
	tags, _ := tagsFromFlag(cmd, "tag")
	telemetry, _ := cmd.Flags().GetString("telemetry")
	telemetryCdpExclude, _ := cmd.Flags().GetString("telemetry-cdp-exclude")
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")
	saveChanges, _ := cmd.Flags().GetBool("save-changes")
	timezone, _ := cmd.Flags().GetString("timezone")
	locale, _ := cmd.Flags().GetString("locale")
	vaults, _ := cmd.Flags().GetStringArray("vault")
	if cmd.Flags().Changed("vault") && len(vaults) == 0 {
		return fmt.Errorf("--vault requires a vault ID or name")
	}
	output, _ := cmd.Flags().GetString("output")
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Acquire(cmd.Context(), BrowserPoolsAcquireInput{
		IDOrName:            args[0],
		TimeoutSeconds:      timeout,
		Name:                name,
		StartURL:            startURL,
		Tags:                tags,
		Telemetry:           telemetry,
		TelemetryCdpExclude: telemetryCdpExclude,
		StartReplay:         BoolFlag{Set: cmd.Flags().Changed("start-replay"), Value: startReplay},
		ProfileID:           profileID,
		ProfileName:         profileName,
		ProfileSaveChanges:  saveChanges,
		Timezone:            timezone,
		Locale:              locale,
		Vaults:              vaults,
		Output:              output,
	})
}

func runBrowserPoolsRelease(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	sessionID, _ := cmd.Flags().GetString("session-id")
	reuse, _ := cmd.Flags().GetBool("reuse")
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Release(cmd.Context(), BrowserPoolsReleaseInput{
		IDOrName:  args[0],
		SessionID: sessionID,
		Reuse:     BoolFlag{Set: cmd.Flags().Changed("reuse"), Value: reuse},
	})
}

func runBrowserPoolsFlush(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	c := BrowserPoolsCmd{client: &client.BrowserPools}
	return c.Flush(cmd.Context(), BrowserPoolsFlushInput{IDOrName: args[0]})
}

// resolvePoolProfile validates and resolves a pool profile selection. Browser
// pools have their own profile type with no save_changes; this helper works for
// both create and update param types by returning the resolved id/name plus
// whether a profile was selected at all.
func resolvePoolProfile(profileID, profileName string) (id, name string, set bool, err error) {
	if profileID != "" && profileName != "" {
		return "", "", false, fmt.Errorf("must specify at most one of --profile-id or --profile-name")
	}
	if profileID == "" && profileName == "" {
		return "", "", false, nil
	}
	return profileID, profileName, true, nil
}

func validateStartURLFlag(startURL string) error {
	if strings.HasPrefix(startURL, "-") {
		return fmt.Errorf("--start-url requires a URL value")
	}
	return nil
}

func buildExtensionsParam(extensions []string) []kernel.BrowserExtensionParam {
	if len(extensions) == 0 {
		return nil
	}

	var result []kernel.BrowserExtensionParam
	for _, ext := range extensions {
		val := strings.TrimSpace(ext)
		if val == "" {
			continue
		}
		item := kernel.BrowserExtensionParam{}
		if cuidRegex.MatchString(val) {
			item.ID = kernel.String(val)
		} else {
			item.Name = kernel.String(val)
		}
		result = append(result, item)
	}
	return result
}

func buildViewportParam(viewport string) (*kernel.BrowserViewportParam, error) {
	if viewport == "" {
		return nil, nil
	}

	width, height, refreshRate, err := parseViewport(viewport)
	if err != nil {
		return nil, fmt.Errorf("invalid viewport format: %v", err)
	}

	vp := kernel.BrowserViewportParam{
		Width:  width,
		Height: height,
	}
	if refreshRate > 0 {
		vp.RefreshRate = kernel.Int(refreshRate)
	}
	return &vp, nil
}

// formatFillRate shows the stored rate, including 0 (the pool then fills at
// the minimum of one browser per minute); only a missing value is shown as "-".
func formatFillRate(rate int64, present bool) string {
	if !present {
		return "-"
	}
	return fmt.Sprintf("%d%%", rate)
}

func formatProfile(profile kernel.BrowserPoolBrowserPoolConfigProfile) string {
	return util.FirstOrDash(profile.Name, profile.ID)
}

func formatExtensions(extensions []kernel.BrowserExtension) string {
	var names []string
	for _, ext := range extensions {
		if name := util.FirstOrDash(ext.Name, ext.ID); name != "-" {
			names = append(names, name)
		}
	}
	return util.JoinOrDash(names...)
}

func formatChromePolicy(policy map[string]any) string {
	if len(policy) == 0 {
		return "-"
	}

	data, err := json.Marshal(policy)
	if err != nil {
		return fmt.Sprintf("%v", policy)
	}

	return string(data)
}

func formatViewport(viewport kernel.BrowserViewport) string {
	if viewport.Width == 0 || viewport.Height == 0 {
		return "-"
	}
	s := fmt.Sprintf("%dx%d", viewport.Width, viewport.Height)
	if viewport.RefreshRate > 0 {
		s += fmt.Sprintf("@%d", viewport.RefreshRate)
	}
	return s
}
