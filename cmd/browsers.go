package cmd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kernel/cli/pkg/interactive"
	"github.com/kernel/cli/pkg/table"
	"github.com/kernel/cli/pkg/termctl"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/param"
	"github.com/kernel/kernel-go-sdk/packages/ssestream"
	"github.com/kernel/kernel-go-sdk/shared"
	"github.com/pterm/pterm"
	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// BrowsersService defines the subset of the Kernel SDK browser client that we use.
// See https://github.com/kernel/kernel-go-sdk/blob/main/browser.go
type BrowsersService interface {
	Get(ctx context.Context, idOrName string, query kernel.BrowserGetParams, opts ...option.RequestOption) (res *kernel.BrowserGetResponse, err error)
	List(ctx context.Context, query kernel.BrowserListParams, opts ...option.RequestOption) (res *pagination.PageTokenPagination[kernel.BrowserListResponse], err error)
	New(ctx context.Context, body kernel.BrowserNewParams, opts ...option.RequestOption) (res *kernel.BrowserNewResponse, err error)
	Update(ctx context.Context, idOrName string, body kernel.BrowserUpdateParams, opts ...option.RequestOption) (res *kernel.BrowserUpdateResponse, err error)
	DeleteByID(ctx context.Context, idOrName string, opts ...option.RequestOption) (err error)
	Curl(ctx context.Context, idOrName string, body kernel.BrowserCurlParams, opts ...option.RequestOption) (*kernel.BrowserCurlResponse, error)
	HTTPClient(id string, opts ...option.RequestOption) (*http.Client, error)
	LoadExtensions(ctx context.Context, idOrName string, body kernel.BrowserLoadExtensionsParams, opts ...option.RequestOption) (err error)
	Repl(ctx context.Context, idOrName string, body kernel.BrowserReplParams, opts ...option.RequestOption) (res *kernel.BrowserReplResult, err error)
	SaveProfile(ctx context.Context, idOrName string, body kernel.BrowserSaveProfileParams, opts ...option.RequestOption) (res *kernel.Profile, err error)
}

// BrowserLiveViewService defines the subset we use for scoped browser live views.
type BrowserLiveViewService interface {
	New(ctx context.Context, idOrName string, body kernel.BrowserLiveViewNewParams, opts ...option.RequestOption) (res *kernel.BrowserLiveView, err error)
}

// BrowserReplaysService defines the subset we use for browser replays.
type BrowserReplaysService interface {
	List(ctx context.Context, idOrName string, opts ...option.RequestOption) (res *[]kernel.BrowserReplayListResponse, err error)
	Download(ctx context.Context, replayID string, query kernel.BrowserReplayDownloadParams, opts ...option.RequestOption) (res *http.Response, err error)
	Start(ctx context.Context, idOrName string, body kernel.BrowserReplayStartParams, opts ...option.RequestOption) (res *kernel.BrowserReplayStartResponse, err error)
	Stop(ctx context.Context, replayID string, body kernel.BrowserReplayStopParams, opts ...option.RequestOption) (err error)
}

// BrowserFSService defines the subset we use for browser filesystem APIs.
type BrowserFSService interface {
	NewDirectory(ctx context.Context, idOrName string, body kernel.BrowserFNewDirectoryParams, opts ...option.RequestOption) (err error)
	DeleteDirectory(ctx context.Context, idOrName string, body kernel.BrowserFDeleteDirectoryParams, opts ...option.RequestOption) (err error)
	DeleteFile(ctx context.Context, idOrName string, body kernel.BrowserFDeleteFileParams, opts ...option.RequestOption) (err error)
	DownloadDirZip(ctx context.Context, idOrName string, query kernel.BrowserFDownloadDirZipParams, opts ...option.RequestOption) (res *http.Response, err error)
	FileInfo(ctx context.Context, idOrName string, query kernel.BrowserFFileInfoParams, opts ...option.RequestOption) (res *kernel.BrowserFFileInfoResponse, err error)
	ListFiles(ctx context.Context, idOrName string, query kernel.BrowserFListFilesParams, opts ...option.RequestOption) (res *[]kernel.BrowserFListFilesResponse, err error)
	Move(ctx context.Context, idOrName string, body kernel.BrowserFMoveParams, opts ...option.RequestOption) (err error)
	ReadFile(ctx context.Context, idOrName string, query kernel.BrowserFReadFileParams, opts ...option.RequestOption) (res *http.Response, err error)
	SetFilePermissions(ctx context.Context, idOrName string, body kernel.BrowserFSetFilePermissionsParams, opts ...option.RequestOption) (err error)
	Upload(ctx context.Context, idOrName string, body kernel.BrowserFUploadParams, opts ...option.RequestOption) (err error)
	UploadZip(ctx context.Context, idOrName string, body kernel.BrowserFUploadZipParams, opts ...option.RequestOption) (err error)
	WriteFile(ctx context.Context, idOrName string, contents io.Reader, body kernel.BrowserFWriteFileParams, opts ...option.RequestOption) (err error)
}

// BrowserProcessService defines the subset we use for browser process APIs.
type BrowserProcessService interface {
	Exec(ctx context.Context, idOrName string, body kernel.BrowserProcessExecParams, opts ...option.RequestOption) (res *kernel.BrowserProcessExecResponse, err error)
	Kill(ctx context.Context, processID string, params kernel.BrowserProcessKillParams, opts ...option.RequestOption) (res *kernel.BrowserProcessKillResponse, err error)
	Resize(ctx context.Context, processID string, params kernel.BrowserProcessResizeParams, opts ...option.RequestOption) (res *kernel.BrowserProcessResizeResponse, err error)
	Spawn(ctx context.Context, idOrName string, body kernel.BrowserProcessSpawnParams, opts ...option.RequestOption) (res *kernel.BrowserProcessSpawnResponse, err error)
	Status(ctx context.Context, processID string, query kernel.BrowserProcessStatusParams, opts ...option.RequestOption) (res *kernel.BrowserProcessStatusResponse, err error)
	Stdin(ctx context.Context, processID string, params kernel.BrowserProcessStdinParams, opts ...option.RequestOption) (res *kernel.BrowserProcessStdinResponse, err error)
	StdoutStreamStreaming(ctx context.Context, processID string, query kernel.BrowserProcessStdoutStreamParams, opts ...option.RequestOption) (stream *ssestream.Stream[kernel.BrowserProcessStdoutStreamResponse])
}

// BrowserFWatchService defines the subset we use for browser filesystem watch APIs.
type BrowserFWatchService interface {
	EventsStreaming(ctx context.Context, watchID string, query kernel.BrowserFWatchEventsParams, opts ...option.RequestOption) (stream *ssestream.Stream[kernel.BrowserFWatchEventsResponse])
	Start(ctx context.Context, idOrName string, body kernel.BrowserFWatchStartParams, opts ...option.RequestOption) (res *kernel.BrowserFWatchStartResponse, err error)
	Stop(ctx context.Context, watchID string, body kernel.BrowserFWatchStopParams, opts ...option.RequestOption) (err error)
}

// BrowserLogService defines the subset we use for browser log APIs.
type BrowserLogService interface {
	StreamStreaming(ctx context.Context, idOrName string, query kernel.BrowserLogStreamParams, opts ...option.RequestOption) (stream *ssestream.Stream[shared.LogEvent])
}

// BrowserComputerService defines the subset we use for OS-level mouse & screen.
type BrowserComputerService interface {
	Batch(ctx context.Context, idOrName string, body kernel.BrowserComputerBatchParams, opts ...option.RequestOption) (err error)
	CaptureScreenshot(ctx context.Context, idOrName string, body kernel.BrowserComputerCaptureScreenshotParams, opts ...option.RequestOption) (res *http.Response, err error)
	ClickMouse(ctx context.Context, idOrName string, body kernel.BrowserComputerClickMouseParams, opts ...option.RequestOption) (err error)
	DragMouse(ctx context.Context, idOrName string, body kernel.BrowserComputerDragMouseParams, opts ...option.RequestOption) (err error)
	GetMousePosition(ctx context.Context, idOrName string, opts ...option.RequestOption) (res *kernel.BrowserComputerGetMousePositionResponse, err error)
	MoveMouse(ctx context.Context, idOrName string, body kernel.BrowserComputerMoveMouseParams, opts ...option.RequestOption) (err error)
	PressKey(ctx context.Context, idOrName string, body kernel.BrowserComputerPressKeyParams, opts ...option.RequestOption) (err error)
	ReadClipboard(ctx context.Context, idOrName string, opts ...option.RequestOption) (res *kernel.BrowserComputerReadClipboardResponse, err error)
	Scroll(ctx context.Context, idOrName string, body kernel.BrowserComputerScrollParams, opts ...option.RequestOption) (err error)
	SetCursorVisibility(ctx context.Context, idOrName string, body kernel.BrowserComputerSetCursorVisibilityParams, opts ...option.RequestOption) (res *kernel.BrowserComputerSetCursorVisibilityResponse, err error)
	TypeText(ctx context.Context, idOrName string, body kernel.BrowserComputerTypeTextParams, opts ...option.RequestOption) (err error)
	WriteClipboard(ctx context.Context, idOrName string, body kernel.BrowserComputerWriteClipboardParams, opts ...option.RequestOption) (err error)
}

// Regular expression to validate CUID2 identifiers (starts with a letter, 24 lowercase alphanumeric characters).
var cuidRegex = regexp.MustCompile(`^[a-z][a-z0-9]{23}$`)

const macOSViewportSizes = "800x520, 800x600, 1024x666, 1024x768, 1280x832, 1280x960, 1344x872, 1344x1008, 1512x982, 1600x1040, 1600x1200, 1920x1246, 2048x1330, 3024x1964"

const browserViewportFlagHelp = "Browser window WIDTHxHEIGHT[@RATE] in pixels and Hz (Linux: positive dimensions, at least 64x64 if headful; macOS: supported sizes at 60 Hz only)"

const macOSViewportHelp = `On macOS, --viewport accepts only these sizes: ` + macOSViewportSizes + `.
Only 60 Hz is accepted, and it is the default when @RATE is omitted.`

// getAvailableViewports returns suggested viewport configurations for Linux.
func getAvailableViewports() []string {
	return []string{
		"2560x1440@10",
		"1920x1080@25",
		"1920x1200@25",
		"1440x900@25",
		"1280x800@60",
		"1024x768@60",
		"1200x800@60",
	}
}

// parseViewport parses a viewport string (e.g., "1920x1080@25") and returns width, height, and refresh rate.
// Returns error if the format is invalid.
func parseViewport(viewport string) (width, height, refreshRate int64, err error) {
	parts := strings.Split(viewport, "@")
	var dimStr string
	if len(parts) == 1 {
		dimStr = parts[0]
		refreshRate = 0
	} else if len(parts) == 2 {
		dimStr = parts[0]
		rr, parseErr := strconv.ParseInt(parts[1], 10, 64)
		if parseErr != nil {
			return 0, 0, 0, fmt.Errorf("invalid refresh rate: %v", parseErr)
		}
		refreshRate = rr
	} else {
		return 0, 0, 0, fmt.Errorf("invalid viewport format")
	}

	dims := strings.Split(dimStr, "x")
	if len(dims) != 2 {
		return 0, 0, 0, fmt.Errorf("invalid viewport format, expected WIDTHxHEIGHT[@RATE]")
	}

	w, err := strconv.ParseInt(dims[0], 10, 64)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid width: %v", err)
	}
	h, err := strconv.ParseInt(dims[1], 10, 64)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid height: %v", err)
	}

	return w, h, refreshRate, nil
}

// availableRegions returns the geographic regions the API accepts for browser
// sessions and pools.
func availableRegions() []string {
	return []string{"us-east", "us-west", "eu-west", "ap-southeast"}
}

// parseRegionFlag validates a --region value. An empty value means the flag was
// not set, which lets the API apply its default (us-east) on create and means
// "all regions" when filtering a list.
func parseRegionFlag(region string) (string, error) {
	if region == "" {
		return "", nil
	}
	for _, r := range availableRegions() {
		if region == r {
			return region, nil
		}
	}
	return "", fmt.Errorf("invalid --region value: %s (must be one of %s)", region, strings.Join(availableRegions(), ", "))
}

// availableMemorySizes returns the memory sizes the API accepts for non-GPU
// browsers: 1GiB, 2GiB or 4GiB when headless, 8GiB or 16GiB when headful. The
// API rejects a size that does not match the browser's mode.
func availableMemorySizes() []string {
	return []string{"1GiB", "2GiB", "4GiB", "8GiB", "16GiB"}
}

// parseMemoryFlag validates a --memory value. An empty value means the flag was
// not set, which lets the API apply its default (1GiB headless, 8GiB headful).
func parseMemoryFlag(memory string) (kernel.BrowserMemoryRequest, error) {
	if memory == "" {
		return "", nil
	}
	for _, m := range availableMemorySizes() {
		if strings.EqualFold(memory, m) {
			return kernel.BrowserMemoryRequest(m), nil
		}
	}
	return "", fmt.Errorf("invalid --memory value: %s (must be one of %s)", memory, strings.Join(availableMemorySizes(), ", "))
}

// availableVideoMemorySizes returns the video memory (VRAM) sizes the API
// accepts for a GPU browser session.
func availableVideoMemorySizes() []string {
	return []string{"3GiB", "6GiB"}
}

// deprecatedVideoMemorySizes are aliases the API still accepts for 3GiB and
// 6GiB. They are sent unchanged so the API can track remaining usage.
func deprecatedVideoMemorySizes() []string {
	return []string{"2GiB", "4GiB"}
}

// parseVideoMemoryFlag validates a --video-memory value. An empty value means the
// flag was not set, which lets the API apply its default (3GiB).
func parseVideoMemoryFlag(videoMemory string) (kernel.BrowserVideoMemory, error) {
	if videoMemory == "" {
		return "", nil
	}
	for _, m := range append(availableVideoMemorySizes(), deprecatedVideoMemorySizes()...) {
		if strings.EqualFold(videoMemory, m) {
			return kernel.BrowserVideoMemory(m), nil
		}
	}
	return "", fmt.Errorf("invalid --video-memory value: %s (must be one of %s)", videoMemory, strings.Join(availableVideoMemorySizes(), ", "))
}

// parseFingerprintOS validates the closed-beta browser fingerprint override.
// Omission preserves the browser's default fingerprint.
func parseFingerprintOS(os string) (kernel.BrowserFingerprintOs, error) {
	if os == "" {
		return "", nil
	}
	switch kernel.BrowserFingerprintOs(os) {
	case kernel.BrowserFingerprintOsLinux, kernel.BrowserFingerprintOsMacos:
		return kernel.BrowserFingerprintOs(os), nil
	default:
		return "", fmt.Errorf("invalid --fingerprint-os value: %s (must be linux or macos)", os)
	}
}

// parseBrowserPlatformOS validates the operating system of the browser host.
// This is distinct from --fingerprint-os, which only changes what a Linux
// browser reports to websites.
func parseBrowserPlatformOS(os string) (kernel.BrowserOs, error) {
	if os == "" {
		return "", nil
	}
	switch kernel.BrowserOs(os) {
	case kernel.BrowserOsLinux, kernel.BrowserOsMacos:
		return kernel.BrowserOs(os), nil
	default:
		return "", fmt.Errorf("invalid --platform-os value: %s (must be linux or macos)", os)
	}
}

const standbyIdleTimeoutFlag = "standby-idle-timeout-seconds"

func parseStandbyIdleTimeout(flag Int64Flag) (param.Opt[int64], error) {
	if !flag.Set {
		return param.Opt[int64]{}, nil
	}
	if flag.Value < 10 || flag.Value > 300 {
		return param.Opt[int64]{}, fmt.Errorf("invalid --%s value: %d (must be between 10 and 300 seconds)", standbyIdleTimeoutFlag, flag.Value)
	}
	return kernel.Int(flag.Value), nil
}

func buildBrowserBandwidthParam(download, upload Int64Flag) (kernel.BrowserBandwidthParam, error) {
	var bandwidth kernel.BrowserBandwidthParam
	if download.Set {
		if download.Value < 1 || download.Value > 300 {
			return bandwidth, fmt.Errorf("invalid --bandwidth-download-mbps value: %d (must be between 1 and 300)", download.Value)
		}
		bandwidth.DownloadMbps = kernel.Int(download.Value)
	}
	if upload.Set {
		if upload.Value < 1 || upload.Value > 300 {
			return bandwidth, fmt.Errorf("invalid --bandwidth-upload-mbps value: %d (must be between 1 and 300)", upload.Value)
		}
		bandwidth.UploadMbps = kernel.Int(upload.Value)
	}
	return bandwidth, nil
}

// maxPrivateHosts mirrors the API's cap on network.private_hosts entries.
const maxPrivateHosts = 32

// normalizePrivateHosts trims --private-host values and drops empty ones, so a
// trailing comma or a quoted empty value never reaches the API.
func normalizePrivateHosts(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if v := strings.TrimSpace(h); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// buildNetworkParam folds --private-host into the API's network configuration.
// Omitting the list keeps the API's default private ranges, so an empty result
// leaves the network field off the request entirely.
func buildNetworkParam(privateHosts []string) (kernel.BrowserNetworkConfigParam, error) {
	network := kernel.BrowserNetworkConfigParam{}
	hosts := normalizePrivateHosts(privateHosts)

	if len(hosts) > maxPrivateHosts {
		return network, fmt.Errorf("too many --private-host entries: %d (maximum %d)", len(hosts), maxPrivateHosts)
	}
	if len(hosts) > 0 {
		network.PrivateHosts = hosts
	}
	return network, nil
}

// maxAllowedHosts mirrors the API's cap on network.allowed_hosts entries.
const maxAllowedHosts = 100

// normalizeAllowedHosts trims --allowed-host values, drops empty ones, and
// enforces the API's entry cap. Entry syntax is validated by the API. A flag
// passed with no entries is an error ending in emptyHint, so it never falls
// back to unfiltered egress.
func normalizeAllowedHosts(hosts []string, provided bool, emptyHint string) ([]string, error) {
	out := normalizePrivateHosts(hosts)
	if (provided || len(hosts) > 0) && len(out) == 0 {
		return nil, fmt.Errorf("at least one --allowed-host entry is required; %s", emptyHint)
	}
	if len(out) > maxAllowedHosts {
		return nil, fmt.Errorf("too many --allowed-host entries: %d (maximum %d)", len(out), maxAllowedHosts)
	}
	return out, nil
}

const (
	maxProxyRoutes     = 10
	maxProxyRouteHosts = 50
)

// parseProxyRoutes converts each --proxy-route HOST[,HOST...]=ID|id:ID|name:NAME
// into the SDK's create-only network parameter. Host semantics are validated by the API.
func parseProxyRoutes(values []string) ([]kernel.BrowserNetworkConfigProxyRouteParam, error) {
	if len(values) > maxProxyRoutes {
		return nil, fmt.Errorf("too many --proxy-route entries: %d (maximum %d)", len(values), maxProxyRoutes)
	}
	routes := make([]kernel.BrowserNetworkConfigProxyRouteParam, 0, len(values))
	for _, value := range values {
		hostList, selector, ok := strings.Cut(value, "=")
		if !ok || strings.TrimSpace(selector) == "" || strings.Contains(selector, "=") {
			return nil, fmt.Errorf("invalid --proxy-route %q: expected HOST[,HOST...]=PROXY", value)
		}
		hosts := strings.Split(hostList, ",")
		if len(hosts) > maxProxyRouteHosts {
			return nil, fmt.Errorf("too many hosts in --proxy-route: %d (maximum %d)", len(hosts), maxProxyRouteHosts)
		}
		for i, host := range hosts {
			hosts[i] = strings.TrimSpace(host)
			if hosts[i] == "" {
				return nil, fmt.Errorf("invalid --proxy-route %q: hosts must be non-empty", value)
			}
		}
		selector = strings.TrimSpace(selector)
		proxy := kernel.BrowserNetworkConfigProxyRouteProxyParam{}
		switch {
		case strings.HasPrefix(selector, "name:"):
			proxy.Name = kernel.Opt(strings.TrimSpace(strings.TrimPrefix(selector, "name:")))
			if proxy.Name.Value == "" {
				return nil, fmt.Errorf("invalid --proxy-route %q: proxy name must be non-empty", value)
			}
		case strings.HasPrefix(selector, "id:"):
			selector = strings.TrimSpace(strings.TrimPrefix(selector, "id:"))
			if selector == "" {
				return nil, fmt.Errorf("invalid --proxy-route %q: proxy ID must be non-empty", value)
			}
			proxy.ID = kernel.Opt(selector)
		default:
			proxy.ID = kernel.Opt(selector)
		}
		routes = append(routes, kernel.BrowserNetworkConfigProxyRouteParam{Hosts: hosts, Proxy: proxy})
	}
	return routes, nil
}

func formatProxyRoutes(network kernel.BrowserNetworkConfig) string {
	if len(network.ProxyRoutes) == 0 {
		return "-"
	}
	routes := make([]string, 0, len(network.ProxyRoutes))
	for _, route := range network.ProxyRoutes {
		proxy := route.Proxy.ID
		if proxy == "" {
			proxy = route.Proxy.Name
		}
		routes = append(routes, strings.Join(route.Hosts, ", ")+" = "+proxy)
	}
	return strings.Join(routes, "; ")
}

// formatAllowedHosts renders a session or pool egress allowlist for table
// output. A missing allowed_hosts list means egress is unfiltered.
func formatAllowedHosts(network kernel.BrowserNetworkConfig) string {
	if len(network.AllowedHosts) == 0 {
		return "-"
	}
	return strings.Join(network.AllowedHosts, ", ")
}

// formatPrivateHosts renders a network configuration for table output. A missing
// private_hosts list means the API's default private ranges apply; an explicit
// empty list means nothing routes around Kernel-managed egress.
func formatPrivateHosts(network kernel.BrowserNetworkConfig) string {
	if !network.JSON.PrivateHosts.Valid() {
		return "-"
	}
	if len(network.PrivateHosts) == 0 {
		return "none (all traffic uses Kernel-managed egress)"
	}
	return strings.Join(network.PrivateHosts, ", ")
}

// browserLocationRows shows the effective timezone and locale and their sources.
func browserLocationRows(location kernel.BrowserLocation) [][]string {
	if location.Timezone == "" && location.Locale == "" {
		return nil
	}
	return [][]string{
		{"Timezone", formatBrowserLocationField(location.Timezone, location.TimezoneSource)},
		{"Locale", formatBrowserLocationField(location.Locale, location.LocaleSource)},
	}
}

func formatBrowserLocationField(value string, source kernel.BrowserLocationSource) string {
	if value == "" {
		return "-"
	}
	if source == "" {
		return value
	}
	return fmt.Sprintf("%s (%s)", value, source)
}

func formatBrowserPlatform(platform kernel.BrowserPlatform) string {
	if platform.Os == "" {
		return string(kernel.BrowserOsLinux)
	}
	return string(platform.Os)
}

// formatVaultReferences renders the vaults linked to a session for table output,
// preferring each vault's name and falling back to its ID. It returns an empty
// string when no vaults are linked, so the row can be omitted entirely.
func formatVaultReferences(vaults []kernel.VaultReference) string {
	if len(vaults) == 0 {
		return ""
	}
	labels := make([]string, 0, len(vaults))
	for _, vault := range vaults {
		if vault.Name != "" {
			labels = append(labels, vault.Name)
			continue
		}
		labels = append(labels, vault.ID)
	}
	return strings.Join(labels, ", ")
}

// parseStringMapFlag parses repeated KEY=value flag values into a map. It returns a nil
// map when no values were given, so callers can distinguish "flag absent" from "flag set
// to an empty map".
func parseStringMapFlag(values []string, flagName string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}

	parsed := make(map[string]string, len(values))
	for _, pair := range values {
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid %s value: %s (expected KEY=value)", flagName, pair)
		}
		parsed[parts[0]] = parts[1]
	}

	return parsed, nil
}

// parseChromePolicy resolves the --chrome-policy / --chrome-policy-file inputs into a
// custom Chrome enterprise policy object. The two inputs are mutually exclusive (enforced
// by cobra); a file path of "-" reads stdin. It returns a nil map when neither input is
// set or the content is empty. An explicit empty object ("{}") yields a non-nil empty map.
// Generated chrome_policy params use omitzero, which drops empty maps; update callers that
// need to send {} must use the SDK's extra-fields escape hatch.
func parseChromePolicy(inline, file string) (map[string]any, error) {
	data := strings.TrimSpace(inline)
	if file != "" {
		var b []byte
		var err error
		if file == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(file)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read chrome policy file: %w", err)
		}
		data = strings.TrimSpace(string(b))
	}

	if data == "" {
		return nil, nil
	}

	policy := map[string]any{}
	if err := json.Unmarshal([]byte(data), &policy); err != nil {
		return nil, fmt.Errorf("invalid JSON in chrome policy (must be a JSON object): %w", err)
	}
	if policy == nil {
		// json.Unmarshal of the literal `null` succeeds but nils the map.
		return nil, fmt.Errorf("chrome policy must be a JSON object, not null")
	}
	return policy, nil
}

// parseKeyValueSpecs parses repeated KEY=VALUE flag values into a map. It
// returns the parsed pairs along with any specs that were malformed (missing
// "=" or an empty key), mirroring the kernel hypeman CLI convention.
func parseKeyValueSpecs(specs []string) (map[string]string, []string) {
	values := make(map[string]string)
	var malformed []string
	for _, spec := range specs {
		parts := strings.SplitN(spec, "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			malformed = append(malformed, spec)
			continue
		}
		values[parts[0]] = parts[1]
	}
	return values, malformed
}

// tagsFromFlag reads a repeated KEY=VALUE flag and parses it into a map,
// warning about any malformed entries. It returns the parsed tags (nil when no
// valid pairs are set) and whether the flag was provided on the command line.
//
// "Provided" keys off Changed, not len(specs): pflag records an empty `--tag=`
// as Changed-but-empty, and that must still count as provided so the update
// path rejects it (or `--tag= --clear-tags`) instead of silently ignoring it.
func tagsFromFlag(cmd *cobra.Command, flagName string) (map[string]string, bool) {
	provided := cmd.Flags().Changed(flagName)
	specs, _ := cmd.Flags().GetStringArray(flagName)
	tags, malformed := parseKeyValueSpecs(specs)
	for _, invalid := range malformed {
		pterm.Warning.Printf("Ignoring malformed tag: %s\n", invalid)
	}
	if len(tags) == 0 {
		return nil, provided
	}
	return tags, provided
}

// formatTags renders tags as a deterministic "k=v, k2=v2" string with keys
// sorted, for display in detail tables.
func formatTags(tags kernel.Tags) string {
	if len(tags) == 0 {
		return ""
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(tags))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, tags[k]))
	}
	return strings.Join(parts, ", ")
}

// Inputs for each command
type BrowsersCreateInput struct {
	TimeoutSeconds       int
	StandbyIdleTimeout   Int64Flag
	Stealth              BoolFlag
	CaptchaSolver        BoolFlag
	ChallengeHandling    BoolFlag
	Headless             BoolFlag
	GPU                  BoolFlag
	Memory               string
	VideoMemory          string
	FingerprintOS        string
	PlatformOS           string
	InvocationID         string
	Kiosk                BoolFlag
	ProfileID            string
	ProfileName          string
	ProfileSaveChanges   BoolFlag
	ProxyID              string
	ProxyName            string
	ProxyMode            string
	Region               string
	PrivateHosts         []string
	AllowedHosts         []string
	AllowedHostsProvided bool
	ProxyRoutes          []string
	DownloadMbps         Int64Flag
	UploadMbps           Int64Flag
	StartURL             string
	StartReplay          BoolFlag
	Timezone             string
	Locale               string
	Extensions           []string
	Vaults               []string
	Viewport             string
	Telemetry            string
	TelemetryCdpExclude  string
	TelemetryExport      string
	TelemetryStorage     string
	ChromePolicy         string
	ChromePolicyFile     string
	Name                 string
	Tags                 map[string]string
	Output               string
	// OnCreated runs after browser creation (e.g. --split). Returning abort=true
	// triggers rollback deletion of the newly created session; returning abort=false
	// with a non-nil error treats the error as a non-fatal warning (pane already live).
	OnCreated func(sessionID string) (abort bool, err error)
}

type BrowsersDeleteInput struct {
	Identifier string
}

type BrowsersViewInput struct {
	Identifier string
	Output     string
}

type BrowsersLiveViewCreateInput struct {
	Identifier    string
	Scope         string
	TtlSeconds    int64
	TtlSecondsSet bool
	Output        string
}

type BrowsersGetInput struct {
	Identifier     string
	IncludeCost    bool
	IncludeDeleted bool
	Output         string
}

type BrowsersSaveProfileInput struct {
	Identifier  string
	ProfileID   string
	ProfileName string
	Output      string
}

type BrowsersUpdateInput struct {
	Identifier          string
	ProxyID             string
	ProxyName           string
	ProxyMode           string
	ClearProxy          bool
	DisableDefaultProxy BoolFlag
	CaptchaSolver       BoolFlag
	ChallengeHandling   BoolFlag
	ProfileID           string
	ProfileName         string
	ProfileSaveChanges  BoolFlag
	Viewport            string
	Force               bool
	Telemetry           string
	TelemetryCdpExclude string
	Name                string
	SetName             bool
	ClearName           bool
	Tags                map[string]string
	TagsProvided        bool
	ClearTags           bool
	StartURL            string
	// Timezone and Locale set the session's location overrides when SetTimezone
	// and SetLocale are set; ClearTimezone and ClearLocale remove them.
	Timezone      string
	SetTimezone   bool
	ClearTimezone bool
	Locale        string
	SetLocale     bool
	ClearLocale   bool
	// AllowedHosts replaces the session's egress allowlist when
	// AllowedHostsProvided is set; ClearAllowedHosts removes it.
	AllowedHosts              []string
	AllowedHostsProvided      bool
	ClearAllowedHosts         bool
	ExpectedAllowlistRevision string
	MutationID                string
	DownloadMbps              Int64Flag
	UploadMbps                Int64Flag
	StandbyIdleTimeout        Int64Flag
	Output                    string
}

// BrowsersCmd is a cobra-independent command handler for browsers operations.
type BrowsersCmd struct {
	browsers            BrowsersService
	liveView            BrowserLiveViewService
	replays             BrowserReplaysService
	fs                  BrowserFSService
	fsWatch             BrowserFWatchService
	process             BrowserProcessService
	logs                BrowserLogService
	computer            BrowserComputerService
	playwright          BrowserPlaywrightService
	playwrightExecutors BrowserPlaywrightExecutorService
	telemetry           BrowserTelemetryService
	webmcp              BrowserWebMCPService
}

type BrowsersListInput struct {
	Output         string
	IncludeDeleted bool
	Status         string
	Limit          int
	Offset         int
	PageToken      string
	Query          string
	Region         string
	Tags           map[string]string
	Project        string
}

func (b BrowsersCmd) List(ctx context.Context, in BrowsersListInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	params := kernel.BrowserListParams{}
	// Use new Status parameter if provided, otherwise fall back to deprecated IncludeDeleted
	if in.Status != "" {
		switch in.Status {
		case "active":
			params.Status = kernel.BrowserListParamsStatusActive
		case "deleted":
			params.Status = kernel.BrowserListParamsStatusDeleted
		case "all":
			params.Status = kernel.BrowserListParamsStatusAll
		default:
			return fmt.Errorf("invalid --status value: %s (must be 'active', 'deleted', or 'all')", in.Status)
		}
	} else if in.IncludeDeleted {
		params.IncludeDeleted = kernel.Opt(true)
	}
	if in.Limit > 0 {
		params.Limit = kernel.Opt(int64(in.Limit))
	}
	if in.PageToken != "" {
		params.PageToken = kernel.Opt(in.PageToken)
	} else if in.Offset > 0 {
		params.Offset = kernel.Opt(int64(in.Offset))
	}
	if in.Query != "" {
		params.Query = kernel.Opt(in.Query)
	}
	region, err := parseRegionFlag(in.Region)
	if err != nil {
		return err
	}
	if region != "" {
		params.Region = kernel.BrowserListParamsRegion(region)
	}
	if len(in.Tags) > 0 {
		params.Tags = in.Tags
	}

	var response *http.Response
	page, err := b.browsers.List(ctx, params, option.WithResponseInto(&response))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	var browsers []kernel.BrowserListResponse
	if page != nil {
		browsers = page.Items
	}

	if in.Output == "json" {
		return util.PrintPrettyJSONSlice(browsers)
	}

	var nextToken string
	if response != nil {
		nextToken = response.Header.Get("X-Next-Page-Token")
	}
	if len(browsers) > 0 {
		printBrowserListTable(browsers, in.IncludeDeleted || in.Status == "deleted" || in.Status == "all")
	} else if nextToken != "" {
		pterm.Info.Println("No browser sessions on this page")
	} else {
		pterm.Info.Println("No running browsers found")
	}
	pterm.Printf("Items this page: %d Has more: %s\n", len(browsers), lo.Ternary(nextToken != "", "yes", "no"))
	if nextToken != "" {
		pterm.Printf("Next: %s\n", nextBrowserListCommand(in, nextToken))
	}
	return nil
}

func nextBrowserListCommand(in BrowsersListInput, token string) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	next := "kernel browsers list --page-token " + quote(token)
	if in.Limit > 0 {
		next += fmt.Sprintf(" --limit %d", in.Limit)
	}
	if in.IncludeDeleted {
		next += " --include-deleted"
	}
	for _, flag := range []struct{ name, value string }{
		{"--status", in.Status},
		{"--query", in.Query},
		{"--region", in.Region},
		{"--project", in.Project},
	} {
		if flag.value != "" {
			next += " " + flag.name + " " + quote(flag.value)
		}
	}
	tags := make([]string, 0, len(in.Tags))
	for key, value := range in.Tags {
		tags = append(tags, key+"="+value)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		next += " --tag " + quote(tag)
	}
	return next
}

func printBrowserListTable(browsers []kernel.BrowserListResponse, showDeletedAt bool) {
	// Prepare table data. leased_at is only present for leased pooled sessions,
	// so keep the column out of the table when no returned browser has a lease.
	showLeasedAt := false
	showReplay := false
	for _, browser := range browsers {
		showLeasedAt = showLeasedAt || !browser.LeasedAt.IsZero()
		showReplay = showReplay || browser.Replay.ReplayID != ""
	}
	headers := []string{"Browser ID", "Name", "Created At"}
	if showLeasedAt {
		headers = append(headers, "Leased At")
	}
	headers = append(headers, "Region", "Host OS", "Profile", "Pool")
	if showReplay {
		headers = append(headers, "Replay ID")
	}
	headers = append(headers, "CDP WS URL", "Live View URL")
	if showDeletedAt {
		headers = append(headers, "Deleted At")
	}
	tableData := pterm.TableData{headers}

	for _, browser := range browsers {
		profile := "-"
		if browser.Profile.Name != "" {
			profile = browser.Profile.Name
		} else if browser.Profile.ID != "" {
			profile = browser.Profile.ID
		}

		pool := "-"
		if browser.Pool.Name != "" {
			pool = browser.Pool.Name
		} else if browser.Pool.ID != "" {
			pool = browser.Pool.ID
		}

		row := []string{
			browser.SessionID,
			util.OrDash(browser.Name),
			util.FormatLocal(browser.CreatedAt),
		}
		if showLeasedAt {
			leasedAt := "-"
			if !browser.LeasedAt.IsZero() {
				leasedAt = util.FormatLocal(browser.LeasedAt)
			}
			row = append(row, leasedAt)
		}
		row = append(row,
			util.OrDash(string(browser.Region)),
			formatBrowserPlatform(browser.Platform),
			profile,
			pool,
		)
		if showReplay {
			row = append(row, util.OrDash(browser.Replay.ReplayID))
		}
		row = append(row,
			truncateURL(browser.CdpWsURL, 50),
			truncateURL(browser.BrowserLiveViewURL, 50),
		)

		if showDeletedAt {
			deletedAt := "-"
			if !browser.DeletedAt.IsZero() {
				deletedAt = util.FormatLocal(browser.DeletedAt)
			}
			row = append(row, deletedAt)
		}

		tableData = append(tableData, row)
	}

	PrintTableNoPad(tableData, true)
}

func (b BrowsersCmd) Create(ctx context.Context, in BrowsersCreateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if err := validateStartURLFlag(in.StartURL); err != nil {
		return err
	}
	if err := validateChallengeHandlingFlags(in.Stealth, in.ChallengeHandling, in.CaptchaSolver); err != nil {
		return err
	}
	vaults, err := buildBrowserVaults(in.Vaults)
	if err != nil {
		return err
	}
	bandwidth, err := buildBrowserBandwidthParam(in.DownloadMbps, in.UploadMbps)
	if err != nil {
		return err
	}
	params := kernel.BrowserNewParams{Vaults: vaults, Bandwidth: bandwidth}
	params.StandbyIdleTimeoutSeconds, err = parseStandbyIdleTimeout(in.StandbyIdleTimeout)
	if err != nil {
		return err
	}
	if in.TimeoutSeconds > 0 {
		params.TimeoutSeconds = kernel.Opt(int64(in.TimeoutSeconds))
	}
	if in.Stealth.Set {
		params.Stealth = kernel.Opt(in.Stealth.Value)
	}
	if in.ChallengeHandling.Set {
		params.ChallengeHandling = browserChallengeHandlingParam(in.ChallengeHandling.Value)
	} else if in.CaptchaSolver.Set {
		params.CaptchaSolver = browserCaptchaSolverParam(in.CaptchaSolver.Value)
	}
	if in.Headless.Set {
		params.Headless = kernel.Opt(in.Headless.Value)
	}
	if in.GPU.Set {
		params.GPU = kernel.Opt(in.GPU.Value)
	}
	memory, err := parseMemoryFlag(in.Memory)
	if err != nil {
		return err
	}
	if memory != "" {
		params.Memory = memory
	}
	videoMemory, err := parseVideoMemoryFlag(in.VideoMemory)
	if err != nil {
		return err
	}
	if videoMemory != "" {
		params.VideoMemory = videoMemory
	}
	fingerprintOS, err := parseFingerprintOS(in.FingerprintOS)
	if err != nil {
		return err
	}
	if fingerprintOS != "" {
		params.Fingerprint = kernel.BrowserFingerprintParam{Os: fingerprintOS}
	}
	platformOS, err := parseBrowserPlatformOS(in.PlatformOS)
	if err != nil {
		return err
	}
	if platformOS != "" {
		params.Platform = kernel.BrowserPlatformParam{Os: platformOS}
	}
	if in.InvocationID != "" {
		params.InvocationID = kernel.Opt(in.InvocationID)
	}
	if in.Kiosk.Set {
		params.KioskMode = kernel.Opt(in.Kiosk.Value)
	}

	// Validate profile selection: at most one of profile-id or profile-name must be provided
	if in.ProfileID != "" && in.ProfileName != "" {
		pterm.Error.Println("must specify at most one of --profile-id or --profile-name")
		return nil
	} else if in.ProfileID != "" || in.ProfileName != "" {
		params.Profile = kernel.BrowserProfileParam{
			SaveChanges: kernel.Opt(in.ProfileSaveChanges.Value),
		}
		if in.ProfileID != "" {
			params.Profile.ID = kernel.Opt(in.ProfileID)
		} else if in.ProfileName != "" {
			params.Profile.Name = kernel.Opt(in.ProfileName)
		}
	}

	// With no proxy flag, new sessions use direct egress unless stealth is enabled.
	sel := proxySelection{ID: in.ProxyID, Name: in.ProxyName, Mode: in.ProxyMode}
	if sel.set() {
		proxy, err := buildProxyConfigParam(sel)
		if err != nil {
			return err
		}
		params.Proxy = proxy
	}
	if in.StartURL != "" {
		params.StartURL = kernel.Opt(in.StartURL)
	}
	if in.StartReplay.Set {
		params.StartReplay = kernel.Opt(in.StartReplay.Value)
	}
	if in.Timezone != "" {
		params.Location.Timezone = kernel.Opt(in.Timezone)
	}
	if in.Locale != "" {
		params.Location.Locale = kernel.Opt(in.Locale)
	}

	region, err := parseRegionFlag(in.Region)
	if err != nil {
		return err
	}
	if region != "" {
		params.Region = kernel.BrowserNewParamsRegion(region)
	}

	network, err := buildNetworkParam(in.PrivateHosts)
	if err != nil {
		return err
	}
	routes, err := parseProxyRoutes(in.ProxyRoutes)
	if err != nil {
		return err
	}
	// The SDK sends a non-nil empty slice as [], so leave empty lists off.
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

	// Map extensions (IDs or names) into params.Extensions
	if len(in.Extensions) > 0 {
		for _, ext := range in.Extensions {
			val := strings.TrimSpace(ext)
			if val == "" {
				continue
			}
			item := kernel.BrowserExtensionParam{}
			if cuidRegex.MatchString(val) {
				item.ID = kernel.Opt(val)
			} else {
				item.Name = kernel.Opt(val)
			}
			params.Extensions = append(params.Extensions, item)
		}
	}

	// Add viewport if specified
	if in.Viewport != "" {
		width, height, refreshRate, err := parseViewport(in.Viewport)
		if err != nil {
			pterm.Error.Printf("Invalid viewport format: %v\n", err)
			return nil
		}
		params.Viewport = kernel.BrowserViewportParam{
			Width:  width,
			Height: height,
		}
		if refreshRate > 0 {
			params.Viewport.RefreshRate = kernel.Opt(refreshRate)
		}
	}

	if in.Telemetry != "" || in.TelemetryCdpExclude != "" || in.TelemetryExport != "" || in.TelemetryStorage != "" {
		t, err := buildNewTelemetryParam(in.Telemetry, in.TelemetryCdpExclude, in.TelemetryExport)
		if err != nil {
			return err
		}
		storage, err := resolveTelemetryStorageFlag(in.TelemetryStorage, in.Telemetry, in.TelemetryExport, true)
		if err != nil {
			return err
		}
		t.Storage.Enabled = storage
		params.Telemetry = t
	}

	chromePolicy, err := parseChromePolicy(in.ChromePolicy, in.ChromePolicyFile)
	if err != nil {
		return err
	}
	if len(chromePolicy) > 0 {
		params.ChromePolicy = chromePolicy
	}

	if in.Name != "" {
		params.Name = kernel.Opt(in.Name)
	}
	if len(in.Tags) > 0 {
		params.Tags = kernel.Tags(in.Tags)
	}

	if in.Output != "json" {
		pterm.Info.Println("Creating browser session...")
	}
	browser, err := b.browsers.New(ctx, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.OnCreated != nil {
		if abort, serr := in.OnCreated(browser.SessionID); serr != nil {
			if abort {
				cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				delErr := b.browsers.DeleteByID(cleanCtx, browser.SessionID)
				cancel()
				if delErr != nil && !util.IsNotFound(delErr) {
					return fmt.Errorf("%w (also failed to delete browser %s: %v; clean up with `kernel browsers delete %s`)", serr, browser.SessionID, delErr, browser.SessionID)
				}
				return fmt.Errorf("%w (deleted browser %s)", serr, browser.SessionID)
			}
			fmt.Fprintf(os.Stderr, "warning: %v (browser session %s is running)\n", serr, browser.SessionID)
		}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(browser)
	}

	tableData := buildBrowserTableData(browser.SessionID, browser.CdpWsURL, browser.BrowserLiveViewURL, browser.Profile, browser.ProfileSaveChanges, browser.StartURL, browser.Name, browser.Tags)
	tableData = appendBrowserLeasedAtRow(tableData, browser.LeasedAt)
	tableData = appendStandbyIdleTimeoutRow(tableData, browser.StandbyIdleTimeoutSeconds)
	tableData = appendReplayRows(tableData, browser.Replay.ReplayID, browser.Replay.ReplayViewURL, browser.Replay.StartedAt, browser.Replay.FinishedAt)
	tableData = append(tableData, []string{"Host OS", formatBrowserPlatform(browser.Platform)})
	if label, enabled := reportedChallengeHandling(browser.ChallengeHandling, browser.CaptchaSolver); label != "" {
		tableData = append(tableData, []string{label, strconv.FormatBool(enabled)})
	}
	if browser.Fingerprint.Os != "" {
		tableData = append(tableData, []string{"Fingerprint OS", string(browser.Fingerprint.Os)})
	}
	if proxy := formatBrowserProxy(browser.Proxy); proxy != "" {
		tableData = append(tableData, []string{"Proxy", proxy})
	}
	tableData = append(tableData, []string{"Private Hosts", formatPrivateHosts(browser.Network)}, []string{"Allowed Hosts", formatAllowedHosts(browser.Network)}, []string{"Proxy Routes", formatProxyRoutes(browser.Network)})
	tableData = append(tableData, browserLocationRows(browser.Location)...)
	PrintTableNoPad(tableData, true)
	if len(browser.Vaults) > 0 {
		rows := pterm.TableData{{"Attached vault ID", "Name"}}
		for _, vault := range browser.Vaults {
			rows = append(rows, []string{vault.ID, vault.Name})
		}
		PrintTableNoPad(rows, true)
	}
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" || in.TelemetryExport != "" || in.TelemetryStorage != "" {
		printTelemetrySummary(browser.Telemetry)
	}
	return nil
}

func printBrowserPoolAcquireResult(resp *kernel.BrowserPoolAcquireResponse) {
	tableData := buildBrowserTableData(resp.SessionID, resp.CdpWsURL, resp.BrowserLiveViewURL, resp.Profile, resp.ProfileSaveChanges, resp.StartURL, resp.Name, resp.Tags)
	tableData = appendBrowserLeasedAtRow(tableData, resp.LeasedAt)
	tableData = appendStandbyIdleTimeoutRow(tableData, resp.StandbyIdleTimeoutSeconds)
	tableData = appendReplayRows(tableData, resp.Replay.ReplayID, resp.Replay.ReplayViewURL, resp.Replay.StartedAt, resp.Replay.FinishedAt)
	tableData = append(tableData, []string{"Host OS", formatBrowserPlatform(resp.Platform)})
	if label, enabled := reportedChallengeHandling(resp.ChallengeHandling, resp.CaptchaSolver); label != "" {
		tableData = append(tableData, []string{label, strconv.FormatBool(enabled)})
	}
	if resp.Fingerprint.Os != "" {
		tableData = append(tableData, []string{"Fingerprint OS", string(resp.Fingerprint.Os)})
	}
	PrintTableNoPad(tableData, true)
}

func appendBrowserLeasedAtRow(tableData pterm.TableData, leasedAt time.Time) pterm.TableData {
	if leasedAt.IsZero() {
		return tableData
	}
	return append(tableData, []string{"Leased At", util.FormatLocal(leasedAt)})
}

func appendStandbyIdleTimeoutRow(tableData pterm.TableData, seconds int64) pterm.TableData {
	if seconds == 0 { // The API omits the value when the platform default is used.
		return tableData
	}
	return append(tableData, []string{"Standby Idle Timeout", fmt.Sprintf("%d seconds", seconds)})
}

func appendReplayRows(tableData pterm.TableData, replayID, replayViewURL string, startedAt, finishedAt time.Time) pterm.TableData {
	if replayID == "" {
		return tableData
	}
	tableData = append(tableData, []string{"Replay ID", replayID})
	if replayViewURL != "" {
		tableData = append(tableData, []string{"Replay View URL", replayViewURL})
	}
	if !startedAt.IsZero() {
		tableData = append(tableData, []string{"Replay Started At", util.FormatLocal(startedAt)})
	}
	if !finishedAt.IsZero() {
		tableData = append(tableData, []string{"Replay Finished At", util.FormatLocal(finishedAt)})
	}
	return tableData
}

// buildBrowserTableData creates a base table with common browser session fields.
func buildBrowserTableData(sessionID, cdpURL, liveViewURL string, profile kernel.Profile, profileSaveChanges bool, startURL, name string, tags kernel.Tags) pterm.TableData {
	tableData := pterm.TableData{
		{"Property", "Value"},
		{"Session ID", sessionID},
	}
	if name != "" {
		tableData = append(tableData, []string{"Name", name})
	}
	tableData = append(tableData, []string{"CDP WebSocket URL", cdpURL})
	if liveViewURL != "" {
		tableData = append(tableData, []string{"Live View URL", liveViewURL})
	}
	if profile.ID != "" || profile.Name != "" {
		profVal := profile.Name
		if profVal == "" {
			profVal = profile.ID
		}
		tableData = append(tableData, []string{"Profile", profVal})
		tableData = append(tableData, []string{"Profile Save Changes", fmt.Sprintf("%t", profileSaveChanges)})
	}
	if startURL != "" {
		tableData = append(tableData, []string{"Start URL", startURL})
	}
	if len(tags) > 0 {
		tableData = append(tableData, []string{"Tags", formatTags(tags)})
	}
	return tableData
}

func (b BrowsersCmd) Delete(ctx context.Context, in BrowsersDeleteInput) error {
	// Treat not found as a success (idempotent delete)
	if err := b.browsers.DeleteByID(ctx, in.Identifier); err != nil && !util.IsNotFound(err) {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Successfully deleted (or already absent) browser: %s\n", in.Identifier)
	return nil
}

func (b BrowsersCmd) View(ctx context.Context, in BrowsersViewInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	browser, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		// View command returns a custom response, not the full browser object
		// Use json.Marshal to ensure proper JSON escaping of the URL
		urlBytes, err := json.Marshal(browser.BrowserLiveViewURL)
		if err != nil {
			return err
		}
		fmt.Printf("{\n  \"liveViewUrl\": %s\n}\n", urlBytes)
		return nil
	}

	if browser.BrowserLiveViewURL == "" {
		if browser.Headless {
			pterm.Warning.Println("This browser is running in headless mode and does not have a live view URL")
		} else {
			pterm.Warning.Println("No live view URL available for this browser")
		}
		return nil
	}

	fmt.Println(browser.BrowserLiveViewURL)
	return nil
}

func (b BrowsersCmd) LiveViewCreate(ctx context.Context, in BrowsersLiveViewCreateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	scope := in.Scope
	if scope == "" {
		scope = string(kernel.BrowserLiveViewScopeRead)
	}
	if scope != string(kernel.BrowserLiveViewScopeRead) && scope != string(kernel.BrowserLiveViewScopeControl) {
		return fmt.Errorf("invalid --scope value: %s (must be 'read' or 'control')", scope)
	}
	if in.TtlSeconds < 0 || in.TtlSeconds > 31536000 || (in.TtlSecondsSet && in.TtlSeconds == 0) {
		return fmt.Errorf("--ttl-seconds must be between 1 and 31536000 when set")
	}

	params := kernel.BrowserLiveViewNewParams{
		BrowserLiveViewRequest: kernel.BrowserLiveViewRequestParam{
			Scope: kernel.BrowserLiveViewScope(scope),
		},
	}
	if in.TtlSeconds > 0 {
		params.BrowserLiveViewRequest.TtlSeconds = kernel.Opt(in.TtlSeconds)
	}

	// Each call mints a URL that cannot be revoked, so never retry a request
	// whose response may have been lost.
	liveView, err := b.liveView.New(ctx, in.Identifier, params, option.WithMaxRetries(0))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Output == "json" {
		return util.PrintPrettyJSON(liveView)
	}

	rows := pterm.TableData{
		{"Property", "Value"},
		{"URL", liveView.URL},
		{"Scope", string(liveView.Scope)},
	}
	if !liveView.ExpiresAt.IsZero() {
		rows = append(rows, []string{"Expires At", util.FormatLocal(liveView.ExpiresAt)})
	}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) Get(ctx context.Context, in BrowsersGetInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	query := kernel.BrowserGetParams{}
	if in.IncludeCost {
		query.IncludeCost = kernel.Opt(true)
	}
	if in.IncludeDeleted {
		query.IncludeDeleted = kernel.Opt(true)
	}

	browser, err := b.browsers.Get(ctx, in.Identifier, query)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Output == "json" {
		return util.PrintPrettyJSON(browser)
	}

	// Build table starting with common browser fields
	tableData := buildBrowserTableData(
		browser.SessionID,
		browser.CdpWsURL,
		browser.BrowserLiveViewURL,
		browser.Profile,
		browser.ProfileSaveChanges,
		browser.StartURL,
		browser.Name,
		browser.Tags,
	)

	// Append additional detailed fields
	tableData = append(tableData, []string{"Created At", util.FormatLocal(browser.CreatedAt)})
	tableData = appendBrowserLeasedAtRow(tableData, browser.LeasedAt)
	tableData = appendReplayRows(tableData, browser.Replay.ReplayID, browser.Replay.ReplayViewURL, browser.Replay.StartedAt, browser.Replay.FinishedAt)
	tableData = append(tableData, []string{"Region", util.OrDash(string(browser.Region))})
	tableData = append(tableData, []string{"Host OS", formatBrowserPlatform(browser.Platform)})
	tableData = append(tableData, browserLocationRows(browser.Location)...)
	tableData = append(tableData, []string{"Timeout (seconds)", fmt.Sprintf("%d", browser.TimeoutSeconds)})
	tableData = appendStandbyIdleTimeoutRow(tableData, browser.StandbyIdleTimeoutSeconds)
	tableData = append(tableData, []string{"Headless", fmt.Sprintf("%t", browser.Headless)})
	tableData = append(tableData, []string{"Stealth (deprecated)", fmt.Sprintf("%t", browser.Stealth)})
	if label, enabled := reportedChallengeHandling(browser.ChallengeHandling, browser.CaptchaSolver); label != "" {
		tableData = append(tableData, []string{label, strconv.FormatBool(enabled)})
	}
	if browser.Fingerprint.Os != "" {
		tableData = append(tableData, []string{"Fingerprint OS", string(browser.Fingerprint.Os)})
	}
	tableData = append(tableData, []string{"GPU", fmt.Sprintf("%t", browser.GPU)})
	tableData = append(tableData, []string{"Memory", util.OrDash(string(browser.Memory))})
	if browser.VideoMemory != "" {
		tableData = append(tableData, []string{"Video Memory", string(browser.VideoMemory)})
	}
	tableData = append(tableData, []string{"Kiosk Mode", fmt.Sprintf("%t", browser.KioskMode)})
	if browser.Viewport.Width > 0 && browser.Viewport.Height > 0 {
		viewportStr := fmt.Sprintf("%dx%d", browser.Viewport.Width, browser.Viewport.Height)
		if browser.Viewport.RefreshRate > 0 {
			viewportStr = fmt.Sprintf("%s@%d", viewportStr, browser.Viewport.RefreshRate)
		}
		tableData = append(tableData, []string{"Viewport", viewportStr})
	}
	if proxy := formatBrowserProxy(browser.Proxy); proxy != "" {
		tableData = append(tableData, []string{"Proxy", proxy})
	}
	tableData = append(tableData, []string{"Private Hosts", formatPrivateHosts(browser.Network)})
	tableData = append(tableData, []string{"Allowed Hosts", formatAllowedHosts(browser.Network)})
	if browser.Network.AllowlistState.JSON.Revision.Valid() {
		tableData = append(tableData, []string{"Allowlist Revision", browser.Network.AllowlistState.Revision})
		if browser.Network.AllowlistState.MutationID != "" {
			tableData = append(tableData, []string{"Allowlist Mutation ID", browser.Network.AllowlistState.MutationID})
		}
	}
	tableData = append(tableData, []string{"Proxy Routes", formatProxyRoutes(browser.Network)})
	if vaults := formatVaultReferences(browser.Vaults); vaults != "" {
		tableData = append(tableData, []string{"Vaults", vaults})
	}
	if !browser.DeletedAt.IsZero() {
		tableData = append(tableData, []string{"Deleted At", util.FormatLocal(browser.DeletedAt)})
	}
	// A deleted session may still have pending usage.
	if browser.UsageStatus != "" {
		tableData = append(tableData, []string{"Usage Status", string(browser.UsageStatus)})
	}
	if browser.Usage.JSON.UptimeMs.Valid() {
		tableData = append(tableData, []string{"Uptime (ms)", strconv.FormatInt(browser.Usage.UptimeMs, 10)})
	}
	if browser.Usage.JSON.CurrentMemoryBytes.Valid() {
		tableData = append(tableData, []string{"Current Guest Memory (bytes)", strconv.FormatInt(browser.Usage.CurrentMemoryBytes, 10)})
	}
	if browser.Usage.JSON.PeakMemoryBytes.Valid() {
		tableData = append(tableData, []string{"Peak Guest Memory (bytes)", strconv.FormatInt(browser.Usage.PeakMemoryBytes, 10)})
	}
	if browser.Cost.JSON.Status.Valid() {
		tableData = append(tableData, []string{"Cost Status", string(browser.Cost.Status)})
		if browser.Cost.JSON.EstimatedUsageSpendUsd.Valid() {
			tableData = append(tableData, []string{"Estimated Usage Spend (USD)", browser.Cost.EstimatedUsageSpendUsd})
		}
		if browser.Cost.JSON.AsOf.Valid() && !browser.Cost.AsOf.IsZero() {
			tableData = append(tableData, []string{"Cost As Of", util.FormatLocal(browser.Cost.AsOf)})
		}
	}

	PrintTableNoPad(tableData, true)
	return nil
}

func (b BrowsersCmd) SaveProfile(ctx context.Context, in BrowsersSaveProfileInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if (in.ProfileID == "") == (in.ProfileName == "") {
		return fmt.Errorf("specify exactly one of --profile-id or --profile-name")
	}

	destination := kernel.SaveProfileRequestParam{}
	if in.ProfileID != "" {
		destination.ID = kernel.Opt(in.ProfileID)
	} else {
		destination.Name = kernel.Opt(in.ProfileName)
	}
	// A retry after a failed or timed-out save would start a second save and
	// restart the browser again.
	var res *http.Response
	profile, err := b.browsers.SaveProfile(ctx, in.Identifier, kernel.BrowserSaveProfileParams{SaveProfileRequest: destination}, option.WithMaxRetries(0), option.WithResponseInto(&res))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Output == "json" {
		return util.PrintPrettyJSON(profile)
	}

	name := profile.Name
	if name == "" {
		name = "-"
	}
	PrintTableNoPad(pterm.TableData{
		{"Property", "Value"},
		{"ID", profile.ID},
		{"Name", name},
		{"Created At", util.FormatLocal(profile.CreatedAt)},
		{"Updated At", util.FormatLocal(profile.UpdatedAt)},
		{"Last Used At", util.FormatLocal(profile.LastUsedAt)},
	}, true)
	pterm.Success.Println(saveProfileOutcome(res))
	pterm.Info.Println("The browser restarted. Reconnect CDP clients; WebDriver clients must create a new session.")
	return nil
}

// saveProfileOutcome reports whether the save created the profile (201) or
// overwrote an existing one (200).
func saveProfileOutcome(res *http.Response) string {
	if res != nil && res.StatusCode == http.StatusCreated {
		return "Created profile"
	}
	if res != nil && res.StatusCode == http.StatusOK {
		return "Overwrote profile"
	}
	return "Saved profile"
}

// browserUpdateProxySelection folds every proxy flag `browsers update` accepts
// into the single proxy configuration the API takes. --clear-proxy drops a
// selected proxy back to the browser default, and --disable-default-proxy
// switches between direct and default egress, so both are mode changes.
func browserUpdateProxySelection(in BrowsersUpdateInput) (proxySelection, error) {
	sel := proxySelection{ID: in.ProxyID, Name: in.ProxyName, Mode: in.ProxyMode}

	if !in.ClearProxy && !in.DisableDefaultProxy.Set {
		return sel, nil
	}
	if in.ClearProxy && in.DisableDefaultProxy.Set {
		return sel, fmt.Errorf("cannot specify both --clear-proxy and --disable-default-proxy")
	}

	// The legacy flags mean the same thing as --proxy-mode, so a selected proxy or
	// an explicit mode alongside them is contradictory.
	if sel.set() {
		legacy := "--disable-default-proxy"
		if in.ClearProxy {
			legacy = "--clear-proxy"
		}
		return sel, fmt.Errorf("cannot combine %s with --proxy-id, --proxy-name, or --proxy-mode", legacy)
	}

	// --clear-proxy and --disable-default-proxy=false both ask for the browser
	// default; only --disable-default-proxy=true forces direct egress.
	sel.Mode = string(kernel.BrowserProxyModeAuto)
	if in.DisableDefaultProxy.Value {
		sel.Mode = string(kernel.BrowserProxyModeDirect)
	}
	return sel, nil
}

func (b BrowsersCmd) Update(ctx context.Context, in BrowsersUpdateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if err := validateChallengeHandlingFlags(BoolFlag{}, in.ChallengeHandling, in.CaptchaSolver); err != nil {
		return err
	}
	requestedChallengeHandling := in.ChallengeHandling
	if !requestedChallengeHandling.Set {
		requestedChallengeHandling = in.CaptchaSolver
	}

	// Validate profile selection: at most one of profile-id or profile-name must be provided
	if in.ProfileID != "" && in.ProfileName != "" {
		return fmt.Errorf("must specify at most one of --profile-id or --profile-name")
	}

	// The API takes a single proxy configuration, so the flags that select one are
	// mutually exclusive. --clear-proxy and --disable-default-proxy are older
	// spellings of a mode change and are folded into it below.
	proxySel, err := browserUpdateProxySelection(in)
	if err != nil {
		return err
	}

	if err := validateStartURLFlag(in.StartURL); err != nil {
		return err
	}

	// Cannot specify both --name and --clear-name
	if in.SetName && in.ClearName {
		return fmt.Errorf("cannot specify both --name and --clear-name")
	}

	// Cannot specify both --tag and --clear-tags. TagsProvided (whether the flag
	// was passed) is the authoritative signal so the check still fires when every
	// --tag value was malformed and dropped to an empty map.
	if (in.TagsProvided || len(in.Tags) > 0) && in.ClearTags {
		return fmt.Errorf("cannot specify both --tag and --clear-tags")
	}

	// --tag was provided but parsed to zero valid pairs (every value malformed).
	// Treat as a user error rather than silently leaving tags unchanged.
	if in.TagsProvided && len(in.Tags) == 0 {
		return fmt.Errorf("no valid --tag KEY=VALUE pairs provided")
	}

	// --name must carry a value; clearing is done explicitly via --clear-name.
	// (A set name combined with --clear-name is already rejected above, so the
	// ClearName case cannot reach here.)
	if in.SetName && in.Name == "" {
		return fmt.Errorf("--name requires a non-empty value; use --clear-name to clear the name")
	}

	if in.SetTimezone && in.ClearTimezone {
		return fmt.Errorf("cannot specify both --timezone and --clear-timezone")
	}
	if in.SetTimezone && in.Timezone == "" {
		return fmt.Errorf("--timezone requires a non-empty value; use --clear-timezone to remove the override")
	}
	if in.SetLocale && in.ClearLocale {
		return fmt.Errorf("cannot specify both --locale and --clear-locale")
	}
	if in.SetLocale && in.Locale == "" {
		return fmt.Errorf("--locale requires a non-empty value; use --clear-locale to remove the override")
	}

	hasProxyChange := proxySel.set()
	hasProfileChange := in.ProfileID != "" || in.ProfileName != ""
	hasViewportChange := in.Viewport != ""
	// By this point a set name is guaranteed non-empty (the guard above rejects --name "").
	hasNameChange := in.SetName || in.ClearName
	hasTagsChange := len(in.Tags) > 0 || in.ClearTags
	hasStartURLChange := in.StartURL != ""
	hasLocationChange := in.SetTimezone || in.ClearTimezone || in.SetLocale || in.ClearLocale

	// The API replaces the allowlist with the given entries, or removes it when
	// sent null. An empty list is rejected, so require at least one entry.
	if (in.AllowedHostsProvided || len(in.AllowedHosts) > 0) && in.ClearAllowedHosts {
		return fmt.Errorf("cannot specify both --allowed-host and --clear-allowed-hosts")
	}
	allowedHosts, err := normalizeAllowedHosts(in.AllowedHosts, in.AllowedHostsProvided, "use --clear-allowed-hosts to remove the allowlist")
	if err != nil {
		return err
	}
	hasAllowedHostsChange := len(allowedHosts) > 0 || in.ClearAllowedHosts
	conditionalAllowlistUpdate := in.ExpectedAllowlistRevision != "" || in.MutationID != ""
	if (in.ExpectedAllowlistRevision == "") != (in.MutationID == "") {
		return fmt.Errorf("--expected-allowlist-revision and --mutation-id must be passed together")
	}
	if conditionalAllowlistUpdate && !hasAllowedHostsChange {
		return fmt.Errorf("--expected-allowlist-revision and --mutation-id require --allowed-host or --clear-allowed-hosts")
	}

	// Validate --save-changes is only used with a profile
	if in.ProfileSaveChanges.Set && !hasProfileChange {
		return fmt.Errorf("--save-changes requires --profile-id or --profile-name")
	}

	// Validate --force is only used with a viewport change
	if in.Force && !hasViewportChange {
		return fmt.Errorf("--force requires --viewport")
	}

	bandwidth, err := buildBrowserBandwidthParam(in.DownloadMbps, in.UploadMbps)
	if err != nil {
		return err
	}
	hasBandwidthChange := in.DownloadMbps.Set || in.UploadMbps.Set
	standbyIdleTimeout, err := parseStandbyIdleTimeout(in.StandbyIdleTimeout)
	if err != nil {
		return err
	}

	// Validate that at least one update option is provided
	if !hasProxyChange && !requestedChallengeHandling.Set && !hasProfileChange && !hasViewportChange && in.Telemetry == "" && in.TelemetryCdpExclude == "" && !hasNameChange && !hasTagsChange && !hasStartURLChange && !hasLocationChange && !hasAllowedHostsChange && !hasBandwidthChange && !in.StandbyIdleTimeout.Set {
		return fmt.Errorf("must specify at least one of: --proxy-id, --proxy-name, --proxy-mode, --clear-proxy, --disable-default-proxy, --challenge-handling, --profile-id, --profile-name, --viewport, --telemetry, --telemetry-cdp-exclude, --name, --clear-name, --tag, --clear-tags, --start-url, --timezone, --clear-timezone, --locale, --clear-locale, --allowed-host, --clear-allowed-hosts, --bandwidth-download-mbps, --bandwidth-upload-mbps, or --%s", standbyIdleTimeoutFlag)
	}

	params := kernel.BrowserUpdateParams{Bandwidth: bandwidth, StandbyIdleTimeoutSeconds: standbyIdleTimeout}
	if in.ChallengeHandling.Set {
		params.ChallengeHandlingEnabled = kernel.Bool(in.ChallengeHandling.Value)
	} else if in.CaptchaSolver.Set {
		params.CaptchaSolverEnabled = kernel.Bool(in.CaptchaSolver.Value)
	}

	// Handle name changes
	if in.ClearName {
		params.Name = kernel.Opt("")
	} else if in.SetName {
		params.Name = kernel.Opt(in.Name)
	}

	// Handle tag changes. Tags are a full replace, not a merge: providing --tag
	// replaces the entire set, and --clear-tags removes all tags.
	if in.ClearTags {
		params.Tags = kernel.Tags{}
	} else if len(in.Tags) > 0 {
		params.Tags = kernel.Tags(in.Tags)
	}

	// Navigation is best-effort server-side, so an empty value is simply omitted
	// rather than treated as a request to blank the current page.
	if hasStartURLChange {
		params.StartURL = kernel.String(in.StartURL)
	}

	// Null clears an override so the browser can fall back to its proxy or region.
	if in.ClearTimezone {
		params.Location.Timezone = param.Null[string]()
	} else if in.SetTimezone {
		params.Location.Timezone = kernel.Opt(in.Timezone)
	}
	if in.ClearLocale {
		params.Location.Locale = param.Null[string]()
	} else if in.SetLocale {
		params.Location.Locale = kernel.Opt(in.Locale)
	}

	// Handle egress allowlist changes. Null removes the allowlist.
	if in.ClearAllowedHosts {
		params.Network.AllowedHosts = param.NullSlice[[]string]()
	} else if len(allowedHosts) > 0 {
		params.Network.AllowedHosts = allowedHosts
	}
	if conditionalAllowlistUpdate {
		params.Network.ExpectedAllowlistRevision = kernel.Opt(in.ExpectedAllowlistRevision)
		params.Network.MutationID = kernel.Opt(in.MutationID)
	}

	// Handle proxy changes
	if hasProxyChange {
		proxy, err := buildProxyConfigParam(proxySel)
		if err != nil {
			return err
		}
		params.Proxy = proxy
	}

	// Handle profile changes
	if hasProfileChange {
		params.Profile = shared.BrowserProfileParam{}
		if in.ProfileID != "" {
			params.Profile.ID = kernel.Opt(in.ProfileID)
		} else if in.ProfileName != "" {
			params.Profile.Name = kernel.Opt(in.ProfileName)
		}
		if in.ProfileSaveChanges.Set {
			params.Profile.SaveChanges = kernel.Opt(in.ProfileSaveChanges.Value)
		}
	}

	// Handle telemetry changes
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		t, err := buildUpdateTelemetryParam(in.Telemetry, in.TelemetryCdpExclude)
		if err != nil {
			return err
		}
		params.Telemetry = t
	}

	// Handle viewport changes
	if hasViewportChange {
		width, height, refreshRate, err := parseViewport(in.Viewport)
		if err != nil {
			return fmt.Errorf("invalid viewport format: %v", err)
		}
		params.Viewport = kernel.BrowserUpdateParamsViewport{
			BrowserViewportParam: shared.BrowserViewportParam{
				Width:  width,
				Height: height,
			},
		}
		if refreshRate > 0 {
			params.Viewport.RefreshRate = kernel.Opt(refreshRate)
		}
		if in.Force {
			params.Viewport.Force = kernel.Opt(true)
		}
	}

	if in.Output != "json" {
		pterm.Info.Printf("Updating browser %s...\n", in.Identifier)
	}

	browser, err := b.browsers.Update(ctx, in.Identifier, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	// The rest of the update was applied, so print the result and report the
	// mismatch on stderr where it can't corrupt -o json output.
	challengeLabel, challengeEnabled := reportedChallengeHandling(browser.ChallengeHandling, browser.CaptchaSolver)
	if requestedChallengeHandling.Set && challengeLabel != "" && challengeEnabled != requestedChallengeHandling.Value {
		defer pterm.Warning.WithWriter(os.Stderr).Printfln("The API did not apply the requested %s state: requested enabled=%t, but the browser reports enabled=%t. Check it with 'kernel browsers get %s'.", strings.ToLower(challengeLabel), requestedChallengeHandling.Value, challengeEnabled, browser.SessionID)
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(browser)
	}

	pterm.Success.Printf("Updated browser %s\n", browser.SessionID)
	pterm.Info.Printf("Host OS: %s\n", formatBrowserPlatform(browser.Platform))
	if in.StandbyIdleTimeout.Set && browser.StandbyIdleTimeoutSeconds != 0 {
		pterm.Info.Printf("Standby Idle Timeout: %d seconds\n", browser.StandbyIdleTimeoutSeconds)
	}
	if !browser.LeasedAt.IsZero() {
		pterm.Info.Printf("Leased At: %s\n", util.FormatLocal(browser.LeasedAt))
	}
	if browser.Replay.ReplayID != "" {
		pterm.Info.Printf("Replay ID: %s\n", browser.Replay.ReplayID)
		if browser.Replay.ReplayViewURL != "" {
			pterm.Info.Printf("Replay View URL: %s\n", browser.Replay.ReplayViewURL)
		}
	}
	if hasNameChange {
		pterm.Info.Printf("Name: %s\n", util.OrDash(browser.Name))
	}
	if hasTagsChange {
		pterm.Info.Printf("Tags: %s\n", util.OrDash(formatTags(browser.Tags)))
	}
	if hasProfileChange {
		pterm.Info.Printf("Profile save changes: %t\n", browser.ProfileSaveChanges)
	}
	if requestedChallengeHandling.Set && challengeLabel != "" {
		pterm.Info.Printf("%s: %t\n", challengeLabel, challengeEnabled)
	}
	if hasStartURLChange {
		pterm.Info.Printf("Start URL: %s\n", util.OrDash(browser.StartURL))
	}
	if hasLocationChange {
		pterm.Info.Printf("Timezone: %s\n", formatBrowserLocationField(browser.Location.Timezone, browser.Location.TimezoneSource))
		pterm.Info.Printf("Locale: %s\n", formatBrowserLocationField(browser.Location.Locale, browser.Location.LocaleSource))
	}
	if hasAllowedHostsChange {
		pterm.Info.Printf("Allowed Hosts: %s\n", formatAllowedHosts(browser.Network))
	}
	if in.Telemetry != "" || in.TelemetryCdpExclude != "" {
		printTelemetrySummary(browser.Telemetry)
	}
	return nil
}

// Logs
type BrowsersLogsStreamInput struct {
	Identifier        string
	Source            string
	Follow            BoolFlag
	Path              string
	SupervisorProcess string
}

func (b BrowsersCmd) LogsStream(ctx context.Context, in BrowsersLogsStreamInput) error {
	if b.logs == nil {
		pterm.Error.Println("logs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserLogStreamParams{Source: kernel.BrowserLogStreamParamsSource(in.Source)}
	if in.Follow.Set {
		params.Follow = kernel.Opt(in.Follow.Value)
	}
	if in.Path != "" {
		params.Path = kernel.Opt(in.Path)
	}
	if in.SupervisorProcess != "" {
		params.SupervisorProcess = kernel.Opt(in.SupervisorProcess)
	}
	stream := b.logs.StreamStreaming(ctx, br.SessionID, params)
	if stream == nil {
		pterm.Error.Println("failed to open log stream")
		return nil
	}
	defer stream.Close()
	for stream.Next() {
		ev := stream.Current()
		pterm.Println(fmt.Sprintf("[%s] %s", util.FormatLocal(ev.Timestamp), ev.Message))
	}
	if err := stream.Err(); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	return nil
}

// Computer (mouse/screen)
type BrowsersComputerClickMouseInput struct {
	Identifier string
	X          int64
	Y          int64
	NumClicks  int64
	Button     string
	ClickType  string
	HoldKeys   []string
}

type BrowsersComputerMoveMouseInput struct {
	Identifier string
	X          int64
	Y          int64
	HoldKeys   []string
	Smooth     *bool
	DurationMs *int64
}

type BrowsersComputerScreenshotInput struct {
	Identifier string
	X          int64
	Y          int64
	Width      int64
	Height     int64
	To         string
	HasRegion  bool
}

type BrowsersComputerTypeTextInput struct {
	Identifier string
	Text       string
	Delay      int64
}

type BrowsersComputerPressKeyInput struct {
	Identifier string
	Keys       []string
	Duration   int64
	HoldKeys   []string
}

type BrowsersComputerScrollInput struct {
	Identifier string
	X          int64
	Y          int64
	DeltaX     int64
	DeltaXSet  bool
	DeltaY     int64
	DeltaYSet  bool
	HoldKeys   []string
}

type BrowsersComputerDragMouseInput struct {
	Identifier      string
	Path            [][]int64
	Delay           int64
	StepDelayMs     int64
	StepsPerSegment int64
	Button          string
	HoldKeys        []string
	Smooth          *bool
	DurationMs      *int64
}

type BrowsersComputerSetCursorInput struct {
	Identifier string
	Hidden     bool
}

type BrowsersComputerGetMousePositionInput struct {
	Identifier string
	Output     string
}

type BrowsersComputerBatchInput struct {
	Identifier  string
	ActionsJSON string
}

type BrowsersComputerReadClipboardInput struct {
	Identifier string
	Output     string
}

type BrowsersComputerWriteClipboardInput struct {
	Identifier string
	Text       string
}

func (b BrowsersCmd) ComputerClickMouse(ctx context.Context, in BrowsersComputerClickMouseInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserComputerClickMouseParams{X: in.X, Y: in.Y}
	if in.NumClicks > 0 {
		body.NumClicks = kernel.Opt(in.NumClicks)
	}
	if in.Button != "" {
		body.Button = kernel.BrowserComputerClickMouseParamsButton(in.Button)
	}
	if in.ClickType != "" {
		body.ClickType = kernel.BrowserComputerClickMouseParamsClickType(in.ClickType)
	}
	if len(in.HoldKeys) > 0 {
		body.HoldKeys = in.HoldKeys
	}
	if err := b.computer.ClickMouse(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Clicked mouse at (%d,%d)\n", in.X, in.Y)
	return nil
}

func (b BrowsersCmd) ComputerMoveMouse(ctx context.Context, in BrowsersComputerMoveMouseInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserComputerMoveMouseParams{X: in.X, Y: in.Y}
	if len(in.HoldKeys) > 0 {
		body.HoldKeys = in.HoldKeys
	}
	extras := map[string]any{}
	if in.Smooth != nil {
		extras["smooth"] = *in.Smooth
	}
	if in.DurationMs != nil {
		extras["duration_ms"] = *in.DurationMs
	}
	if len(extras) > 0 {
		body.SetExtraFields(extras)
	}
	if err := b.computer.MoveMouse(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Moved mouse to (%d,%d)\n", in.X, in.Y)
	return nil
}

func (b BrowsersCmd) ComputerScreenshot(ctx context.Context, in BrowsersComputerScreenshotInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var body kernel.BrowserComputerCaptureScreenshotParams
	if in.HasRegion {
		body.Region = kernel.BrowserComputerCaptureScreenshotParamsRegion{X: in.X, Y: in.Y, Width: in.Width, Height: in.Height}
	}
	res, err := b.computer.CaptureScreenshot(ctx, br.SessionID, body)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	defer res.Body.Close()
	if in.To == "" {
		pterm.Error.Println("--to is required to save the screenshot")
		return nil
	}
	f, err := os.Create(in.To)
	if err != nil {
		pterm.Error.Printf("Failed to create file: %v\n", err)
		return nil
	}
	defer f.Close()
	if _, err := io.Copy(f, res.Body); err != nil {
		pterm.Error.Printf("Failed to write file: %v\n", err)
		return nil
	}
	pterm.Success.Printf("Saved screenshot to %s\n", in.To)
	return nil
}

func (b BrowsersCmd) ComputerTypeText(ctx context.Context, in BrowsersComputerTypeTextInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserComputerTypeTextParams{Text: in.Text}
	if in.Delay > 0 {
		body.Delay = kernel.Opt(in.Delay)
	}
	if err := b.computer.TypeText(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Typed text: %s\n", in.Text)
	return nil
}

func (b BrowsersCmd) ComputerPressKey(ctx context.Context, in BrowsersComputerPressKeyInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if len(in.Keys) == 0 {
		pterm.Error.Println("no keys specified")
		return nil
	}
	body := kernel.BrowserComputerPressKeyParams{Keys: in.Keys}
	if in.Duration > 0 {
		body.Duration = kernel.Opt(in.Duration)
	}
	if len(in.HoldKeys) > 0 {
		body.HoldKeys = in.HoldKeys
	}
	if err := b.computer.PressKey(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Pressed keys: %s\n", strings.Join(in.Keys, ","))
	return nil
}

func (b BrowsersCmd) ComputerScroll(ctx context.Context, in BrowsersComputerScrollInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserComputerScrollParams{X: in.X, Y: in.Y}
	if in.DeltaXSet {
		body.DeltaX = kernel.Opt(in.DeltaX)
	}
	if in.DeltaYSet {
		body.DeltaY = kernel.Opt(in.DeltaY)
	}
	if len(in.HoldKeys) > 0 {
		body.HoldKeys = in.HoldKeys
	}
	if err := b.computer.Scroll(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Scrolled at (%d,%d)\n", in.X, in.Y)
	return nil
}

func (b BrowsersCmd) ComputerDragMouse(ctx context.Context, in BrowsersComputerDragMouseInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if len(in.Path) < 2 {
		pterm.Error.Println("path must include at least two points")
		return nil
	}
	body := kernel.BrowserComputerDragMouseParams{Path: in.Path}
	if in.Delay > 0 {
		body.Delay = kernel.Opt(in.Delay)
	}
	if in.StepDelayMs > 0 {
		body.StepDelayMs = kernel.Opt(in.StepDelayMs)
	}
	if in.StepsPerSegment > 0 {
		body.StepsPerSegment = kernel.Opt(in.StepsPerSegment)
	}
	if in.Button != "" {
		body.Button = kernel.BrowserComputerDragMouseParamsButton(in.Button)
	}
	if len(in.HoldKeys) > 0 {
		body.HoldKeys = in.HoldKeys
	}
	extras := map[string]any{}
	if in.Smooth != nil {
		extras["smooth"] = *in.Smooth
	}
	if in.DurationMs != nil {
		extras["duration_ms"] = *in.DurationMs
	}
	if len(extras) > 0 {
		body.SetExtraFields(extras)
	}
	if err := b.computer.DragMouse(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Dragged mouse over %d points\n", len(in.Path))
	return nil
}

func (b BrowsersCmd) ComputerSetCursor(ctx context.Context, in BrowsersComputerSetCursorInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserComputerSetCursorVisibilityParams{Hidden: in.Hidden}
	_, err = b.computer.SetCursorVisibility(ctx, br.SessionID, body)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Hidden {
		pterm.Success.Println("Cursor hidden")
	} else {
		pterm.Success.Println("Cursor shown")
	}
	return nil
}

func (b BrowsersCmd) ComputerGetMousePosition(ctx context.Context, in BrowsersComputerGetMousePositionInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.computer.GetMousePosition(ctx, br.SessionID)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Output == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Printf("x: %d\ny: %d\n", res.X, res.Y)
	return nil
}

func (b BrowsersCmd) ComputerBatch(ctx context.Context, in BrowsersComputerBatchInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var body kernel.BrowserComputerBatchParams
	if err := json.Unmarshal([]byte(in.ActionsJSON), &body); err != nil {
		pterm.Error.Printf("Invalid JSON: %v\n", err)
		return nil
	}
	if err := b.computer.Batch(ctx, br.SessionID, body); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Println("Batch actions executed")
	return nil
}

func (b BrowsersCmd) ComputerReadClipboard(ctx context.Context, in BrowsersComputerReadClipboardInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.computer.ReadClipboard(ctx, br.SessionID)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if in.Output == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Println(res.Text)
	return nil
}

func (b BrowsersCmd) ComputerWriteClipboard(ctx context.Context, in BrowsersComputerWriteClipboardInput) error {
	if b.computer == nil {
		pterm.Error.Println("computer service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if err := b.computer.WriteClipboard(ctx, br.SessionID, kernel.BrowserComputerWriteClipboardParams{Text: in.Text}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Println("Text written to clipboard")
	return nil
}

// Replays
type BrowsersReplaysListInput struct {
	Identifier string
	Output     string
}

type BrowsersReplaysStartInput struct {
	Identifier         string
	Framerate          int
	MaxDurationSeconds int
	RecordAudio        bool
	Output             string
}

type BrowsersReplaysStopInput struct {
	Identifier string
	ReplayID   string
}

type BrowsersReplaysDownloadInput struct {
	Identifier string
	ReplayID   string
	Output     string
}

func (b BrowsersCmd) ReplaysList(ctx context.Context, in BrowsersReplaysListInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	items, err := b.replays.List(ctx, in.Identifier)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		if items == nil || len(*items) == 0 {
			fmt.Println("[]")
			return nil
		}
		return util.PrintPrettyJSONSlice(*items)
	}

	if items == nil || len(*items) == 0 {
		pterm.Info.Println("No replays found")
		return nil
	}
	rows := pterm.TableData{{"Replay ID", "Started At", "Finished At", "View URL"}}
	for _, r := range *items {
		rows = append(rows, []string{r.ReplayID, util.FormatLocal(r.StartedAt), util.FormatLocal(r.FinishedAt), truncateURL(r.ReplayViewURL, 60)})
	}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) ReplaysStart(ctx context.Context, in BrowsersReplaysStartInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	body := kernel.BrowserReplayStartParams{}
	if in.Framerate > 0 {
		body.Framerate = kernel.Opt(int64(in.Framerate))
	}
	if in.MaxDurationSeconds > 0 {
		body.MaxDurationInSeconds = kernel.Opt(int64(in.MaxDurationSeconds))
	}
	if in.RecordAudio {
		body.RecordAudio = kernel.Opt(true)
	}
	res, err := b.replays.Start(ctx, br.SessionID, body)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(res)
	}

	rows := pterm.TableData{{"Property", "Value"}, {"Replay ID", res.ReplayID}, {"View URL", res.ReplayViewURL}, {"Started At", util.FormatLocal(res.StartedAt)}}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) ReplaysStop(ctx context.Context, in BrowsersReplaysStopInput) error {
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	err = b.replays.Stop(ctx, in.ReplayID, kernel.BrowserReplayStopParams{IDOrName: br.SessionID})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Stopped replay %s for browser %s\n", in.ReplayID, br.SessionID)
	return nil
}

func (b BrowsersCmd) ReplaysDownload(ctx context.Context, in BrowsersReplaysDownloadInput) error {
	res, err := b.replays.Download(ctx, in.ReplayID, kernel.BrowserReplayDownloadParams{IDOrName: in.Identifier})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	defer res.Body.Close()
	if in.Output == "" {
		pterm.Info.Printf("Downloaded replay %s (%s)\n", in.ReplayID, res.Header.Get("content-type"))
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	f, err := os.Create(in.Output)
	if err != nil {
		pterm.Error.Printf("Failed to create file: %v\n", err)
		return nil
	}
	defer f.Close()
	if _, err := io.Copy(f, res.Body); err != nil {
		pterm.Error.Printf("Failed to write file: %v\n", err)
		return nil
	}
	pterm.Success.Printf("Saved replay to %s\n", in.Output)
	return nil
}

// Process
type BrowsersProcessExecInput struct {
	Identifier string
	Command    string
	Args       []string
	Cwd        string
	Timeout    int
	AsUser     string
	AsRoot     BoolFlag
	Env        []string
	Output     string
}

type BrowsersProcessSpawnInput struct {
	Identifier  string
	Command     string
	Args        []string
	Cwd         string
	Timeout     int
	AsUser      string
	AsRoot      BoolFlag
	AllocateTTY BoolFlag
	Cols        int64
	Rows        int64
	Env         []string
	Output      string
}

type BrowsersProcessKillInput struct {
	Identifier string
	ProcessID  string
	Signal     string
}

type BrowsersProcessStatusInput struct {
	Identifier string
	ProcessID  string
}

type BrowsersProcessStdinInput struct {
	Identifier string
	ProcessID  string
	DataB64    string
}

type BrowsersProcessStdoutStreamInput struct {
	Identifier string
	ProcessID  string
}

type BrowsersProcessResizeInput struct {
	Identifier string
	ProcessID  string
	Cols       int64
	Rows       int64
}

// FS Watch
type BrowsersFSWatchStartInput struct {
	Identifier string
	Path       string
	Recursive  BoolFlag
	Output     string
}

type BrowsersFSWatchStopInput struct {
	Identifier string
	WatchID    string
}

type BrowsersFSWatchEventsInput struct {
	Identifier string
	WatchID    string
}

// REPL
type BrowsersReplInput struct {
	Identifier string
	Code       string
	Reset      bool
	TimeoutSec int64
	ImageDir   string
	Output     string
}

func (b BrowsersCmd) Repl(ctx context.Context, in BrowsersReplInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Code == "" && !in.Reset {
		pterm.Error.Println("no code provided. Provide code as an argument, pipe it via stdin, or pass --reset")
		return nil
	}

	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserReplParams{BrowserReplRequest: kernel.BrowserReplRequestParam{Code: in.Code}}
	if in.Reset {
		params.BrowserReplRequest.Reset = kernel.Opt(true)
	}
	if in.TimeoutSec > 0 {
		params.BrowserReplRequest.TimeoutSec = kernel.Opt(in.TimeoutSec)
	}
	res, err := b.browsers.Repl(ctx, br.SessionID, params, option.WithMaxRetries(0))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(res)
	}

	rows := pterm.TableData{
		{"Property", "Value"},
		{"Success", fmt.Sprintf("%t", res.Success)},
		{"REPL ID", res.ReplID},
	}
	if res.DurationMs > 0 {
		rows = append(rows, []string{"Duration", fmt.Sprintf("%dms", res.DurationMs)})
	}
	PrintTableNoPad(rows, true)

	if err := printBrowserReplContent(res.Content, in.ImageDir); err != nil {
		pterm.Error.Printf("%v\n", err)
		return nil
	}

	if !res.Success {
		if res.Error != "" {
			pterm.Error.Printf("error: %s\n", res.Error)
		}
		if res.Stack != "" {
			pterm.Printf("%s\n", res.Stack)
		}
	}
	if res.ContentTruncated {
		pterm.Warning.Println("Output was truncated because it exceeded the response limit")
	}
	if res.ReplTerminated {
		pterm.Warning.Println("The REPL was terminated; the next execution starts a fresh REPL and top-level bindings are lost")
	}
	return nil
}

// replImageExtensions maps the image MIME types the REPL can emit to a file extension.
var replImageExtensions = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

// printBrowserReplContent renders the ordered text and image output of a REPL
// execution. Text is written verbatim so the caller sees exactly what the code
// emitted; images are saved to imageDir when one is provided.
func printBrowserReplContent(content []kernel.BrowserReplContentUnion, imageDir string) error {
	trailingNewline := true
	images := 0
	for _, item := range content {
		switch variant := item.AsAny().(type) {
		case kernel.BrowserReplTextContent:
			if variant.Text == "" {
				continue
			}
			if variant.Channel == kernel.BrowserReplTextContentChannelStderr {
				fmt.Fprint(os.Stderr, variant.Text)
			} else {
				pterm.Printf("%s", variant.Text)
			}
			trailingNewline = strings.HasSuffix(variant.Text, "\n")
		case kernel.BrowserReplImageContent:
			images++
			if !trailingNewline {
				pterm.Printf("\n")
				trailingNewline = true
			}
			data, err := base64.StdEncoding.DecodeString(variant.DataB64)
			if err != nil {
				return fmt.Errorf("decoding image %d: %w", images, err)
			}
			if imageDir == "" {
				pterm.Info.Printfln("image %d: %s (%d bytes); pass --image-dir to save it", images, variant.MimeType, len(data))
				continue
			}
			if err := os.MkdirAll(imageDir, 0o755); err != nil {
				return fmt.Errorf("creating image directory: %w", err)
			}
			path := filepath.Join(imageDir, fmt.Sprintf("repl-image-%d%s", images, replImageExtensions[variant.MimeType]))
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return fmt.Errorf("writing image %d: %w", images, err)
			}
			pterm.Success.Printfln("Saved image %d (%s) to %s", images, variant.MimeType, path)
		}
	}
	if !trailingNewline {
		pterm.Printf("\n")
	}
	return nil
}

func (b BrowsersCmd) ProcessExec(ctx context.Context, in BrowsersProcessExecInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	params := kernel.BrowserProcessExecParams{Command: in.Command}
	if len(in.Args) > 0 {
		params.Args = in.Args
	}
	if in.Cwd != "" {
		params.Cwd = kernel.Opt(in.Cwd)
	}
	if in.Timeout > 0 {
		params.TimeoutSec = kernel.Opt(int64(in.Timeout))
	}
	if in.AsUser != "" {
		params.AsUser = kernel.Opt(in.AsUser)
	}
	if in.AsRoot.Set {
		params.AsRoot = kernel.Opt(in.AsRoot.Value)
	}
	env, err := parseStringMapFlag(in.Env, "--env")
	if err != nil {
		return err
	}
	if len(env) > 0 {
		params.Env = env
	}
	res, err := b.process.Exec(ctx, in.Identifier, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		if err := util.PrintPrettyJSON(res); err != nil {
			return err
		}
		return processExitError(res.ExitCode)
	}

	rows := pterm.TableData{{"Property", "Value"}, {"Exit Code", fmt.Sprintf("%d", res.ExitCode)}, {"Duration (ms)", fmt.Sprintf("%d", res.DurationMs)}}
	PrintTableNoPad(rows, true)
	if res.StdoutB64 != "" {
		data, err := base64.StdEncoding.DecodeString(res.StdoutB64)
		if err != nil {
			pterm.Error.Printf("stdout decode error: %v\n", err)
		} else if len(data) > 0 {
			pterm.Info.Println("stdout:")
			os.Stdout.Write(data)
			if data[len(data)-1] != '\n' {
				fmt.Println()
			}
		}
	}
	if res.StderrB64 != "" {
		data, err := base64.StdEncoding.DecodeString(res.StderrB64)
		if err != nil {
			pterm.Error.Printf("stderr decode error: %v\n", err)
		} else if len(data) > 0 {
			pterm.Info.Println("stderr:")
			os.Stderr.Write(data)
			if data[len(data)-1] != '\n' {
				fmt.Fprintln(os.Stderr)
			}
		}
	}
	return processExitError(res.ExitCode)
}

// processExitError exits nonzero when the remote process did. The exit code has
// already been printed with the rest of the result.
func processExitError(exitCode int64) error {
	if exitCode == 0 {
		return nil
	}
	return silentExitError{fmt.Errorf("process exited with code %d", exitCode)}
}

func (b BrowsersCmd) ProcessSpawn(ctx context.Context, in BrowsersProcessSpawnInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserProcessSpawnParams{Command: in.Command}
	if len(in.Args) > 0 {
		params.Args = in.Args
	}
	if in.Cwd != "" {
		params.Cwd = kernel.Opt(in.Cwd)
	}
	if in.Timeout > 0 {
		params.TimeoutSec = kernel.Opt(int64(in.Timeout))
	}
	if in.AsUser != "" {
		params.AsUser = kernel.Opt(in.AsUser)
	}
	if in.AsRoot.Set {
		params.AsRoot = kernel.Opt(in.AsRoot.Value)
	}
	if in.AllocateTTY.Set {
		params.AllocateTty = kernel.Opt(in.AllocateTTY.Value)
	}
	if in.Cols > 0 || in.Rows > 0 {
		if !in.AllocateTTY.Set || !in.AllocateTTY.Value {
			// Phrased to lead with a word, not a flag: the error renderer
			// uppercases the first letter, which would print "--Cols".
			return fmt.Errorf("setting --cols or --rows requires --allocate-tty")
		}
		if in.Cols > 0 {
			params.Cols = kernel.Opt(in.Cols)
		}
		if in.Rows > 0 {
			params.Rows = kernel.Opt(in.Rows)
		}
	}
	env, err := parseStringMapFlag(in.Env, "--env")
	if err != nil {
		return err
	}
	if len(env) > 0 {
		params.Env = env
	}
	res, err := b.process.Spawn(ctx, br.SessionID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(res)
	}

	rows := pterm.TableData{{"Property", "Value"}, {"Process ID", res.ProcessID}, {"PID", fmt.Sprintf("%d", res.Pid)}, {"Started At", util.FormatLocal(res.StartedAt)}}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) ProcessKill(ctx context.Context, in BrowsersProcessKillInput) error {
	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserProcessKillParams{IDOrName: br.SessionID, Signal: kernel.BrowserProcessKillParamsSignal(in.Signal)}
	_, err = b.process.Kill(ctx, in.ProcessID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Sent %s to process %s on %s\n", in.Signal, in.ProcessID, br.SessionID)
	return nil
}

func (b BrowsersCmd) ProcessStatus(ctx context.Context, in BrowsersProcessStatusInput) error {
	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.process.Status(ctx, in.ProcessID, kernel.BrowserProcessStatusParams{IDOrName: br.SessionID})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	rows := pterm.TableData{{"Property", "Value"}, {"State", string(res.State)}, {"CPU %", fmt.Sprintf("%.2f", res.CPUPct)}, {"Mem Bytes", fmt.Sprintf("%d", res.MemBytes)}, {"Exit Code", fmt.Sprintf("%d", res.ExitCode)}}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) ProcessStdin(ctx context.Context, in BrowsersProcessStdinInput) error {
	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	_, err = b.process.Stdin(ctx, in.ProcessID, kernel.BrowserProcessStdinParams{IDOrName: br.SessionID, DataB64: in.DataB64})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Println("Wrote to stdin")
	return nil
}

func (b BrowsersCmd) ProcessStdoutStream(ctx context.Context, in BrowsersProcessStdoutStreamInput) error {
	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	stream := b.process.StdoutStreamStreaming(ctx, in.ProcessID, kernel.BrowserProcessStdoutStreamParams{IDOrName: br.SessionID})
	if stream == nil {
		pterm.Error.Println("failed to open stdout stream")
		return nil
	}
	defer stream.Close()
	for stream.Next() {
		ev := stream.Current()
		if ev.Event == "exit" {
			pterm.Info.Printf("process exited with code %d\n", ev.ExitCode)
			continue
		}
		data, err := base64.StdEncoding.DecodeString(ev.DataB64)
		if err != nil {
			pterm.Error.Printf("decode error: %v\n", err)
			continue
		}
		os.Stdout.Write(data)
	}
	if err := stream.Err(); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	return nil
}

func (b BrowsersCmd) ProcessResize(ctx context.Context, in BrowsersProcessResizeInput) error {
	if b.process == nil {
		pterm.Error.Println("process service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserProcessResizeParams{IDOrName: br.SessionID, Cols: in.Cols, Rows: in.Rows}
	_, err = b.process.Resize(ctx, in.ProcessID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Resized process %s PTY to %dx%d\n", in.ProcessID, in.Cols, in.Rows)
	return nil
}

// FS Watch
func (b BrowsersCmd) FSWatchStart(ctx context.Context, in BrowsersFSWatchStartInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if b.fsWatch == nil {
		pterm.Error.Println("fs watch service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserFWatchStartParams{Path: in.Path}
	if in.Recursive.Set {
		params.Recursive = kernel.Opt(in.Recursive.Value)
	}
	res, err := b.fsWatch.Start(ctx, br.SessionID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(res)
	}

	pterm.Success.Printf("Started watch on %s with ID: %s\n", in.Path, res.WatchID)
	return nil
}

func (b BrowsersCmd) FSWatchStop(ctx context.Context, in BrowsersFSWatchStopInput) error {
	if b.fsWatch == nil {
		pterm.Error.Println("fs watch service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	err = b.fsWatch.Stop(ctx, in.WatchID, kernel.BrowserFWatchStopParams{IDOrName: br.SessionID})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Stopped watch %s\n", in.WatchID)
	return nil
}

func (b BrowsersCmd) FSWatchEvents(ctx context.Context, in BrowsersFSWatchEventsInput) error {
	if b.fsWatch == nil {
		pterm.Error.Println("fs watch service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	stream := b.fsWatch.EventsStreaming(ctx, in.WatchID, kernel.BrowserFWatchEventsParams{IDOrName: br.SessionID})
	if stream == nil {
		pterm.Error.Println("failed to open watch events stream")
		return nil
	}
	defer stream.Close()
	for stream.Next() {
		ev := stream.Current()
		pterm.Printf("[%s] %s: %s\n", ev.Type, ev.Name, ev.Path)
	}
	if err := stream.Err(); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	return nil
}

// FS (minimal scaffolding)
type BrowsersFSNewDirInput struct {
	Identifier string
	Path       string
	Mode       string
}

type BrowsersFSDeleteDirInput struct {
	Identifier string
	Path       string
}

type BrowsersFSDeleteFileInput struct {
	Identifier string
	Path       string
}

type BrowsersFSDownloadDirZipInput struct {
	Identifier string
	Path       string
	Output     string
}

type BrowsersFSFileInfoInput struct {
	Identifier string
	Path       string
	Output     string
}

type BrowsersFSListFilesInput struct {
	Identifier string
	Path       string
	Output     string
}

type BrowsersFSMoveInput struct {
	Identifier string
	SrcPath    string
	DestPath   string
}

type BrowsersFSReadFileInput struct {
	Identifier string
	Path       string
	Output     string
}

type BrowsersFSSetPermsInput struct {
	Identifier string
	Path       string
	Mode       string
	Owner      string
	Group      string
}

// Upload inputs
type BrowsersFSUploadInput struct {
	Identifier string
	Mappings   []struct {
		Local string
		Dest  string
	}
	DestDir string
	Paths   []string
}

type BrowsersFSUploadZipInput struct {
	Identifier string
	ZipPath    string
	DestDir    string
}

type BrowsersFSWriteFileInput struct {
	Identifier string
	DestPath   string
	Mode       string
	SourcePath string
}

type BrowsersExtensionsUploadInput struct {
	Identifier     string
	ExtensionPaths []string
	ExtensionNames []string
}

func (b BrowsersCmd) FSNewDirectory(ctx context.Context, in BrowsersFSNewDirInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserFNewDirectoryParams{Path: in.Path}
	if in.Mode != "" {
		params.Mode = kernel.Opt(in.Mode)
	}
	if err := b.fs.NewDirectory(ctx, br.SessionID, params); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Created directory %s\n", in.Path)
	return nil
}

func (b BrowsersCmd) FSDeleteDirectory(ctx context.Context, in BrowsersFSDeleteDirInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if err := b.fs.DeleteDirectory(ctx, br.SessionID, kernel.BrowserFDeleteDirectoryParams{Path: in.Path}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Deleted directory %s\n", in.Path)
	return nil
}

func (b BrowsersCmd) FSDeleteFile(ctx context.Context, in BrowsersFSDeleteFileInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if err := b.fs.DeleteFile(ctx, br.SessionID, kernel.BrowserFDeleteFileParams{Path: in.Path}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Deleted file %s\n", in.Path)
	return nil
}

func (b BrowsersCmd) FSDownloadDirZip(ctx context.Context, in BrowsersFSDownloadDirZipInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.fs.DownloadDirZip(ctx, br.SessionID, kernel.BrowserFDownloadDirZipParams{Path: in.Path})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	defer res.Body.Close()
	if in.Output == "" {
		_, _ = io.Copy(io.Discard, res.Body)
		pterm.Info.Println("Downloaded zip (discarded; specify --output to save)")
		return nil
	}
	f, err := os.Create(in.Output)
	if err != nil {
		pterm.Error.Printf("Failed to create file: %v\n", err)
		return nil
	}
	defer f.Close()
	if _, err := io.Copy(f, res.Body); err != nil {
		pterm.Error.Printf("Failed to write file: %v\n", err)
		return nil
	}
	pterm.Success.Printf("Saved zip to %s\n", in.Output)
	return nil
}

func (b BrowsersCmd) FSFileInfo(ctx context.Context, in BrowsersFSFileInfoInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.fs.FileInfo(ctx, br.SessionID, kernel.BrowserFFileInfoParams{Path: in.Path})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(res)
	}

	rows := pterm.TableData{{"Property", "Value"}, {"Path", res.Path}, {"Name", res.Name}, {"Mode", res.Mode}, {"IsDir", fmt.Sprintf("%t", res.IsDir)}, {"SizeBytes", fmt.Sprintf("%d", res.SizeBytes)}, {"ModTime", util.FormatLocal(res.ModTime)}}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) FSListFiles(ctx context.Context, in BrowsersFSListFilesInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.fs.ListFiles(ctx, br.SessionID, kernel.BrowserFListFilesParams{Path: in.Path})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		if res == nil || len(*res) == 0 {
			fmt.Println("[]")
			return nil
		}
		return util.PrintPrettyJSONSlice(*res)
	}

	if res == nil || len(*res) == 0 {
		pterm.Info.Println("No files found")
		return nil
	}
	rows := pterm.TableData{{"Mode", "Size", "ModTime", "Name", "Path"}}
	for _, f := range *res {
		rows = append(rows, []string{f.Mode, fmt.Sprintf("%d", f.SizeBytes), util.FormatLocal(f.ModTime), f.Name, f.Path})
	}
	PrintTableNoPad(rows, true)
	return nil
}

func (b BrowsersCmd) FSMove(ctx context.Context, in BrowsersFSMoveInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if err := b.fs.Move(ctx, br.SessionID, kernel.BrowserFMoveParams{SrcPath: in.SrcPath, DestPath: in.DestPath}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Moved %s -> %s\n", in.SrcPath, in.DestPath)
	return nil
}

func (b BrowsersCmd) FSReadFile(ctx context.Context, in BrowsersFSReadFileInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	res, err := b.fs.ReadFile(ctx, br.SessionID, kernel.BrowserFReadFileParams{Path: in.Path})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	defer res.Body.Close()
	if in.Output == "" {
		_, _ = io.Copy(os.Stdout, res.Body)
		return nil
	}
	f, err := os.Create(in.Output)
	if err != nil {
		pterm.Error.Printf("Failed to create file: %v\n", err)
		return nil
	}
	defer f.Close()
	if _, err := io.Copy(f, res.Body); err != nil {
		pterm.Error.Printf("Failed to write file: %v\n", err)
		return nil
	}
	pterm.Success.Printf("Saved file to %s\n", in.Output)
	return nil
}

func (b BrowsersCmd) FSSetPermissions(ctx context.Context, in BrowsersFSSetPermsInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserFSetFilePermissionsParams{Path: in.Path, Mode: in.Mode}
	if in.Owner != "" {
		params.Owner = kernel.Opt(in.Owner)
	}
	if in.Group != "" {
		params.Group = kernel.Opt(in.Group)
	}
	if err := b.fs.SetFilePermissions(ctx, br.SessionID, params); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Updated permissions for %s\n", in.Path)
	return nil
}

func (b BrowsersCmd) FSUpload(ctx context.Context, in BrowsersFSUploadInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var files []kernel.BrowserFUploadParamsFile
	var toClose []io.Closer
	for _, m := range in.Mappings {
		f, err := os.Open(m.Local)
		if err != nil {
			pterm.Error.Printf("Failed to open %s: %v\n", m.Local, err)
			for _, c := range toClose {
				_ = c.Close()
			}
			return nil
		}
		toClose = append(toClose, f)
		files = append(files, kernel.BrowserFUploadParamsFile{DestPath: m.Dest, File: f})
	}
	if in.DestDir != "" && len(in.Paths) > 0 {
		for _, lp := range in.Paths {
			f, err := os.Open(lp)
			if err != nil {
				pterm.Error.Printf("Failed to open %s: %v\n", lp, err)
				for _, c := range toClose {
					_ = c.Close()
				}
				return nil
			}
			toClose = append(toClose, f)
			dest := filepath.Join(in.DestDir, filepath.Base(lp))
			files = append(files, kernel.BrowserFUploadParamsFile{DestPath: dest, File: f})
		}
	}
	if len(files) == 0 {
		pterm.Error.Println("no files specified for upload")
		return nil
	}
	defer func() {
		for _, c := range toClose {
			_ = c.Close()
		}
	}()
	if err := b.fs.Upload(ctx, br.SessionID, kernel.BrowserFUploadParams{Files: files}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if len(files) == 1 {
		pterm.Success.Println("Uploaded 1 file")
	} else {
		pterm.Success.Printf("Uploaded %d files\n", len(files))
	}
	return nil
}

func (b BrowsersCmd) FSUploadZip(ctx context.Context, in BrowsersFSUploadZipInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	f, err := os.Open(in.ZipPath)
	if err != nil {
		pterm.Error.Printf("Failed to open zip: %v\n", err)
		return nil
	}
	defer f.Close()
	if err := b.fs.UploadZip(ctx, br.SessionID, kernel.BrowserFUploadZipParams{DestPath: in.DestDir, ZipFile: f}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Uploaded zip to %s\n", in.DestDir)
	return nil
}

func (b BrowsersCmd) FSWriteFile(ctx context.Context, in BrowsersFSWriteFileInput) error {
	if b.fs == nil {
		pterm.Error.Println("fs service not available")
		return nil
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var reader io.Reader
	if in.SourcePath != "" {
		f, err := os.Open(in.SourcePath)
		if err != nil {
			pterm.Error.Printf("Failed to open input: %v\n", err)
			return nil
		}
		defer f.Close()
		reader = f
	} else {
		pterm.Error.Println("--source is required")
		return nil
	}
	params := kernel.BrowserFWriteFileParams{Path: in.DestPath}
	if in.Mode != "" {
		params.Mode = kernel.Opt(in.Mode)
	}
	if err := b.fs.WriteFile(ctx, br.SessionID, reader, params); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Wrote file to %s\n", in.DestPath)
	return nil
}

var browserExtensionFolderName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)

func (b BrowsersCmd) ExtensionsUpload(ctx context.Context, in BrowsersExtensionsUploadInput) error {
	if b.browsers == nil {
		pterm.Error.Println("browsers service not available")
		return nil
	}
	if len(in.ExtensionNames) > 0 && len(in.ExtensionNames) != len(in.ExtensionPaths) {
		return fmt.Errorf("pass one --name per extension path, in the same order, or omit --name")
	}
	seen := make(map[string]bool, len(in.ExtensionNames))
	for _, name := range in.ExtensionNames {
		if !browserExtensionFolderName.MatchString(name) || name == "." || name == ".." {
			return fmt.Errorf("invalid extension --name %q: use 1-255 letters, digits, dots, underscores, or hyphens, excluding '.' and '..'", name)
		}
		if seen[name] {
			return fmt.Errorf("duplicate extension --name %q", name)
		}
		seen[name] = true
	}
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if len(in.ExtensionPaths) == 0 {
		pterm.Error.Println("no extension paths provided")
		return nil
	}

	var extensions []kernel.BrowserLoadExtensionsParamsExtension
	var tempZipFiles []string
	var openFiles []*os.File

	defer func() {
		for _, f := range openFiles {
			_ = f.Close()
		}
		for _, zipPath := range tempZipFiles {
			_ = os.Remove(zipPath)
		}
	}()

	for i, extPath := range in.ExtensionPaths {
		info, err := os.Stat(extPath)
		if err != nil {
			pterm.Error.Printf("Failed to stat %s: %v\n", extPath, err)
			return nil
		}
		if !info.IsDir() {
			pterm.Error.Printf("Path %s is not a directory\n", extPath)
			return nil
		}

		randomName := generateRandomExtensionName()
		extName := randomName
		if len(in.ExtensionNames) > 0 {
			extName = in.ExtensionNames[i]
		}
		tempZipPath := filepath.Join(os.TempDir(), fmt.Sprintf("kernel-ext-%s.zip", randomName))
		tempZipFiles = append(tempZipFiles, tempZipPath)

		pterm.Info.Printf("Zipping %s as %s...\n", extPath, extName)
		if err := util.ZipDirectory(extPath, tempZipPath, nil); err != nil {
			pterm.Error.Printf("Failed to zip %s: %v\n", extPath, err)
			return nil
		}

		zipFile, err := os.Open(tempZipPath)
		if err != nil {
			pterm.Error.Printf("Failed to open zip %s: %v\n", tempZipPath, err)
			return nil
		}
		openFiles = append(openFiles, zipFile)

		extensions = append(extensions, kernel.BrowserLoadExtensionsParamsExtension{
			Name:    extName,
			ZipFile: zipFile,
		})
	}

	pterm.Info.Printf("Uploading %d extension(s) to browser %s...\n", len(extensions), br.SessionID)
	if err := b.browsers.LoadExtensions(ctx, br.SessionID, kernel.BrowserLoadExtensionsParams{
		Extensions: extensions,
	}); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if len(extensions) == 1 {
		pterm.Success.Println("Successfully uploaded 1 extension")
	} else {
		pterm.Success.Printf("Successfully uploaded %d extensions\n", len(extensions))
	}
	return nil
}

// generateRandomExtensionName generates a random name matching pattern ^[A-Za-z0-9._-]{1,64}$
func generateRandomExtensionName() string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	const nameLen = 16
	result := make([]byte, nameLen)
	for i := range result {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		result[i] = chars[n.Int64()]
	}
	return string(result)
}

var browsersCmd = &cobra.Command{
	Use:     "browsers",
	Aliases: []string{"browser"},
	Short:   "Manage browsers",
	Long:    "Commands for managing Kernel browsers",
}

var browsersListCmd = &cobra.Command{
	Use:   "list",
	Short: "List browser sessions",
	Long: `List browser sessions. By default, only active sessions are listed.

When another page is available, table output shows a Next command. Run it to
continue with the same filters. Use --page-token instead of the deprecated --offset.

With --status=deleted or --status=all, --query and --tag only match sessions
created in the last 24 hours, including active sessions with --status=all.
Use --status=active to search all active sessions.`,
	RunE: runBrowsersList,
}

const browserProfileStorageLoadHelp = `Loading a profile from the organization's own storage bucket returns
409 profile_storage_unavailable if storage is paused or unreachable, or if the
object lacks a profile archive header or is larger than 4 GiB.`

var browsersCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new browser session",
	Long: `Create a new browser session.

The host platform defaults to Linux. --platform-os controls the operating system
that runs the browser, while --fingerprint-os only changes what a Linux browser
reports to websites. macOS browsers require an active Start-Up or Enterprise plan,
including Start-Up trials. Other plans get insufficient_plan. macOS browsers are
headful and run only in us-east. Creation can fail with
platform_unavailable when no macOS capacity is configured. On macOS, the command
reports unsupported_configuration and lists the offending options if you set
--headless=true, --memory, --gpu, --video-memory, --fingerprint-os,
--bandwidth-download-mbps, --bandwidth-upload-mbps,
--standby-idle-timeout-seconds, or a --region other than us-east.
--locale and --timezone overrides do not change placement. For each override you
omit, the browser uses the managed proxy's configured location when available,
or the browser region's default. --start-url navigation is best-effort and is
attempted after location settings are applied.

On Linux, omitting --viewport uses the browser image's default (1920x1080 at
25 Hz, or 60 Hz for GPU browsers). When you supply dimensions without @RATE,
GPU browsers use 60 Hz and other Linux browsers derive it from the size.
` + macOSViewportHelp + `

Use --challenge-handling to handle challenges such as CAPTCHAs automatically.
It is off by default. Enabling it alone keeps direct egress; choose a proxy
separately if needed. Use only one of --proxy-id, --proxy-name, or --proxy-mode.
With no proxy flag, --stealth=true selects Kernel's default stealth proxy and
also enables challenge handling. Do not combine it with --challenge-handling=false.

After the last CDP, WebDriver, or live view connection closes, the browser waits
for --standby-idle-timeout-seconds before entering standby. A shorter wait reduces
billed idle time for bursty workloads; a longer wait keeps the browser awake
between closely spaced connections. Change it later with 'kernel browsers update'.
To set a pool's standby timeout, use 'kernel browser-pools create' or
'kernel browser-pools update'.

Use --bandwidth-download-mbps or --bandwidth-upload-mbps to lower either network
bandwidth limit from its default of 300 Mbps. Change the limits later with
'kernel browsers update'. These flags can't be used with --pool-id or --pool-name.
The limits don't appear in browser command output.

` + browserProfileStorageLoadHelp,
	RunE: runBrowsersCreate,
}

var browsersDeleteCmd = &cobra.Command{
	Use:   "delete <id-or-name> [ids-or-names...]",
	Short: "Delete a browser by ID or name",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runBrowsersDelete,
}

var browsersViewCmd = &cobra.Command{
	Use:   "view <id-or-name>",
	Short: "Get the live view URL for a browser by ID or name",
	Args:  cobra.ExactArgs(1),
	RunE:  runBrowsersView,
}

var browsersLiveViewCmd = &cobra.Command{
	Use:   "live-view",
	Short: "Create scoped live view URLs",
}

var browsersLiveViewCreateCmd = &cobra.Command{
	Use:   "create <id-or-name>",
	Short: "Create a live view URL",
	Long: `Create a live view URL for a headful browser with read-only or control access.

The URL works only in the live viewer; it cannot connect to CDP, WebDriver, or
other browser endpoints. A read-only URL cannot send input. Without
--ttl-seconds, the URL remains valid until the browser is deleted. For a browser
acquired from a pool, it also stops working when the browser is released. The
URL is not stored and cannot be revoked early, so treat it as a credential.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowsersLiveViewCreate,
}

var browsersGetCmd = &cobra.Command{
	Use:   "get <id-or-name>",
	Short: "Get detailed information about a browser session by ID or name",
	Long: `Retrieve and display a browser session's configuration, URLs, and status.

The timezone and locale each show their source: a session override (override),
the proxy's configured location (proxy), or the browser region's default (default).

The standby idle timeout measures how long the browser waits after its last
connection closes before entering standby. It is omitted when the browser uses
the platform default.

Usage metrics are shown for live sessions when available. Current guest memory
is omitted for standby or deleted sessions. Peak guest memory is per lease for
pooled sessions and is omitted if unavailable, for example if the session went
into standby before deletion. Use --include-deleted to see a deleted session;
its usage appears once the usage status is ready.

Use --include-cost to request the session's provisional usage cost. Cost is
omitted by default and is not returned by browser list or other browser commands.
A provisional amount is gross browser-meter spend before credits, subscriptions,
tax, and adjustments, not an invoice total. The API may instead report pending or
unavailable, and a running or recently deleted session may accrue after cost.as_of.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowsersGet,
}

var browsersSaveProfileCmd = &cobra.Command{
	Use:   "save-profile <id-or-name>",
	Short: "Save the running browser state to a profile",
	Long: `Save the running browser's current user-data state to an existing or new profile.

Provide exactly one destination: --profile-id overwrites an existing profile;
--profile-name overwrites a matching profile in the browser's project or creates it.

Saving restarts the browser without ending the session. Active CDP (including Playwright)
and WebDriver connections close; reconnect CDP clients and create a new WebDriver session.
Tabs are restored, but pages reload and in-memory page state is lost, so save at a stable
point, such as right after a login completes. The command returns after
the restarted browser accepts CDP connections and the profile upload completes. Caches,
Service Worker storage, and Google Drive IndexedDB data are excluded from the saved
profile but remain in the running browser.

This does not attach the destination profile to the browser or change save_changes.
Other active browsers that already loaded the destination keep their in-memory state.
Pools with refresh_on_profile_update flush idle sessions and replenish from this
snapshot; other browsers receive it the next time they load the profile.

Of overlapping saves made by this command to the same profile, the most recently
started save wins. An automatic end-of-session save from save_changes is instead
ordered against these saves by completion time. A successful save restarts the browser
inactivity timeout; a failed save leaves it unchanged.

A 409 can mean the browser is no longer running (browser_not_active), a pooled browser
was released or reacquired (browser_lease_changed), or it is briefly busy (browser_busy).
Retry only browser_busy, or resolve the current pooled-browser lease before making a new
explicit save. The command doesn't retry on its own; if it is interrupted, the save may
still finish, so check the profile before saving again.

This command cannot save to a profile in the organization's own storage bucket
(400 unsupported_profile_storage). Instead, load that profile with --save-changes
so changes are saved at the end of the session. Saving to a new profile that would
use that bucket returns the same 400, or 409 profile_storage_unavailable if that
storage is paused.`,
	Args: cobra.ExactArgs(1),
	RunE: runBrowsersSaveProfile,
}

var browsersUpdateCmd = &cobra.Command{
	Use:   "update <id-or-name>",
	Short: "Update a browser session by ID or name",
	Long: `Update a running browser session.

Supported operations:
  - Select a proxy by ID or name (--proxy-id or --proxy-name)
  - Change proxy egress mode (--proxy-mode=direct or --proxy-mode=auto)
  - Enable or disable automatic challenge handling (--challenge-handling or --challenge-handling=false)
  - Load a profile into a session that doesn't have one (--profile-id or --profile-name)
  - Change viewport dimensions (--viewport)
  - Force viewport resize during active live view or recording (--force with --viewport)
  - Rename or clear the session name (--name or --clear-name)
  - Replace or clear the session tags (--tag or --clear-tags)
  - Navigate the session to a URL (--start-url)
  - Set or clear the session timezone and locale (--timezone, --locale, --clear-timezone, --clear-locale)
  - Change network bandwidth limits (--bandwidth-download-mbps or --bandwidth-upload-mbps)
  - Change how long the browser waits before standby (--standby-idle-timeout-seconds)
  - Replace or remove the egress allowlist (--allowed-host or --clear-allowed-hosts)

` + macOSViewportHelp + `
On Linux, if you supply --viewport without @RATE, GPU browsers use 60 Hz and
other browsers derive the rate from the size.

Notes:
  - --standby-idle-timeout-seconds is not supported on GPU browsers or macOS browsers.
    A browser acquired from a pool returns to the platform default when released.
  - --challenge-handling applies immediately without restarting the browser or interrupting the current page.
    It is available on browsers created with challenge handling enabled and on macOS browsers. Omit it
    to leave the setting unchanged.
  - Use only one proxy flag. --proxy-mode=auto restores automatic egress after a selected proxy.
    Changing the proxy does not change challenge handling. If a proxy change affects the
    browser's location, the location applies before the new proxy is saved. Traffic switches
    asynchronously. If you see browser_location_unconfirmed, use 'kernel browsers create'
    to start a new browser. If applying a saved override fails without a proxy change,
    retry the location update.
  - Bandwidth limits can't be changed on macOS or pooled browsers. If the browser can't apply a change
    right now, retry later. The limits don't appear in browser command output.
  - Profiles can only be loaded into sessions that don't already have a profile.
  - --start-url navigation is best-effort: the update succeeds even if the page fails to load.
  - --start-url combined with --profile-id/--profile-name overrides the profile's restored tabs.
  - --tag replaces the entire tag set (it is not merged with existing tags).
  - Use --timezone or --locale to replace an override. Omit the flag to keep that override.
    Use --clear-timezone or --clear-locale to use the proxy-derived value when available,
    or the browser region's default.
  - --allowed-host replaces an existing allowlist only; it cannot add one to a browser created
    without one. Omit to leave the list unchanged; an empty list is invalid.
  - --clear-allowed-hosts removes the allowlist and returns to unfiltered egress. Once removed,
    an allowlist cannot be added back to that browser.
  - To make an allowlist update conditional, copy Allowlist Revision from 'browsers get'
    (or network.allowlist_state.revision from JSON), generate a unique mutation ID, and pass
    both --expected-allowlist-revision and --mutation-id. Reuse the same revision,
    mutation ID, and allowlist payload when retrying an uncertain update. A stale precondition
    returns 409 stale_network without changing the allowlist; a GET alone does not fence an
    earlier unfinished update.
  - Allowlist changes apply without restarting the browser. New requests to destinations no
    longer allowed are normally refused within a few seconds, and open connections to them
    are closed within about 30 seconds. Propagation can take up to 10 minutes during a deployment.
    --start-url must be allowed by the new list. Requires a browser created with proxy v3.
    Supported on leased pooled browsers: the pool's allowlist is restored before reuse, or the
    browser is destroyed if it cannot be safely restored. If the update fails, retry it: the
    new list may already apply to some requests.
  - Allowlists filter Kernel-managed egress only, not all browser VM traffic.

` + browserProfileStorageLoadHelp,
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return fmt.Errorf("missing required argument: browser ID or name\n\nUsage: kernel browsers update <id-or-name> [flags]")
		}
		if len(args) > 1 {
			return fmt.Errorf("expected 1 argument (browser ID or name), got %d", len(args))
		}
		return nil
	},
	RunE: runBrowsersUpdate,
}

func init() {
	// list flags
	addJSONOutputFlag(browsersListCmd)
	browsersListCmd.Flags().Bool("include-deleted", false, "DEPRECATED: Use --status instead. Include soft-deleted browser sessions in the results")
	browsersListCmd.Flags().String("status", "", "Filter by status: 'active' (default), 'deleted', or 'all'")
	browsersListCmd.Flags().Int("limit", 0, "Maximum number of results to return (default 20, max 100)")
	browsersListCmd.Flags().Int("offset", 0, "Deprecated: use --page-token instead. Number of sessions to skip (default 0); ignored when --page-token is set")
	browsersListCmd.Flags().String("page-token", "", "Continue listing with the token from the previous page's Next command")
	browsersListCmd.Flags().String("query", "", "Search by browser name, session ID, profile name or ID, proxy ID, or pool name. With --status=deleted or --status=all, searches only browsers created in the last 24 hours, including active browsers; use --status=active to search all active browsers")
	browsersListCmd.Flags().String("region", "", "Filter by geographic region: 'us-east', 'us-west', 'eu-west', or 'ap-southeast' (omit to list sessions in all regions)")
	browsersListCmd.Flags().StringArray("tag", nil, "Filter by tag KEY=VALUE (repeatable; every pair must match). With --status=deleted or --status=all, matches only browsers created in the last 24 hours; use --status=active to match all active browsers")

	// get flags
	addJSONOutputFlag(browsersGetCmd)
	browsersGetCmd.Flags().Bool("include-cost", false, "Include the session's provisional usage cost")
	browsersGetCmd.Flags().Bool("include-deleted", false, "Include soft-deleted browser sessions in the lookup")

	// view flags
	addJSONOutputFlag(browsersViewCmd)

	// live-view flags
	browsersLiveViewCreateCmd.Flags().String("scope", "read", "Access level: 'read' shows the browser without accepting input; 'control' also lets the viewer drive it")
	browsersLiveViewCreateCmd.Flags().Int64("ttl-seconds", 0, "Seconds until the URL expires (1-31536000); omit to keep it valid until the browser is deleted or a pooled browser is released")
	addJSONOutputFlag(browsersLiveViewCreateCmd)
	browsersLiveViewCmd.AddCommand(browsersLiveViewCreateCmd)

	// save-profile flags
	addJSONOutputFlag(browsersSaveProfileCmd)
	browsersSaveProfileCmd.Flags().String("profile-id", "", "Existing profile ID to overwrite (mutually exclusive with --profile-name)")
	browsersSaveProfileCmd.Flags().String("profile-name", "", "Profile name to overwrite or create (mutually exclusive with --profile-id)")
	browsersSaveProfileCmd.MarkFlagsOneRequired("profile-id", "profile-name")
	browsersSaveProfileCmd.MarkFlagsMutuallyExclusive("profile-id", "profile-name")

	// update flags
	addJSONOutputFlag(browsersUpdateCmd)
	browsersUpdateCmd.Flags().String("proxy-id", "", "ID of the proxy to use for the browser session (mutually exclusive with --proxy-name and --proxy-mode)")
	browsersUpdateCmd.Flags().String("proxy-name", "", "Name of the proxy to use for the browser session; must match exactly one active proxy in the project (mutually exclusive with --proxy-id and --proxy-mode)")
	browsersUpdateCmd.Flags().String("proxy-mode", "", proxyModeHelp+"; omit all proxy flags to keep the current proxy configuration")
	browsersUpdateCmd.Flags().Bool("clear-proxy", false, "Drop the selected proxy and restore automatic egress (same as --proxy-mode=auto)")
	browsersUpdateCmd.Flags().Bool("disable-default-proxy", false, "Deprecated: use --proxy-mode=direct to connect without a proxy or --proxy-mode=auto to restore automatic egress. Does not change challenge handling")
	browsersUpdateCmd.Flags().Bool("challenge-handling", false, "Enable or disable challenge handling immediately (browsers created with it enabled or macOS browsers only); omit to leave unchanged")
	browsersUpdateCmd.Flags().Bool("captcha-solver", false, captchaSolverAliasHelp)
	browsersUpdateCmd.Flags().Int64("bandwidth-download-mbps", 0, "Download limit (internet to browser) in Mbps (1-300); omit to leave unchanged or set to 300 to restore the default")
	browsersUpdateCmd.Flags().Int64("bandwidth-upload-mbps", 0, "Upload limit (browser to internet) in Mbps (1-300); omit to leave unchanged or set to 300 to restore the default")
	browsersUpdateCmd.Flags().Int64(standbyIdleTimeoutFlag, 0, "Seconds after the last connection closes before standby (10-300); omit to leave unchanged")
	browsersUpdateCmd.Flags().String("profile-id", "", "Profile ID to load into the browser session (mutually exclusive with --profile-name)")
	browsersUpdateCmd.Flags().String("profile-name", "", "Profile name to load into the browser session (mutually exclusive with --profile-id)")
	browsersUpdateCmd.Flags().Bool("save-changes", false, "If set, save changes back to the profile when the session ends")
	browsersUpdateCmd.Flags().String("viewport", "", browserViewportFlagHelp)
	browsersUpdateCmd.Flags().Bool("force", false, "Force viewport resize even when a live view or recording/replay is active")
	browsersUpdateCmd.Flags().String("telemetry", "", "Update telemetry: --telemetry=all (reset to default set), --telemetry=off (disable), or merge a comma-separated category list into the current selection. "+telemetryCategoryFlagHelp+" "+networkTelemetryVaultHelp)
	browsersUpdateCmd.Flags().String("telemetry-cdp-exclude", "", "Leave the named CDP methods out of control telemetry's cdp_command events, comma-separated (e.g. Input.dispatchMouseEvent,Page.captureScreenshot); --telemetry-cdp-exclude=none clears the list. Excluded commands are still relayed to the browser, they just produce no event")
	browsersUpdateCmd.Flags().String("name", "", "Set a new unique name for the browser session (mutually exclusive with --clear-name)")
	browsersUpdateCmd.Flags().Bool("clear-name", false, "Clear the browser session name")
	browsersUpdateCmd.Flags().StringArray("tag", nil, "Set a tag KEY=VALUE (repeatable; up to 50 pairs). Replaces the entire tag set; mutually exclusive with --clear-tags")
	browsersUpdateCmd.Flags().Bool("clear-tags", false, "Remove all tags from the browser session")
	browsersUpdateCmd.Flags().StringSlice("allowed-host", nil, "Replace an existing egress allowlist (repeat or comma-separated, max 100), using the same entry rules as 'browsers create --allowed-host'. Cannot add one to a browser created without one or after removal. Omit to leave unchanged; an empty list is invalid. Applies without restarting the browser; --start-url must be allowed by the new list. Requires proxy v3; on leased pooled browsers the pool's allowlist is restored on release (mutually exclusive with --clear-allowed-hosts). See notes for propagation timing")
	browsersUpdateCmd.Flags().Bool("clear-allowed-hosts", false, "Remove the egress allowlist and return to unfiltered egress; an allowlist cannot be added back to this browser")
	browsersUpdateCmd.Flags().String("expected-allowlist-revision", "", "Optimistic concurrency precondition from the last browser response's network.allowlist_state.revision; requires --mutation-id and an allowlist change")
	browsersUpdateCmd.Flags().String("mutation-id", "", "Unique ID for this conditional allowlist update; requires --expected-allowlist-revision. Reuse it with the same revision and payload when retrying an uncertain update")
	browsersUpdateCmd.Flags().String("timezone", "", "Replace the session's IANA timezone override (e.g. America/Los_Angeles); omit to keep it (mutually exclusive with --clear-timezone)")
	browsersUpdateCmd.Flags().Bool("clear-timezone", false, "Clear the timezone override; use the proxy-derived timezone if available, otherwise the browser region's default")
	browsersUpdateCmd.Flags().String("locale", "", "Replace the session's supported canonical BCP 47 locale override (e.g. de-DE); omit to keep it (mutually exclusive with --clear-locale)")
	browsersUpdateCmd.Flags().Bool("clear-locale", false, "Clear the locale override; use the proxy-derived locale if available, otherwise the browser region's default")
	browsersUpdateCmd.Flags().String("start-url", "", "Navigate the browser to this URL after applying the update. Overrides the restored tabs when a profile is loaded in the same update. Navigation is best-effort, so failures do not fail the update")

	browsersCmd.AddCommand(browsersListCmd)
	browsersCmd.AddCommand(browsersCreateCmd)
	browsersCmd.AddCommand(browsersDeleteCmd)
	browsersCmd.AddCommand(browsersViewCmd)
	browsersCmd.AddCommand(browsersLiveViewCmd)
	browsersCmd.AddCommand(browsersGetCmd)
	browsersCmd.AddCommand(browsersSaveProfileCmd)
	browsersCmd.AddCommand(browsersUpdateCmd)
	browsersCmd.AddCommand(newBrowsersAttachCommand())

	// ssh
	browsersCmd.AddCommand(sshCmd)

	// logs
	logsRoot := &cobra.Command{Use: "logs", Short: "Browser logs operations"}
	logsStream := &cobra.Command{Use: "stream <id>", Short: "Stream browser logs", Args: cobra.ExactArgs(1), RunE: runBrowsersLogsStream}
	logsStream.Flags().String("source", "", "Log source: path or supervisor")
	logsStream.Flags().Bool("follow", true, "Follow the log stream")
	logsStream.Flags().String("path", "", "File path when source=path")
	logsStream.Flags().String("supervisor-process", "", "Supervisor process name when source=supervisor. Useful values to use: chromium, kernel-images-api, neko")
	_ = logsStream.MarkFlagRequired("source")
	logsRoot.AddCommand(logsStream)
	browsersCmd.AddCommand(logsRoot)

	// replays
	replaysRoot := &cobra.Command{Use: "replays", Short: "Manage browser replays"}
	replaysList := &cobra.Command{Use: "list <id>", Short: "List replays for a browser", Args: cobra.ExactArgs(1), RunE: runBrowsersReplaysList}
	addJSONOutputFlag(replaysList)
	replaysStart := &cobra.Command{
		Use:   "start <id>",
		Short: "Start a replay recording",
		Long: `Record a browser session and return its replay ID. Only macOS or GPU browsers
accept --framerate values above 20 fps. macOS recordings use the actual frame
rate of the live-view stream regardless of --framerate.`,
		Args: cobra.ExactArgs(1),
		RunE: runBrowsersReplaysStart,
	}
	replaysStart.Flags().Int("framerate", 0, "Recording framerate (1-60 fps; above 20 only on macOS or GPU browsers)")
	replaysStart.Flags().Int("max-duration", 0, "Maximum duration in seconds")
	replaysStart.Flags().Bool("record-audio", false, "Record audio in addition to video (default is video-only)")
	addJSONOutputFlag(replaysStart)
	replaysStop := &cobra.Command{Use: "stop <id> <replay-id>", Short: "Stop a replay recording", Args: cobra.ExactArgs(2), RunE: runBrowsersReplaysStop}
	replaysDownload := &cobra.Command{Use: "download <id> <replay-id>", Short: "Download a replay video", Args: cobra.ExactArgs(2), RunE: runBrowsersReplaysDownload}
	replaysDownload.Flags().StringP("output-file", "f", "", "Output file path for the replay video")
	replaysRoot.AddCommand(replaysList, replaysStart, replaysStop, replaysDownload)
	browsersCmd.AddCommand(replaysRoot)

	// process
	const processCommandHelp = `Use --command with an executable path or name on PATH and pass arguments with
--args. The executable runs in the browser VM without a shell. For shell syntax,
omit --command and pass the script after --; the CLI runs it with /bin/bash -c.`
	const processCommandFlagHelp = "Executable path or name on PATH (not run through a shell); use --args to pass arguments"
	procRoot := &cobra.Command{Use: "process", Short: "Manage processes inside the browser VM"}
	procExec := &cobra.Command{Use: "exec <id> [--] [command...]", Short: "Execute a command synchronously", Long: processCommandHelp, Args: cobra.MinimumNArgs(1), RunE: runBrowsersProcessExec}
	procExec.Flags().String("command", "", processCommandFlagHelp)
	procExec.Flags().StringSlice("args", []string{}, "Command arguments")
	procExec.Flags().String("cwd", "", "Working directory")
	procExec.Flags().Int("timeout", 0, "Timeout in seconds")
	procExec.Flags().String("as-user", "", "Run as user")
	procExec.Flags().Bool("as-root", false, "Run as root")
	procExec.Flags().StringArray("env", []string{}, "Environment variable to set for the process as KEY=VALUE (repeatable)")
	addJSONOutputFlag(procExec)
	procSpawn := &cobra.Command{Use: "spawn <id> [--] [command...]", Short: "Execute a command asynchronously", Long: processCommandHelp, Args: cobra.MinimumNArgs(1), RunE: runBrowsersProcessSpawn}
	procSpawn.Flags().String("command", "", processCommandFlagHelp)
	procSpawn.Flags().StringSlice("args", []string{}, "Command arguments")
	procSpawn.Flags().String("cwd", "", "Working directory")
	procSpawn.Flags().Int("timeout", 0, "Timeout in seconds")
	procSpawn.Flags().String("as-user", "", "Run as user")
	procSpawn.Flags().Bool("as-root", false, "Run as root")
	procSpawn.Flags().Bool("allocate-tty", false, "Allocate a pseudo-terminal (PTY) for interactive shells")
	procSpawn.Flags().Int64("cols", 0, "Initial terminal columns (requires --allocate-tty)")
	procSpawn.Flags().Int64("rows", 0, "Initial terminal rows (requires --allocate-tty)")
	procSpawn.Flags().StringArray("env", []string{}, "Environment variable to set for the process as KEY=VALUE (repeatable)")
	addJSONOutputFlag(procSpawn)
	procKill := &cobra.Command{Use: "kill <id> <process-id>", Short: "Send a signal to a process", Args: cobra.ExactArgs(2), RunE: runBrowsersProcessKill}
	procKill.Flags().String("signal", "TERM", "Signal to send (TERM, KILL, INT, HUP)")
	procStatus := &cobra.Command{Use: "status <id> <process-id>", Short: "Get process status", Args: cobra.ExactArgs(2), RunE: runBrowsersProcessStatus}
	procStdin := &cobra.Command{Use: "stdin <id> <process-id>", Short: "Write to process stdin (base64)", Args: cobra.ExactArgs(2), RunE: runBrowsersProcessStdin}
	procStdin.Flags().String("data-b64", "", "Base64-encoded data to write to stdin")
	_ = procStdin.MarkFlagRequired("data-b64")
	procStdoutStream := &cobra.Command{Use: "stdout-stream <id> <process-id>", Short: "Stream process stdout/stderr", Args: cobra.ExactArgs(2), RunE: runBrowsersProcessStdoutStream}
	procResize := &cobra.Command{Use: "resize <id> <process-id>", Short: "Resize a PTY-backed process terminal", Args: cobra.ExactArgs(2), RunE: runBrowsersProcessResize}
	procResize.Flags().Int64("cols", 0, "New terminal columns (required)")
	procResize.Flags().Int64("rows", 0, "New terminal rows (required)")
	_ = procResize.MarkFlagRequired("cols")
	_ = procResize.MarkFlagRequired("rows")
	procRoot.AddCommand(procExec, procSpawn, procKill, procStatus, procStdin, procStdoutStream, procResize)
	browsersCmd.AddCommand(procRoot)

	// fs
	fsRoot := &cobra.Command{Use: "fs", Short: "Browser filesystem operations"}
	fsNewDir := &cobra.Command{Use: "new-directory <id>", Short: "Create a new directory", Args: cobra.ExactArgs(1), RunE: runBrowsersFSNewDirectory}
	fsNewDir.Flags().String("path", "", "Absolute directory path to create")
	_ = fsNewDir.MarkFlagRequired("path")
	fsNewDir.Flags().String("mode", "", "Directory mode (octal string)")
	fsDelDir := &cobra.Command{Use: "delete-directory <id>", Short: "Delete a directory", Args: cobra.ExactArgs(1), RunE: runBrowsersFSDeleteDirectory}
	fsDelDir.Flags().String("path", "", "Absolute directory path to delete")
	_ = fsDelDir.MarkFlagRequired("path")
	fsDelFile := &cobra.Command{Use: "delete-file <id>", Short: "Delete a file", Args: cobra.ExactArgs(1), RunE: runBrowsersFSDeleteFile}
	fsDelFile.Flags().String("path", "", "Absolute file path to delete")
	_ = fsDelFile.MarkFlagRequired("path")
	fsDownloadZip := &cobra.Command{Use: "download-dir-zip <id>", Short: "Download a directory as zip", Args: cobra.ExactArgs(1), RunE: runBrowsersFSDownloadDirZip}
	fsDownloadZip.Flags().String("path", "", "Absolute directory path to download")
	_ = fsDownloadZip.MarkFlagRequired("path")
	fsDownloadZip.Flags().StringP("output", "o", "", "Output zip file path")
	fsFileInfo := &cobra.Command{Use: "file-info <id>", Short: "Get file or directory info", Args: cobra.ExactArgs(1), RunE: runBrowsersFSFileInfo}
	fsFileInfo.Flags().String("path", "", "Absolute file or directory path")
	_ = fsFileInfo.MarkFlagRequired("path")
	addJSONOutputFlag(fsFileInfo)
	fsListFiles := &cobra.Command{Use: "list-files <id>", Short: "List files in a directory", Args: cobra.ExactArgs(1), RunE: runBrowsersFSListFiles}
	fsListFiles.Flags().String("path", "", "Absolute directory path")
	_ = fsListFiles.MarkFlagRequired("path")
	addJSONOutputFlag(fsListFiles)
	fsMove := &cobra.Command{Use: "move <id>", Short: "Move or rename a file or directory", Args: cobra.ExactArgs(1), RunE: runBrowsersFSMove}
	fsMove.Flags().String("src", "", "Absolute source path")
	fsMove.Flags().String("dest", "", "Absolute destination path")
	_ = fsMove.MarkFlagRequired("src")
	_ = fsMove.MarkFlagRequired("dest")
	fsReadFile := &cobra.Command{Use: "read-file <id>", Short: "Read a file", Args: cobra.ExactArgs(1), RunE: runBrowsersFSReadFile}
	fsReadFile.Flags().String("path", "", "Absolute file path")
	_ = fsReadFile.MarkFlagRequired("path")
	fsReadFile.Flags().StringP("output", "o", "", "Output file path (optional)")
	fsSetPerms := &cobra.Command{Use: "set-permissions <id>", Short: "Set file permissions or ownership", Args: cobra.ExactArgs(1), RunE: runBrowsersFSSetPermissions}
	fsSetPerms.Flags().String("path", "", "Absolute path")
	fsSetPerms.Flags().String("mode", "", "File mode bits (octal string)")
	_ = fsSetPerms.MarkFlagRequired("path")
	_ = fsSetPerms.MarkFlagRequired("mode")
	fsSetPerms.Flags().String("owner", "", "New owner username or UID")
	fsSetPerms.Flags().String("group", "", "New group name or GID")

	// fs upload
	fsUpload := &cobra.Command{Use: "upload <id>", Short: "Upload one or more files", Args: cobra.ExactArgs(1), RunE: runBrowsersFSUpload}
	fsUpload.Flags().StringSlice("file", []string{}, "Mapping local:remote (repeatable)")
	fsUpload.Flags().String("dest-dir", "", "Destination directory for uploads")
	fsUpload.Flags().StringSlice("paths", []string{}, "Local file paths to upload")

	// fs upload-zip
	fsUploadZip := &cobra.Command{Use: "upload-zip <id>", Short: "Upload a zip and extract it", Args: cobra.ExactArgs(1), RunE: runBrowsersFSUploadZip}
	fsUploadZip.Flags().String("zip", "", "Local zip file path")
	_ = fsUploadZip.MarkFlagRequired("zip")
	fsUploadZip.Flags().String("dest-dir", "", "Destination directory to extract to")
	_ = fsUploadZip.MarkFlagRequired("dest-dir")

	// fs write-file
	fsWriteFile := &cobra.Command{Use: "write-file <id>", Short: "Write a file from local data", Args: cobra.ExactArgs(1), RunE: runBrowsersFSWriteFile}
	fsWriteFile.Flags().String("path", "", "Destination absolute file path")
	_ = fsWriteFile.MarkFlagRequired("path")
	fsWriteFile.Flags().String("mode", "", "File mode (octal string)")
	fsWriteFile.Flags().String("source", "", "Local source file path")
	_ = fsWriteFile.MarkFlagRequired("source")

	// fs watch
	fsWatchRoot := &cobra.Command{Use: "watch", Short: "Watch directories for changes"}
	fsWatchStart := &cobra.Command{Use: "start <id>", Short: "Start watching a directory", Args: cobra.ExactArgs(1), RunE: runBrowsersFSWatchStart}
	fsWatchStart.Flags().String("path", "", "Directory to watch (required)")
	_ = fsWatchStart.MarkFlagRequired("path")
	fsWatchStart.Flags().Bool("recursive", false, "Watch recursively")
	addJSONOutputFlag(fsWatchStart)
	fsWatchStop := &cobra.Command{Use: "stop <id> <watch-id>", Short: "Stop watching a directory", Args: cobra.ExactArgs(2), RunE: runBrowsersFSWatchStop}
	fsWatchEvents := &cobra.Command{Use: "events <id> <watch-id>", Short: "Stream filesystem events", Args: cobra.ExactArgs(2), RunE: runBrowsersFSWatchEvents}
	fsWatchRoot.AddCommand(fsWatchStart, fsWatchStop, fsWatchEvents)

	fsRoot.AddCommand(fsNewDir, fsDelDir, fsDelFile, fsDownloadZip, fsFileInfo, fsListFiles, fsMove, fsReadFile, fsSetPerms, fsUpload, fsUploadZip, fsWriteFile, fsWatchRoot)
	browsersCmd.AddCommand(fsRoot)

	// extensions
	extensionsRoot := &cobra.Command{Use: "extensions", Short: "Add browser extensions to a running instance"}
	extensionsUpload := &cobra.Command{
		Use:   "upload <id> <extension-path>...",
		Short: "Upload one or more unpacked extensions to a browser",
		Long: `Upload and activate one or more unpacked Chromium extensions. Each directory
must contain manifest.json. Chromium may restart if live activation fails or
enterprise policy requires it.`,
		Args: cobra.MinimumNArgs(2),
		RunE: runBrowsersExtensionsUpload,
	}
	extensionsUpload.Flags().StringArray("name", nil, "Folder name under /home/kernel/extensions (1-255 letters, digits, dots, underscores, or hyphens); repeat once per path in order, or omit to generate names")
	extensionsRoot.AddCommand(extensionsUpload)
	browsersCmd.AddCommand(extensionsRoot)

	// computer
	computerRoot := &cobra.Command{Use: "computer", Short: "OS-level mouse & screen controls"}
	computerClick := &cobra.Command{Use: "click-mouse <id>", Short: "Click mouse at coordinates", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerClickMouse}
	computerClick.Flags().Int64("x", 0, "X coordinate")
	computerClick.Flags().Int64("y", 0, "Y coordinate")
	_ = computerClick.MarkFlagRequired("x")
	_ = computerClick.MarkFlagRequired("y")
	computerClick.Flags().Int64("num-clicks", 1, "Number of clicks")
	computerClick.Flags().String("button", "left", "Mouse button: left,right,middle,back,forward")
	computerClick.Flags().String("click-type", "click", "Click type: down,up,click")
	computerClick.Flags().StringSlice("hold-key", []string{}, "Modifier keys to hold (repeatable)")

	computerMove := &cobra.Command{Use: "move-mouse <id>", Short: "Move mouse to coordinates", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerMoveMouse}
	computerMove.Flags().Int64("x", 0, "X coordinate")
	computerMove.Flags().Int64("y", 0, "Y coordinate")
	_ = computerMove.MarkFlagRequired("x")
	_ = computerMove.MarkFlagRequired("y")
	computerMove.Flags().StringSlice("hold-key", []string{}, "Modifier keys to hold (repeatable)")
	computerMove.Flags().Bool("smooth", true, "Use human-like Bezier curve path instead of instant teleport")
	computerMove.Flags().Int64("duration-ms", 0, "Target duration in ms for smooth movement (50-5000, 0 for auto)")

	computerScreenshot := &cobra.Command{Use: "screenshot <id>", Short: "Capture a screenshot (optionally of a region)", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerScreenshot}
	computerScreenshot.Flags().Int64("x", 0, "Top-left X")
	computerScreenshot.Flags().Int64("y", 0, "Top-left Y")
	computerScreenshot.Flags().Int64("width", 0, "Region width")
	computerScreenshot.Flags().Int64("height", 0, "Region height")
	computerScreenshot.Flags().String("to", "", "Output file path for the PNG image")
	_ = computerScreenshot.MarkFlagRequired("to")

	computerType := &cobra.Command{Use: "type <id>", Short: "Type text on the browser instance", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerTypeText}
	computerType.Flags().String("text", "", "Text to type")
	_ = computerType.MarkFlagRequired("text")
	computerType.Flags().Int64("delay", 0, "Delay in milliseconds between keystrokes")

	// computer press-key
	computerPressKey := &cobra.Command{Use: "press-key <id>", Short: "Press one or more keys", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerPressKey}
	computerPressKey.Flags().StringSlice("key", []string{}, "One X11 keysym or chord per value, e.g. Return, Ctrl+t, or Ctrl+minus. Use X11 names for punctuation in chords; a literal hyphen is accepted as an alias, so Ctrl+- is normalized to Ctrl+minus (repeatable)")
	_ = computerPressKey.MarkFlagRequired("key")
	computerPressKey.Flags().Int64("duration", 0, "Duration to hold keys down in ms (0=tap)")
	computerPressKey.Flags().StringSlice("hold-key", []string{}, "Modifier keys to hold (repeatable)")

	// computer scroll
	computerScroll := &cobra.Command{Use: "scroll <id>", Short: "Scroll the mouse wheel", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerScroll}
	computerScroll.Flags().Int64("x", 0, "X coordinate")
	computerScroll.Flags().Int64("y", 0, "Y coordinate")
	_ = computerScroll.MarkFlagRequired("x")
	_ = computerScroll.MarkFlagRequired("y")
	computerScroll.Flags().Int64("delta-x", 0, "Horizontal scroll amount (+right, -left)")
	computerScroll.Flags().Int64("delta-y", 0, "Vertical scroll amount (+down, -up)")
	computerScroll.Flags().StringSlice("hold-key", []string{}, "Modifier keys to hold (repeatable)")

	// computer drag-mouse
	computerDrag := &cobra.Command{Use: "drag-mouse <id>", Short: "Drag the mouse along a path", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerDragMouse}
	computerDrag.Flags().StringArray("point", []string{}, "Add a point as x,y (repeatable)")
	computerDrag.Flags().Int64("delay", 0, "Delay before dragging starts in ms")
	computerDrag.Flags().Int64("step-delay-ms", 0, "Delay between steps while dragging (ms)")
	computerDrag.Flags().Int64("steps-per-segment", 0, "Number of move steps per path segment")
	computerDrag.Flags().String("button", "left", "Mouse button: left,middle,right")
	computerDrag.Flags().StringSlice("hold-key", []string{}, "Modifier keys to hold (repeatable)")
	computerDrag.Flags().Bool("smooth", true, "Use human-like Bezier curves between waypoints")
	computerDrag.Flags().Int64("duration-ms", 0, "Target duration in ms for smooth drag (50-10000, 0 for auto)")

	// computer set-cursor
	computerSetCursor := &cobra.Command{Use: "set-cursor <id>", Short: "Hide or show the cursor", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerSetCursor}
	computerSetCursor.Flags().String("hidden", "", "Whether to hide the cursor: true or false")
	_ = computerSetCursor.MarkFlagRequired("hidden")

	// computer get-mouse-position
	computerGetMousePosition := &cobra.Command{Use: "get-mouse-position <id>", Short: "Get current mouse cursor position", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerGetMousePosition}
	addJSONOutputFlag(computerGetMousePosition)

	// computer batch
	computerBatch := &cobra.Command{Use: "batch <id>", Short: "Execute a batch of computer actions from JSON", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerBatch}
	computerBatch.Flags().String("actions", "", "JSON object with actions array (e.g., {\"actions\":[{\"type\":\"click_mouse\",...}]})")
	_ = computerBatch.MarkFlagRequired("actions")

	// computer read-clipboard
	computerReadClipboard := &cobra.Command{Use: "read-clipboard <id>", Short: "Read text from the browser clipboard", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerReadClipboard}
	addJSONOutputFlag(computerReadClipboard)

	// computer write-clipboard
	computerWriteClipboard := &cobra.Command{Use: "write-clipboard <id>", Short: "Write text to the browser clipboard", Args: cobra.ExactArgs(1), RunE: runBrowsersComputerWriteClipboard}
	computerWriteClipboard.Flags().String("text", "", "Text to write to the clipboard")
	_ = computerWriteClipboard.MarkFlagRequired("text")

	computerRoot.AddCommand(computerClick, computerMove, computerScreenshot, computerType, computerPressKey, computerScroll, computerDrag, computerSetCursor, computerGetMousePosition, computerBatch, computerReadClipboard, computerWriteClipboard)
	browsersCmd.AddCommand(computerRoot)

	browsersCmd.AddCommand(newBrowsersPlaywrightCommand())

	// repl
	replCmd := &cobra.Command{
		Use:   "repl <id> [code]",
		Short: "Execute JavaScript in the browser's persistent REPL",
		Long: `Execute JavaScript in a persistent Node.js runtime inside the browser VM.
Top-level bindings, closures, mutations, and dynamically imported modules persist
across calls until the REPL is reset or replaced. Run 'repl.help()' to list the
available methods, or 'repl.help("click")' for detailed help on one of them.

Code may be passed as an argument or piped via stdin. Expression values are
ignored: emit output with 'repl.write(...)', console methods, or
'repl.emitImage(...)'. The runtime also exposes browser-control helpers, WebMCP,
Patchright, Playwright, and raw CDP.

Executions are serialized. A timeout, crash, OOM, or protocol failure terminates
the REPL and changes its repl_id, discarding top-level bindings. This is
unrestricted code execution inside the browser VM and is not sandboxed.`,
		Args: cobra.MinimumNArgs(1),
		RunE: runBrowsersRepl,
	}
	replCmd.Flags().Bool("reset", false, "Terminate the current REPL and start a fresh one before evaluating code")
	replCmd.Flags().Int64("timeout-sec", 0, "Maximum execution time in seconds (default 60)")
	replCmd.Flags().String("image-dir", "", "Directory to save images emitted by repl.emitImage(...)")
	addJSONOutputFlag(replCmd)
	browsersCmd.AddCommand(replCmd)
	browsersCmd.AddCommand(newBrowsersWebMCPCommand())

	// Add flags for create command
	addJSONOutputFlag(browsersCreateCmd)
	browsersCreateCmd.Flags().BoolP("stealth", "s", false, "Deprecated: enable challenge handling and use Kernel's default stealth proxy if no proxy is set. Off by default; prefer --challenge-handling and --proxy-mode")
	browsersCreateCmd.Flags().Bool("challenge-handling", false, "Automatically handle challenges such as CAPTCHAs (off by default); does not select a proxy")
	browsersCreateCmd.Flags().Bool("captcha-solver", false, captchaSolverAliasHelp)
	browsersCreateCmd.Flags().BoolP("headless", "H", false, "Launch browser without GUI access")
	browsersCreateCmd.Flags().Bool("gpu", false, "Launch browser with hardware-accelerated GPU rendering")
	browsersCreateCmd.Flags().String("memory", "", "Memory for a non-GPU browser session. Headless: '1GiB' (default), '2GiB' or '4GiB'. Headful: '8GiB' (default) or '16GiB'")
	browsersCreateCmd.Flags().String("video-memory", "", "Video memory (VRAM) for a GPU browser session (requires --gpu): '3GiB' (default, 4 vCPU/6GiB memory) or '6GiB' (8 vCPU/12GiB memory)")
	browsersCreateCmd.Flags().String("fingerprint-os", "", "Closed beta browser fingerprint OS override: linux or macos. Contact Kernel to enable; requires --challenge-handling, --headless=false, --gpu=false, and default memory")
	browsersCreateCmd.Flags().String("platform-os", "", "Browser host OS: linux (default) or macos (active Start-Up or Enterprise plan, including Start-Up trials; headful, us-east only, subject to capacity). See command help for configuration restrictions")
	browsersCreateCmd.Flags().Int64("bandwidth-download-mbps", 0, "Download limit (internet to browser) in Mbps (1-300; default 300)")
	browsersCreateCmd.Flags().Int64("bandwidth-upload-mbps", 0, "Upload limit (browser to internet) in Mbps (1-300; default 300)")
	browsersCreateCmd.Flags().String("invocation-id", "", "Associate the browser session with an invocation")
	browsersCreateCmd.Flags().Bool("kiosk", false, "Launch browser in kiosk mode")
	browsersCreateCmd.Flags().IntP("timeout", "t", 60, "Timeout in seconds for the browser session")
	browsersCreateCmd.Flags().Int64(standbyIdleTimeoutFlag, 0, "Seconds after the last connection closes before standby (10-300); omit to use the platform default. Not supported on GPU or macOS browsers or when acquiring from a pool")
	browsersCreateCmd.Flags().String("profile-id", "", "Profile ID to load into the browser session (mutually exclusive with --profile-name)")
	browsersCreateCmd.Flags().String("profile-name", "", "Profile name to load into the browser session (mutually exclusive with --profile-id)")
	browsersCreateCmd.Flags().Bool("save-changes", false, "If set, save changes back to the profile when the session ends")
	browsersCreateCmd.Flags().String("proxy-id", "", "Proxy ID to use for the browser session (mutually exclusive with --proxy-name and --proxy-mode)")
	browsersCreateCmd.Flags().String("proxy-name", "", "Proxy name to use for the browser session; must match exactly one active proxy in the project (mutually exclusive with --proxy-id and --proxy-mode)")
	browsersCreateCmd.Flags().String("proxy-mode", "", proxyModeHelp)
	browsersCreateCmd.Flags().String("region", "", "Geographic region for the session: 'us-east', 'us-west', 'eu-west', or 'ap-southeast'. Fixed once the session is created; requires a Start-Up or Enterprise plan and defaults to us-east")
	browsersCreateCmd.Flags().StringSlice("private-host", nil, "Destinations the browser reaches directly through its own network instead of Kernel-managed egress, for private hosts on a VPN or tunnel the session joins (repeat or comma-separated, max 32). Accepts hostname patterns ('*.example.ts.net'), IPs ('10.1.30.63', '[fd00::1]'), and private CIDRs ('100.64.0.0/10'). Replaces the default private ranges (RFC1918, 100.64.0.0/10, fc00::/7); omit to keep them. Fixed once the session is created")
	browsersCreateCmd.Flags().StringSlice("allowed-host", nil, "Set an egress allowlist at creation: the only destinations the browser may reach through Kernel-managed egress (repeat or comma-separated, max 100); anything else is refused with a 403 (network_policy_denied). Filters Kernel-managed egress only, not all browser VM traffic. Accepts exact hostnames ('example.com'), a leading wildcard matching subdomains only ('*.example.com'), public IPs ('8.8.8.8', '[2001:4860:4860::8888]'), and public CIDRs ('8.8.4.0/24'). No ports, paths, or schemes. --start-url must be allowed. Omit for unfiltered egress; an empty list is invalid. Requires proxy v3; cannot be combined with --pool-id or --pool-name, even with --yes. An existing list can be replaced or removed with 'browsers update'; it cannot be added later if omitted at creation or removed")
	browsersCreateCmd.Flags().StringArray("proxy-route", nil, "Route HOST[,HOST...]=PROXY through a proxy (repeatable, max 10 routes and 50 hosts per route). PROXY is an ID by default; use id:ID or name:NAME explicitly. Exact hosts beat wildcards (longer suffixes win); *.example.com excludes example.com. Unmatched hosts use --proxy-* or default egress. Routes also apply to start_url and other setup traffic. Create-only")
	browsersCreateCmd.Flags().String("start-url", "", "Initial page to open after applying location settings (best-effort)")
	browsersCreateCmd.Flags().Bool("start-replay", false, "Start replay recording when the browser is created or acquired; with --pool-id or --pool-name, overrides the pool's configured default")
	browsersCreateCmd.Flags().String("timezone", "", "Session timezone override (IANA, e.g. Europe/Berlin); omit to use the managed proxy's timezone if available, otherwise the browser region's default")
	browsersCreateCmd.Flags().String("locale", "", "Session locale override (supported canonical BCP 47, e.g. de-DE); omit to use the managed proxy's locale if available, otherwise the browser region's default")
	browsersCreateCmd.Flags().StringSlice("extension", []string{}, "Extension IDs or names to load (repeatable; may be passed multiple times or comma-separated)")
	browsersCreateCmd.Flags().String("viewport", "", browserViewportFlagHelp)
	browsersCreateCmd.Flags().Bool("viewport-interactive", false, "Interactively choose a viewport preset for the browser's host OS")
	browsersCreateCmd.Flags().StringArray("vault", nil, "Vault ID or name to attach for credential/card fill at creation (repeatable, max 20; incompatible with pools; see vaults --help)")
	browsersCreateCmd.Flags().String("pool-id", "", "Browser pool ID to acquire from (mutually exclusive with --pool-name)")
	browsersCreateCmd.Flags().String("pool-name", "", "Browser pool name to acquire from (mutually exclusive with --pool-id)")
	browsersCreateCmd.Flags().String("telemetry", "", "Configure telemetry (opt-in): --telemetry=all (default set), --telemetry=off (disable), or a comma-separated category list that overrides the default set. "+telemetryCategoryFlagHelp+" "+networkTelemetryVaultHelp)
	browsersCreateCmd.Flags().String("telemetry-cdp-exclude", "", "Leave the named CDP methods out of control telemetry's cdp_command events, comma-separated (e.g. Input.dispatchMouseEvent,Page.captureScreenshot); --telemetry-cdp-exclude=none clears the list. Excluded commands are still relayed to the browser, they just produce no event")
	browsersCreateCmd.Flags().String("telemetry-export-otlp", "", "Export captured telemetry over OTLP to one of the org's configured destinations, by ID or name; --telemetry-export-otlp=off disables export. Implies --telemetry=all when --telemetry is not set, since export requires capture")
	browsersCreateCmd.Flags().String("telemetry-storage", "", "Whether to persist captured telemetry to Kernel storage: on (default) or off. Turning storage off requires --telemetry-export-otlp=<destination> in the same command, so events are only available on the live stream and through the export; it cannot be changed after the browser is created")
	browsersCreateCmd.Flags().String("name", "", "Optional unique name for the browser session (used to find it later; can be changed with 'browsers update --name')")
	browsersCreateCmd.Flags().StringArray("tag", nil, "Set a tag KEY=VALUE on the session (repeatable; up to 50 pairs)")
	browsersCreateCmd.Flags().BoolP("yes", "y", false, "Skip confirmation prompts")
	browsersCreateCmd.Flags().String("chrome-policy", "", "Custom Chrome enterprise policy as a JSON object")
	browsersCreateCmd.Flags().String("chrome-policy-file", "", "Read Chrome enterprise policy (JSON object) from a file (use '-' for stdin)")
	browsersCreateCmd.MarkFlagsMutuallyExclusive("chrome-policy", "chrome-policy-file")
	addSplitFlags(browsersCreateCmd)

	// curl
	curlCmd := &cobra.Command{
		Use:   "curl <session-id> <url>",
		Short: "Make HTTP requests through a browser session",
		Long: `Execute HTTP requests through Chrome's network stack, inheriting the
browser's TLS fingerprint, cookies, proxy configuration, and headers.
Works like curl but requests go through the browser session. Redirects are
followed automatically by Chromium.

By default, the response body is streamed as raw bytes. Pass
--response-encoding=utf8 or --response-encoding=base64 to request an encoded
body from the API. This mode accepts one value per request header and a
--max-time of 1 to 60 seconds.`,
		Args: cobra.ExactArgs(2),
		RunE: runBrowsersCurl,
	}
	curlCmd.Flags().StringP("request", "X", "", "HTTP method (default: GET)")
	curlCmd.Flags().StringArrayP("header", "H", nil, "HTTP header (repeatable, \"Key: Value\" format)")
	curlCmd.Flags().StringP("data", "d", "", "Request body")
	curlCmd.Flags().String("data-file", "", "Read request body from file")
	curlCmd.Flags().Float64("max-time", 30, "Maximum time allowed for the request in seconds")
	curlCmd.Flags().String("response-encoding", "", "Response body encoding: utf8 or base64 (default: raw bytes)")
	curlCmd.Flags().StringP("output", "o", "", "Write response body to file")
	curlCmd.Flags().BoolP("head", "I", false, "Fetch headers only")
	curlCmd.Flags().BoolP("include", "i", false, "Include response headers in output")
	curlCmd.Flags().StringP("dump-header", "D", "", "Write received headers to file (use - for stdout)")
	curlCmd.Flags().StringP("write-out", "w", "", "Output text after completion; supports %{http_code}, %{response_code}, %{time_total}, %{size_download}")
	curlCmd.Flags().BoolP("fail", "f", false, "Fail with no body output on HTTP errors")
	curlCmd.Flags().BoolP("silent", "s", false, "Suppress progress output")
	browsersCmd.AddCommand(curlCmd)

	telemetryRoot := &cobra.Command{Use: "telemetry", Short: "Browser telemetry operations"}
	telemetryStream := &cobra.Command{Use: "stream <id>", Short: "Stream live telemetry events", Long: "Stream live telemetry events.\n\n" + pageCrashTelemetryHelp, Args: cobra.ExactArgs(1), RunE: runBrowsersTelemetryStream}
	telemetryStream.Flags().StringSlice("categories", []string{}, "Filter by event category (console,network,page,interaction,control,platform,connection,system,screenshot,captcha,monitor)")
	telemetryStream.Flags().StringSlice("types", []string{}, "Deliver only these event types, filtered server-side (e.g. captcha_solve_started,captcha_challenge_result)")
	telemetryStream.Flags().Int64("seq", -1, "Resume after sequence number N (Last-Event-ID); replays events with seq > N. Default -1 streams from now")
	telemetryStream.Flags().StringP("output", "o", "", "Output format: json for newline-delimited JSON envelopes")
	telemetryStream.Flags().String("replay", "", "Replay buffered events on connect: --replay=all starts from the oldest retained event")
	telemetryStream.MarkFlagsMutuallyExclusive("seq", "replay")
	telemetryRoot.AddCommand(telemetryStream)

	telemetryEvents := &cobra.Command{Use: "events <id>", Short: "Read historical telemetry events (paged)", Long: "Read historical telemetry events.\n\n" + pageCrashTelemetryHelp, Args: cobra.ExactArgs(1), RunE: runBrowsersTelemetryEvents}
	telemetryEvents.Flags().Int64("limit", 0, "Maximum number of events per page (1-100, default 20)")
	telemetryEvents.Flags().Int64("offset", 0, "Pagination cursor: pass the X-Next-Offset from a previous response")
	telemetryEvents.Flags().String("order", "", "Read direction: asc (default) reads oldest first, desc reads newest first (cannot be combined with --since)")
	telemetryEvents.Flags().String("since", "", "Window start: RFC-3339 timestamp or a duration like 5m (default 5m). Ignored when --offset is set")
	telemetryEvents.Flags().String("until", "", "Window end (exclusive): RFC-3339 timestamp or a duration like 5m")
	telemetryEvents.Flags().StringSlice("categories", []string{}, "Filter by event category (console,network,page,interaction,control,platform,connection,system,screenshot,captcha,monitor)")
	telemetryEvents.Flags().StringSlice("types", []string{}, "Filter by event type (e.g. page_crashed,captcha_challenge_result); combines with --categories, an event must match both")
	telemetryEvents.Flags().Bool("all", false, "Walk every page in the window instead of just the first (ignores --offset)")
	addJSONOutputFlag(telemetryEvents)
	telemetryRoot.AddCommand(telemetryEvents)
	browsersCmd.AddCommand(telemetryRoot)

	// no flags for view; it takes a single positional argument
}

func runBrowsersList(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	out, _ := cmd.Flags().GetString("output")
	includeDeleted, _ := cmd.Flags().GetBool("include-deleted")
	status, _ := cmd.Flags().GetString("status")
	limit, _ := cmd.Flags().GetInt("limit")
	offset, _ := cmd.Flags().GetInt("offset")
	pageToken, _ := cmd.Flags().GetString("page-token")
	query, _ := cmd.Flags().GetString("query")
	region, _ := cmd.Flags().GetString("region")
	project, _ := cmd.Flags().GetString("project")
	tags, _ := tagsFromFlag(cmd, "tag")
	return b.List(cmd.Context(), BrowsersListInput{
		Output:         out,
		IncludeDeleted: includeDeleted,
		Status:         status,
		Limit:          limit,
		Offset:         offset,
		PageToken:      pageToken,
		Query:          query,
		Region:         region,
		Tags:           tags,
		Project:        resolveProjectSelection(project),
	})
}

// poolLeaseAllowedFlags returns the `browsers create` flags that are compatible with
// acquiring a session from a pool (--pool-id/--pool-name). When a pool flag is set, the
// pool determines browser configuration, so any other browser-config flag set alongside it
// triggers a conflict warning. Session-only flags like --chrome-policy must stay out of
// this set so they correctly surface that warning rather than being silently ignored.
func poolLeaseAllowedFlags() map[string]bool {
	return map[string]bool{
		"pool-id":               true,
		"pool-name":             true,
		"timeout":               true,
		"name":                  true,
		"start-url":             true,
		"start-replay":          true,
		"tag":                   true,
		"telemetry":             true,
		"telemetry-cdp-exclude": true,
		"profile-id":            true,
		"profile-name":          true,
		"save-changes":          true,
		"output":                true,
		"yes":                   true,
		"split":                 true,
		"split-ratio":           true,
		// Global persistent flags that don't configure browsers
		"no-color":  true,
		"log-level": true,
	}
}

func runBrowsersCreate(cmd *cobra.Command, args []string) error {
	splitDir, splitRatio, splitRequested, err := splitRequest(cmd)
	if err != nil {
		return err
	}
	var splitTerm termctl.Terminal
	var splitPane *termctl.Pane
	if splitRequested {
		splitTerm, splitPane, err = preflightSplit(cmd.Context(), splitRatio)
		if err != nil {
			return err
		}
	}

	client := getKernelClient(cmd)

	// Get flag values
	stealthVal, _ := cmd.Flags().GetBool("stealth")
	headlessVal, _ := cmd.Flags().GetBool("headless")
	gpuVal, _ := cmd.Flags().GetBool("gpu")
	memory, _ := cmd.Flags().GetString("memory")
	videoMemory, _ := cmd.Flags().GetString("video-memory")
	fingerprintOS, _ := cmd.Flags().GetString("fingerprint-os")
	platformOS, _ := cmd.Flags().GetString("platform-os")
	invocationID, _ := cmd.Flags().GetString("invocation-id")
	kioskVal, _ := cmd.Flags().GetBool("kiosk")
	timeout, _ := cmd.Flags().GetInt("timeout")
	standbyIdleTimeout := readInt64Flag(cmd.Flags(), standbyIdleTimeoutFlag)
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")
	saveChanges, _ := cmd.Flags().GetBool("save-changes")
	proxyID, _ := cmd.Flags().GetString("proxy-id")
	proxyName, _ := cmd.Flags().GetString("proxy-name")
	proxyMode, _ := cmd.Flags().GetString("proxy-mode")
	region, _ := cmd.Flags().GetString("region")
	privateHosts, _ := cmd.Flags().GetStringSlice("private-host")
	allowedHosts, _ := cmd.Flags().GetStringSlice("allowed-host")
	proxyRoutes, _ := cmd.Flags().GetStringArray("proxy-route")
	downloadMbps := readInt64Flag(cmd.Flags(), "bandwidth-download-mbps")
	uploadMbps := readInt64Flag(cmd.Flags(), "bandwidth-upload-mbps")
	startURL, _ := cmd.Flags().GetString("start-url")
	startReplay, _ := cmd.Flags().GetBool("start-replay")
	timezone, _ := cmd.Flags().GetString("timezone")
	locale, _ := cmd.Flags().GetString("locale")
	extensions, _ := cmd.Flags().GetStringSlice("extension")
	vaults, _ := cmd.Flags().GetStringArray("vault")
	viewport, _ := cmd.Flags().GetString("viewport")
	viewportInteractive, _ := cmd.Flags().GetBool("viewport-interactive")
	poolID, _ := cmd.Flags().GetString("pool-id")
	poolName, _ := cmd.Flags().GetString("pool-name")
	telemetry, _ := cmd.Flags().GetString("telemetry")
	telemetryCdpExclude, _ := cmd.Flags().GetString("telemetry-cdp-exclude")
	telemetryExport, _ := cmd.Flags().GetString("telemetry-export-otlp")
	telemetryStorage, _ := cmd.Flags().GetString("telemetry-storage")
	name, _ := cmd.Flags().GetString("name")
	tags, _ := tagsFromFlag(cmd, "tag")
	chromePolicy, _ := cmd.Flags().GetString("chrome-policy")
	chromePolicyFile, _ := cmd.Flags().GetString("chrome-policy-file")
	output, _ := cmd.Flags().GetString("output")
	skipConfirm, _ := cmd.Flags().GetBool("yes")

	if cmd.Flags().Changed("vault") {
		if len(vaults) == 0 {
			return fmt.Errorf("--vault requires a vault ID or name")
		}
		if poolID != "" || poolName != "" {
			return fmt.Errorf("--vault cannot be used with --pool-id or --pool-name; create a new browser to attach vaults")
		}
	}

	if (poolID != "" || poolName != "") && cmd.Flags().Changed("proxy-route") {
		return fmt.Errorf("--proxy-route cannot be used with --pool-id or --pool-name; routes require a new browser")
	}

	if (poolID != "" || poolName != "") && cmd.Flags().Changed("allowed-host") {
		return fmt.Errorf("--allowed-host cannot be used with --pool-id or --pool-name; a leased browser uses the pool's allowlist (set it with 'browser-pools create/update --allowed-host')")
	}

	if (poolID != "" || poolName != "") && (downloadMbps.Set || uploadMbps.Set) {
		return fmt.Errorf("--bandwidth-download-mbps and --bandwidth-upload-mbps require a new browser and cannot be used with --pool-id or --pool-name")
	}

	if (poolID != "" || poolName != "") && standbyIdleTimeout.Set {
		return fmt.Errorf("cannot use --%s with --pool-id or --pool-name; change it after acquisition with 'kernel browsers update'", standbyIdleTimeoutFlag)
	}

	if poolID != "" && poolName != "" {
		pterm.Error.Println("must specify at most one of --pool-id or --pool-name")
		return nil
	}

	if poolID != "" || poolName != "" {
		// When using a pool, configuration comes from the pool itself, but
		// name, start URL, tags, telemetry, and profile apply per-lease to the acquired
		// session — they mirror the fields BrowserPoolAcquireParams accepts.
		allowedFlags := poolLeaseAllowedFlags()

		// Check if any browser configuration flags were set (which would conflict).
		var conflicts []string
		cmd.Flags().Visit(func(f *pflag.Flag) {
			if !allowedFlags[f.Name] {
				conflicts = append(conflicts, "--"+f.Name)
			}
		})

		if len(conflicts) > 0 {
			flagLabel := "--pool-id"
			if poolName != "" {
				flagLabel = "--pool-name"
			}
			pterm.Warning.Printf("You specified %s, but also provided browser configuration flags: %s\n", flagLabel, strings.Join(conflicts, ", "))
			pterm.Info.Println("When using a pool, all browser configuration comes from the pool itself.")
			pterm.Info.Println("The conflicting flags will be ignored.")

			if !skipConfirm {
				result, err := interactive.Confirm(
					fmt.Sprintf("ignore conflicting browser configuration flags (%s) and continue with %s", strings.Join(conflicts, ", "), flagLabel),
					"Continue with pool configuration?",
				)
				if err != nil {
					return err
				}
				if !result {
					pterm.Info.Println("Cancelled. Remove conflicting flags or omit the pool flag.")
					return nil
				}
			}
			pterm.Success.Println("Proceeding with pool configuration...")
		}

		pool := poolID
		if pool == "" {
			pool = poolName
		}

		if output != "json" {
			pterm.Info.Printf("Acquiring browser from pool %s...\n", pool)
		}
		poolSvc := client.BrowserPools

		var acquireTimeout int64
		if cmd.Flags().Changed("timeout") && timeout > 0 {
			acquireTimeout = int64(timeout)
		}
		acquireProfile, err := buildAcquireProfileParam(profileID, profileName, saveChanges)
		if err != nil {
			return err
		}
		acquireParams, err := buildAcquireParams(name, tags, acquireTimeout, telemetry, telemetryCdpExclude, startURL, BoolFlag{Set: cmd.Flags().Changed("start-replay"), Value: startReplay}, acquireProfile)
		if err != nil {
			return err
		}

		resp, err := (&poolSvc).Acquire(cmd.Context(), pool, acquireParams)
		if err != nil {
			return util.CleanedUpSdkError{Err: err}
		}
		if resp == nil {
			if output == "json" {
				fmt.Println("null")
				return nil
			}
			pterm.Error.Println("Acquire request timed out (no browser available). Retry to continue waiting.")
			return nil
		}
		if splitRequested {
			label := kernelPaneLabel(resp.SessionID, "", "")
			_, newPaneID, serr := openTerminalSplit(cmd.Context(), splitTerm, *splitPane, splitDir, splitRatio, label, buildSplitAttachArgv(cmd, resp.SessionID))
			if serr != nil {
				if newPaneID == "" {
					cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					relErr := (&poolSvc).Release(cleanCtx, pool, kernel.BrowserPoolReleaseParams{SessionID: resp.SessionID})
					cancel()
					if relErr != nil {
						return fmt.Errorf("%w (also failed to release pooled browser %s back to %s: %v)", serr, resp.SessionID, pool, relErr)
					}
					return fmt.Errorf("%w (released pooled browser %s back to %s)", serr, resp.SessionID, pool)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: split pane %s opened, but sizing failed: %v (browser session %s is running)\n", newPaneID, serr, resp.SessionID)
			}
		}
		if output == "json" {
			return util.PrintPrettyJSON(resp)
		}
		printBrowserPoolAcquireResult(resp)
		return nil
	}

	// Handle interactive viewport selection
	if viewportInteractive {
		if viewport != "" && interactive.IsInteractive() {
			pterm.Warning.Println("Both --viewport and --viewport-interactive specified; using interactive mode")
		}
		presets := getAvailableViewports()
		if platformOS == string(kernel.BrowserOsMacos) {
			presets = strings.Split(macOSViewportSizes, ", ")
		}
		selectedViewport, err := interactive.Select(
			"viewport selection",
			fmt.Sprintf("pass --viewport instead of --viewport-interactive (e.g. --viewport %s)", presets[0]),
			"Select a viewport size:",
			presets,
		)
		if err != nil {
			return err
		}
		viewport = selectedViewport
	}

	in := BrowsersCreateInput{
		TimeoutSeconds:       timeout,
		StandbyIdleTimeout:   standbyIdleTimeout,
		Stealth:              BoolFlag{Set: cmd.Flags().Changed("stealth"), Value: stealthVal},
		CaptchaSolver:        readBoolFlag(cmd.Flags(), "captcha-solver"),
		ChallengeHandling:    readBoolFlag(cmd.Flags(), "challenge-handling"),
		Headless:             BoolFlag{Set: cmd.Flags().Changed("headless"), Value: headlessVal},
		GPU:                  BoolFlag{Set: cmd.Flags().Changed("gpu"), Value: gpuVal},
		Memory:               memory,
		VideoMemory:          videoMemory,
		FingerprintOS:        fingerprintOS,
		PlatformOS:           platformOS,
		InvocationID:         invocationID,
		Kiosk:                BoolFlag{Set: cmd.Flags().Changed("kiosk"), Value: kioskVal},
		ProfileID:            profileID,
		ProfileName:          profileName,
		ProfileSaveChanges:   BoolFlag{Set: cmd.Flags().Changed("save-changes"), Value: saveChanges},
		ProxyID:              proxyID,
		ProxyName:            proxyName,
		ProxyMode:            proxyMode,
		Region:               region,
		PrivateHosts:         privateHosts,
		AllowedHosts:         allowedHosts,
		AllowedHostsProvided: cmd.Flags().Changed("allowed-host"),
		ProxyRoutes:          proxyRoutes,
		DownloadMbps:         downloadMbps,
		UploadMbps:           uploadMbps,
		StartURL:             startURL,
		StartReplay:          BoolFlag{Set: cmd.Flags().Changed("start-replay"), Value: startReplay},
		Timezone:             timezone,
		Locale:               locale,
		Extensions:           extensions,
		Vaults:               vaults,
		Viewport:             viewport,
		Telemetry:            telemetry,
		TelemetryCdpExclude:  telemetryCdpExclude,
		TelemetryExport:      telemetryExport,
		TelemetryStorage:     telemetryStorage,
		ChromePolicy:         chromePolicy,
		ChromePolicyFile:     chromePolicyFile,
		Name:                 name,
		Tags:                 tags,
		Output:               output,
	}

	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	if !splitRequested {
		return b.Create(cmd.Context(), in)
	}
	in.OnCreated = func(sessionID string) (bool, error) {
		label := kernelPaneLabel(sessionID, in.Name, in.StartURL)
		_, newPaneID, serr := openTerminalSplit(cmd.Context(), splitTerm, *splitPane, splitDir, splitRatio, label, buildSplitAttachArgv(cmd, sessionID))
		if serr != nil {
			return newPaneID == "", serr
		}
		return false, nil
	}
	return b.Create(cmd.Context(), in)
}

func buildSplitAttachArgv(cmd *cobra.Command, sessionID string) []string {
	exe, _ := os.Executable()
	if exe == "" {
		exe = os.Args[0]
	}
	proj, _ := cmd.Flags().GetString("project")
	return buildAttachResumeArgv(exe, sessionID, browsersAttachInput{
		Project: resolveProjectSelection(proj),
	})
}

func runBrowsersDelete(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)

	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	// Iterate all provided identifiers
	for _, identifier := range args {
		if err := b.Delete(cmd.Context(), BrowsersDeleteInput{Identifier: identifier}); err != nil {
			return err
		}
	}
	return nil
}

func runBrowsersView(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")

	identifier := args[0]

	in := BrowsersViewInput{Identifier: identifier, Output: output}
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	return b.View(cmd.Context(), in)
}

func runBrowsersLiveViewCreate(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")
	scope, _ := cmd.Flags().GetString("scope")
	ttlSeconds, _ := cmd.Flags().GetInt64("ttl-seconds")

	svc := client.Browsers.LiveView
	b := BrowsersCmd{liveView: &svc}
	return b.LiveViewCreate(cmd.Context(), BrowsersLiveViewCreateInput{
		Identifier:    args[0],
		Scope:         scope,
		TtlSeconds:    ttlSeconds,
		TtlSecondsSet: cmd.Flags().Changed("ttl-seconds"),
		Output:        output,
	})
}

func runBrowsersGet(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	out, _ := cmd.Flags().GetString("output")
	includeCost, _ := cmd.Flags().GetBool("include-cost")
	includeDeleted, _ := cmd.Flags().GetBool("include-deleted")

	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	return b.Get(cmd.Context(), BrowsersGetInput{
		Identifier:     args[0],
		IncludeCost:    includeCost,
		IncludeDeleted: includeDeleted,
		Output:         out,
	})
}

func runBrowsersSaveProfile(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")

	svc := client.Browsers
	return (BrowsersCmd{browsers: &svc}).SaveProfile(cmd.Context(), BrowsersSaveProfileInput{
		Identifier:  args[0],
		ProfileID:   profileID,
		ProfileName: profileName,
		Output:      output,
	})
}

func runBrowsersUpdate(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	out, _ := cmd.Flags().GetString("output")
	proxyID, _ := cmd.Flags().GetString("proxy-id")
	proxyName, _ := cmd.Flags().GetString("proxy-name")
	proxyMode, _ := cmd.Flags().GetString("proxy-mode")
	clearProxy, _ := cmd.Flags().GetBool("clear-proxy")
	disableDefaultProxy, _ := cmd.Flags().GetBool("disable-default-proxy")
	profileID, _ := cmd.Flags().GetString("profile-id")
	profileName, _ := cmd.Flags().GetString("profile-name")
	saveChanges, _ := cmd.Flags().GetBool("save-changes")
	viewport, _ := cmd.Flags().GetString("viewport")
	force, _ := cmd.Flags().GetBool("force")
	telemetry, _ := cmd.Flags().GetString("telemetry")
	telemetryCdpExclude, _ := cmd.Flags().GetString("telemetry-cdp-exclude")
	name, _ := cmd.Flags().GetString("name")
	clearName, _ := cmd.Flags().GetBool("clear-name")
	tags, tagsProvided := tagsFromFlag(cmd, "tag")
	clearTags, _ := cmd.Flags().GetBool("clear-tags")
	startURL, _ := cmd.Flags().GetString("start-url")
	timezone, _ := cmd.Flags().GetString("timezone")
	clearTimezone, _ := cmd.Flags().GetBool("clear-timezone")
	locale, _ := cmd.Flags().GetString("locale")
	clearLocale, _ := cmd.Flags().GetBool("clear-locale")
	allowedHosts, _ := cmd.Flags().GetStringSlice("allowed-host")
	clearAllowedHosts, _ := cmd.Flags().GetBool("clear-allowed-hosts")
	expectedAllowlistRevision, _ := cmd.Flags().GetString("expected-allowlist-revision")
	mutationID, _ := cmd.Flags().GetString("mutation-id")

	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	return b.Update(cmd.Context(), BrowsersUpdateInput{
		Identifier:                args[0],
		ProxyID:                   proxyID,
		ProxyName:                 proxyName,
		ProxyMode:                 proxyMode,
		ClearProxy:                clearProxy,
		DisableDefaultProxy:       BoolFlag{Set: cmd.Flags().Changed("disable-default-proxy"), Value: disableDefaultProxy},
		CaptchaSolver:             readBoolFlag(cmd.Flags(), "captcha-solver"),
		ChallengeHandling:         readBoolFlag(cmd.Flags(), "challenge-handling"),
		ProfileID:                 profileID,
		ProfileName:               profileName,
		ProfileSaveChanges:        BoolFlag{Set: cmd.Flags().Changed("save-changes"), Value: saveChanges},
		Viewport:                  viewport,
		Force:                     force,
		Telemetry:                 telemetry,
		TelemetryCdpExclude:       telemetryCdpExclude,
		Name:                      name,
		SetName:                   cmd.Flags().Changed("name"),
		ClearName:                 clearName,
		Tags:                      tags,
		TagsProvided:              tagsProvided,
		ClearTags:                 clearTags,
		StartURL:                  startURL,
		Timezone:                  timezone,
		SetTimezone:               cmd.Flags().Changed("timezone"),
		ClearTimezone:             clearTimezone,
		Locale:                    locale,
		SetLocale:                 cmd.Flags().Changed("locale"),
		ClearLocale:               clearLocale,
		AllowedHosts:              allowedHosts,
		AllowedHostsProvided:      cmd.Flags().Changed("allowed-host"),
		ClearAllowedHosts:         clearAllowedHosts,
		ExpectedAllowlistRevision: expectedAllowlistRevision,
		MutationID:                mutationID,
		DownloadMbps:              readInt64Flag(cmd.Flags(), "bandwidth-download-mbps"),
		UploadMbps:                readInt64Flag(cmd.Flags(), "bandwidth-upload-mbps"),
		StandbyIdleTimeout:        readInt64Flag(cmd.Flags(), standbyIdleTimeoutFlag),
		Output:                    out,
	})
}

func runBrowsersLogsStream(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	followVal, _ := cmd.Flags().GetBool("follow")
	source, _ := cmd.Flags().GetString("source")
	path, _ := cmd.Flags().GetString("path")
	supervisor, _ := cmd.Flags().GetString("supervisor-process")
	b := BrowsersCmd{browsers: &svc, logs: &svc.Logs}
	return b.LogsStream(cmd.Context(), BrowsersLogsStreamInput{
		Identifier:        args[0],
		Source:            source,
		Follow:            BoolFlag{Set: cmd.Flags().Changed("follow"), Value: followVal},
		Path:              path,
		SupervisorProcess: supervisor,
	})
}

func runBrowsersReplaysList(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, replays: &svc.Replays}
	return b.ReplaysList(cmd.Context(), BrowsersReplaysListInput{Identifier: args[0], Output: output})
}

func runBrowsersReplaysStart(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	fr, _ := cmd.Flags().GetInt("framerate")
	md, _ := cmd.Flags().GetInt("max-duration")
	recordAudio, _ := cmd.Flags().GetBool("record-audio")
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, replays: &svc.Replays}
	return b.ReplaysStart(cmd.Context(), BrowsersReplaysStartInput{Identifier: args[0], Framerate: fr, MaxDurationSeconds: md, RecordAudio: recordAudio, Output: output})
}

func runBrowsersReplaysStop(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc, replays: &svc.Replays}
	return b.ReplaysStop(cmd.Context(), BrowsersReplaysStopInput{Identifier: args[0], ReplayID: args[1]})
}

func runBrowsersReplaysDownload(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	out, _ := cmd.Flags().GetString("output-file")
	b := BrowsersCmd{browsers: &svc, replays: &svc.Replays}
	return b.ReplaysDownload(cmd.Context(), BrowsersReplaysDownloadInput{Identifier: args[0], ReplayID: args[1], Output: out})
}

func runBrowsersProcessExec(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	command, _ := cmd.Flags().GetString("command")
	argv, _ := cmd.Flags().GetStringSlice("args")
	cwd, _ := cmd.Flags().GetString("cwd")
	timeout, _ := cmd.Flags().GetInt("timeout")
	asUser, _ := cmd.Flags().GetString("as-user")
	asRoot, _ := cmd.Flags().GetBool("as-root")
	env, _ := cmd.Flags().GetStringArray("env")
	if command == "" && len(args) > 1 {
		// Treat trailing args after identifier as a shell command
		shellCmd := strings.Join(args[1:], " ")
		command = "/bin/bash"
		argv = []string{"-c", shellCmd}
	}
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessExec(cmd.Context(), BrowsersProcessExecInput{Identifier: args[0], Command: command, Args: argv, Cwd: cwd, Timeout: timeout, AsUser: asUser, AsRoot: BoolFlag{Set: cmd.Flags().Changed("as-root"), Value: asRoot}, Env: env, Output: output})
}

func runBrowsersProcessSpawn(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	command, _ := cmd.Flags().GetString("command")
	argv, _ := cmd.Flags().GetStringSlice("args")
	cwd, _ := cmd.Flags().GetString("cwd")
	timeout, _ := cmd.Flags().GetInt("timeout")
	asUser, _ := cmd.Flags().GetString("as-user")
	asRoot, _ := cmd.Flags().GetBool("as-root")
	allocateTTY, _ := cmd.Flags().GetBool("allocate-tty")
	cols, _ := cmd.Flags().GetInt64("cols")
	rows, _ := cmd.Flags().GetInt64("rows")
	env, _ := cmd.Flags().GetStringArray("env")
	if command == "" && len(args) > 1 {
		shellCmd := strings.Join(args[1:], " ")
		command = "/bin/bash"
		argv = []string{"-c", shellCmd}
	}
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessSpawn(cmd.Context(), BrowsersProcessSpawnInput{
		Identifier:  args[0],
		Command:     command,
		Args:        argv,
		Cwd:         cwd,
		Timeout:     timeout,
		AsUser:      asUser,
		AsRoot:      BoolFlag{Set: cmd.Flags().Changed("as-root"), Value: asRoot},
		AllocateTTY: BoolFlag{Set: cmd.Flags().Changed("allocate-tty"), Value: allocateTTY},
		Cols:        cols,
		Rows:        rows,
		Env:         env,
		Output:      output,
	})
}

func runBrowsersProcessKill(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	signal, _ := cmd.Flags().GetString("signal")
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessKill(cmd.Context(), BrowsersProcessKillInput{Identifier: args[0], ProcessID: args[1], Signal: signal})
}

func runBrowsersProcessStatus(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessStatus(cmd.Context(), BrowsersProcessStatusInput{Identifier: args[0], ProcessID: args[1]})
}

func runBrowsersProcessStdin(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	data, _ := cmd.Flags().GetString("data-b64")
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessStdin(cmd.Context(), BrowsersProcessStdinInput{Identifier: args[0], ProcessID: args[1], DataB64: data})
}

func runBrowsersProcessStdoutStream(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessStdoutStream(cmd.Context(), BrowsersProcessStdoutStreamInput{Identifier: args[0], ProcessID: args[1]})
}

func runBrowsersProcessResize(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	cols, _ := cmd.Flags().GetInt64("cols")
	rows, _ := cmd.Flags().GetInt64("rows")
	b := BrowsersCmd{browsers: &svc, process: &svc.Process}
	return b.ProcessResize(cmd.Context(), BrowsersProcessResizeInput{Identifier: args[0], ProcessID: args[1], Cols: cols, Rows: rows})
}

func runBrowsersFSWatchStart(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	recursive, _ := cmd.Flags().GetBool("recursive")
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, fsWatch: &svc.Fs.Watch}
	return b.FSWatchStart(cmd.Context(), BrowsersFSWatchStartInput{
		Identifier: args[0],
		Path:       path,
		Recursive:  BoolFlag{Set: cmd.Flags().Changed("recursive"), Value: recursive},
		Output:     output,
	})
}

func runBrowsersFSWatchStop(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc, fsWatch: &svc.Fs.Watch}
	return b.FSWatchStop(cmd.Context(), BrowsersFSWatchStopInput{Identifier: args[0], WatchID: args[1]})
}

func runBrowsersFSWatchEvents(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc, fsWatch: &svc.Fs.Watch}
	return b.FSWatchEvents(cmd.Context(), BrowsersFSWatchEventsInput{Identifier: args[0], WatchID: args[1]})
}

func runBrowsersRepl(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers

	reset, _ := cmd.Flags().GetBool("reset")

	var code string
	if len(args) >= 2 {
		code = strings.Join(args[1:], " ")
	} else if stat, _ := os.Stdin.Stat(); (stat.Mode() & os.ModeCharDevice) == 0 {
		// Read code from stdin
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			pterm.Error.Printf("failed to read stdin: %v\n", err)
			return nil
		}
		code = string(data)
	} else if !reset {
		pterm.Error.Println("no code provided. Provide code as an argument, pipe it via stdin, or pass --reset")
		return nil
	}

	timeoutSec, _ := cmd.Flags().GetInt64("timeout-sec")
	imageDir, _ := cmd.Flags().GetString("image-dir")
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc}
	return b.Repl(cmd.Context(), BrowsersReplInput{
		Identifier: args[0],
		Code:       strings.TrimSpace(code),
		Reset:      reset,
		TimeoutSec: timeoutSec,
		ImageDir:   imageDir,
		Output:     output,
	})
}

func runBrowsersFSNewDirectory(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	mode, _ := cmd.Flags().GetString("mode")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSNewDirectory(cmd.Context(), BrowsersFSNewDirInput{Identifier: args[0], Path: path, Mode: mode})
}

func runBrowsersFSDeleteDirectory(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSDeleteDirectory(cmd.Context(), BrowsersFSDeleteDirInput{Identifier: args[0], Path: path})
}

func runBrowsersFSDeleteFile(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSDeleteFile(cmd.Context(), BrowsersFSDeleteFileInput{Identifier: args[0], Path: path})
}

func runBrowsersFSDownloadDirZip(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	out, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSDownloadDirZip(cmd.Context(), BrowsersFSDownloadDirZipInput{Identifier: args[0], Path: path, Output: out})
}

func runBrowsersFSFileInfo(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSFileInfo(cmd.Context(), BrowsersFSFileInfoInput{Identifier: args[0], Path: path, Output: output})
}

func runBrowsersFSListFiles(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	output, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSListFiles(cmd.Context(), BrowsersFSListFilesInput{Identifier: args[0], Path: path, Output: output})
}

func runBrowsersFSMove(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	src, _ := cmd.Flags().GetString("src")
	dest, _ := cmd.Flags().GetString("dest")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSMove(cmd.Context(), BrowsersFSMoveInput{Identifier: args[0], SrcPath: src, DestPath: dest})
}

func runBrowsersFSReadFile(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	out, _ := cmd.Flags().GetString("output")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSReadFile(cmd.Context(), BrowsersFSReadFileInput{Identifier: args[0], Path: path, Output: out})
}

func runBrowsersFSSetPermissions(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	mode, _ := cmd.Flags().GetString("mode")
	owner, _ := cmd.Flags().GetString("owner")
	group, _ := cmd.Flags().GetString("group")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSSetPermissions(cmd.Context(), BrowsersFSSetPermsInput{Identifier: args[0], Path: path, Mode: mode, Owner: owner, Group: group})
}

func runBrowsersFSUpload(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	fileMaps, _ := cmd.Flags().GetStringSlice("file")
	destDir, _ := cmd.Flags().GetString("dest-dir")
	paths, _ := cmd.Flags().GetStringSlice("paths")
	var mappings []struct {
		Local string
		Dest  string
	}
	for _, m := range fileMaps {
		// format: local:remote
		parts := strings.SplitN(m, ":", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			pterm.Error.Printf("invalid --file mapping: %s\n", m)
			return nil
		}
		mappings = append(mappings, struct {
			Local string
			Dest  string
		}{Local: parts[0], Dest: parts[1]})
	}
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSUpload(cmd.Context(), BrowsersFSUploadInput{Identifier: args[0], Mappings: mappings, DestDir: destDir, Paths: paths})
}

func runBrowsersFSUploadZip(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	zipPath, _ := cmd.Flags().GetString("zip")
	destDir, _ := cmd.Flags().GetString("dest-dir")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSUploadZip(cmd.Context(), BrowsersFSUploadZipInput{Identifier: args[0], ZipPath: zipPath, DestDir: destDir})
}

func runBrowsersFSWriteFile(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	path, _ := cmd.Flags().GetString("path")
	mode, _ := cmd.Flags().GetString("mode")
	input, _ := cmd.Flags().GetString("source")
	b := BrowsersCmd{browsers: &svc, fs: &svc.Fs}
	return b.FSWriteFile(cmd.Context(), BrowsersFSWriteFileInput{Identifier: args[0], DestPath: path, Mode: mode, SourcePath: input})
}

func runBrowsersExtensionsUpload(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	b := BrowsersCmd{browsers: &svc}
	names, _ := cmd.Flags().GetStringArray("name")
	return b.ExtensionsUpload(cmd.Context(), BrowsersExtensionsUploadInput{Identifier: args[0], ExtensionPaths: args[1:], ExtensionNames: names})
}

func runBrowsersComputerClickMouse(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	x, _ := cmd.Flags().GetInt64("x")
	y, _ := cmd.Flags().GetInt64("y")
	numClicks, _ := cmd.Flags().GetInt64("num-clicks")
	button, _ := cmd.Flags().GetString("button")
	clickType, _ := cmd.Flags().GetString("click-type")
	holdKeys, _ := cmd.Flags().GetStringSlice("hold-key")
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerClickMouse(cmd.Context(), BrowsersComputerClickMouseInput{Identifier: args[0], X: x, Y: y, NumClicks: numClicks, Button: button, ClickType: clickType, HoldKeys: holdKeys})
}

func runBrowsersComputerMoveMouse(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	x, _ := cmd.Flags().GetInt64("x")
	y, _ := cmd.Flags().GetInt64("y")
	holdKeys, _ := cmd.Flags().GetStringSlice("hold-key")
	in := BrowsersComputerMoveMouseInput{Identifier: args[0], X: x, Y: y, HoldKeys: holdKeys}
	if cmd.Flags().Changed("smooth") {
		v, _ := cmd.Flags().GetBool("smooth")
		in.Smooth = &v
	}
	if cmd.Flags().Changed("duration-ms") {
		v, _ := cmd.Flags().GetInt64("duration-ms")
		in.DurationMs = &v
	}
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerMoveMouse(cmd.Context(), in)
}

func runBrowsersComputerScreenshot(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	x, _ := cmd.Flags().GetInt64("x")
	y, _ := cmd.Flags().GetInt64("y")
	w, _ := cmd.Flags().GetInt64("width")
	h, _ := cmd.Flags().GetInt64("height")
	to, _ := cmd.Flags().GetString("to")
	bx := cmd.Flags().Changed("x")
	by := cmd.Flags().Changed("y")
	bw := cmd.Flags().Changed("width")
	bh := cmd.Flags().Changed("height")
	useRegion := bx || by || bw || bh
	if useRegion {
		if !(bx && by && bw && bh) {
			pterm.Error.Println("if specifying region, you must provide --x, --y, --width, and --height")
			return nil
		}
		if w <= 0 || h <= 0 {
			pterm.Error.Println("--width and --height must be greater than zero")
			return nil
		}
	}
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerScreenshot(cmd.Context(), BrowsersComputerScreenshotInput{Identifier: args[0], X: x, Y: y, Width: w, Height: h, To: to, HasRegion: useRegion})
}

func runBrowsersComputerTypeText(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	text, _ := cmd.Flags().GetString("text")
	delay, _ := cmd.Flags().GetInt64("delay")
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerTypeText(cmd.Context(), BrowsersComputerTypeTextInput{Identifier: args[0], Text: text, Delay: delay})
}

func runBrowsersComputerPressKey(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	keys, _ := cmd.Flags().GetStringSlice("key")
	duration, _ := cmd.Flags().GetInt64("duration")
	holdKeys, _ := cmd.Flags().GetStringSlice("hold-key")
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerPressKey(cmd.Context(), BrowsersComputerPressKeyInput{Identifier: args[0], Keys: keys, Duration: duration, HoldKeys: holdKeys})
}

func runBrowsersComputerScroll(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	x, _ := cmd.Flags().GetInt64("x")
	y, _ := cmd.Flags().GetInt64("y")
	dx, _ := cmd.Flags().GetInt64("delta-x")
	dy, _ := cmd.Flags().GetInt64("delta-y")
	dxSet := cmd.Flags().Changed("delta-x")
	dySet := cmd.Flags().Changed("delta-y")
	holdKeys, _ := cmd.Flags().GetStringSlice("hold-key")
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerScroll(cmd.Context(), BrowsersComputerScrollInput{Identifier: args[0], X: x, Y: y, DeltaX: dx, DeltaXSet: dxSet, DeltaY: dy, DeltaYSet: dySet, HoldKeys: holdKeys})
}

func runBrowsersComputerDragMouse(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	points, _ := cmd.Flags().GetStringArray("point")
	delay, _ := cmd.Flags().GetInt64("delay")
	stepDelayMs, _ := cmd.Flags().GetInt64("step-delay-ms")
	stepsPerSegment, _ := cmd.Flags().GetInt64("steps-per-segment")
	button, _ := cmd.Flags().GetString("button")
	holdKeys, _ := cmd.Flags().GetStringSlice("hold-key")

	// Parse points of form x,y into [][]int64
	var path [][]int64
	for _, p := range points {
		parts := strings.SplitN(p, ",", 2)
		if len(parts) != 2 {
			pterm.Error.Printf("invalid --point value: %s (expected x,y)\n", p)
			return nil
		}
		x, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		if err != nil {
			pterm.Error.Printf("invalid x in --point %s: %v\n", p, err)
			return nil
		}
		y, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil {
			pterm.Error.Printf("invalid y in --point %s: %v\n", p, err)
			return nil
		}
		path = append(path, []int64{x, y})
	}

	in := BrowsersComputerDragMouseInput{Identifier: args[0], Path: path, Delay: delay, StepDelayMs: stepDelayMs, StepsPerSegment: stepsPerSegment, Button: button, HoldKeys: holdKeys}
	if cmd.Flags().Changed("smooth") {
		v, _ := cmd.Flags().GetBool("smooth")
		in.Smooth = &v
	}
	if cmd.Flags().Changed("duration-ms") {
		v, _ := cmd.Flags().GetInt64("duration-ms")
		in.DurationMs = &v
	}
	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerDragMouse(cmd.Context(), in)
}

func runBrowsersComputerSetCursor(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	hiddenStr, _ := cmd.Flags().GetString("hidden")

	var hidden bool
	switch strings.ToLower(hiddenStr) {
	case "true", "1", "yes":
		hidden = true
	case "false", "0", "no":
		hidden = false
	default:
		pterm.Error.Printf("Invalid value for --hidden: %s (expected true or false)\n", hiddenStr)
		return nil
	}

	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerSetCursor(cmd.Context(), BrowsersComputerSetCursorInput{Identifier: args[0], Hidden: hidden})
}

func runBrowsersComputerGetMousePosition(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	output, _ := cmd.Flags().GetString("output")

	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerGetMousePosition(cmd.Context(), BrowsersComputerGetMousePositionInput{Identifier: args[0], Output: output})
}

func runBrowsersComputerBatch(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	actionsJSON, _ := cmd.Flags().GetString("actions")

	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerBatch(cmd.Context(), BrowsersComputerBatchInput{Identifier: args[0], ActionsJSON: actionsJSON})
}

func runBrowsersComputerReadClipboard(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	output, _ := cmd.Flags().GetString("output")

	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerReadClipboard(cmd.Context(), BrowsersComputerReadClipboardInput{Identifier: args[0], Output: output})
}

func runBrowsersComputerWriteClipboard(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	text, _ := cmd.Flags().GetString("text")

	b := BrowsersCmd{browsers: &svc, computer: &svc.Computer}
	return b.ComputerWriteClipboard(cmd.Context(), BrowsersComputerWriteClipboardInput{Identifier: args[0], Text: text})
}

// Curl

type BrowsersCurlInput struct {
	Identifier       string
	URL              string
	Method           string
	Headers          []string
	Data             string
	DataFile         string
	MaxTime          time.Duration
	ResponseEncoding string
	OutputFile       string
	Head             bool
	Include          bool
	DumpHeader       string
	WriteOut         string
	Fail             bool
	Silent           bool
}

// silentExitError gives a nonzero exit status for a failure whose result has
// already been printed.
type silentExitError struct {
	err error
}

func (e silentExitError) Error() string { return e.err.Error() }
func (e silentExitError) Silent() bool  { return true }

type silentCurlError struct {
	err error
}

func (e silentCurlError) Error() string {
	return e.err.Error()
}

func (e silentCurlError) Unwrap() error {
	return e.err
}

func (e silentCurlError) Silent() bool {
	return true
}

func curlError(in BrowsersCurlInput, err error) error {
	if err == nil {
		return nil
	}
	if in.Silent {
		return silentCurlError{err: err}
	}
	return err
}

func parseCurlHeaders(raw []string) http.Header {
	if len(raw) == 0 {
		return nil
	}
	headers := make(http.Header)
	for _, h := range raw {
		k, v, ok := strings.Cut(h, ":")
		if !ok {
			continue
		}
		headers.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	return headers
}

func readCurlBody(in BrowsersCurlInput) (string, error) {
	if in.DataFile == "" {
		return in.Data, nil
	}

	data, err := os.ReadFile(in.DataFile)
	if err != nil {
		return "", fmt.Errorf("reading data file: %w", err)
	}
	return string(data), nil
}

func hasCurlHeader(headers http.Header, name string) bool {
	for key := range headers {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

type curlWriteOutStats struct {
	statusCode   int
	timeTotal    time.Duration
	sizeDownload int64
}

func expandCurlWriteOut(format string, stats curlWriteOutStats) string {
	replacer := strings.NewReplacer(
		`\\`, "\\",
		`\n`, "\n",
		`\r`, "\r",
		`\t`, "\t",
		`%%`, "%",
		"%{http_code}", fmt.Sprintf("%03d", stats.statusCode),
		"%{response_code}", fmt.Sprintf("%03d", stats.statusCode),
		"%{time_total}", fmt.Sprintf("%.6f", stats.timeTotal.Seconds()),
		"%{size_download}", fmt.Sprintf("%d", stats.sizeDownload),
	)
	return replacer.Replace(format)
}

func openCurlOutputFile(path string) (io.Writer, func() error, error) {
	if path == "" {
		return nil, nil, nil
	}
	if path == "-" {
		return os.Stdout, func() error { return nil }, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

func (b BrowsersCmd) Curl(ctx context.Context, in BrowsersCurlInput) error {
	body, err := readCurlBody(in)
	if err != nil {
		return curlError(in, err)
	}

	method := in.Method
	if method == "" {
		method = "GET"
		if body != "" {
			method = "POST"
		}
		if in.Head {
			method = "HEAD"
		}
	}
	include := in.Include || in.Head

	var resp *http.Response
	var start time.Time
	if in.ResponseEncoding != "" {
		start = time.Now()
		resp, err = b.encodedCurl(ctx, in, method, body)
		if err != nil {
			return curlError(in, err)
		}
	} else {
		client, req, err := b.rawCurlRequest(ctx, in, method, body)
		if err != nil {
			return curlError(in, err)
		}
		start = time.Now()
		resp, err = client.Do(req)
		if err != nil {
			return curlError(in, fmt.Errorf("request failed: %w", err))
		}
	}
	defer resp.Body.Close()

	var writer io.Writer = os.Stdout
	var outputFile *os.File
	if in.OutputFile != "" {
		f, err := os.Create(in.OutputFile)
		if err != nil {
			return curlError(in, fmt.Errorf("creating output file: %w", err))
		}
		outputFile = f
		defer outputFile.Close()
		writer = outputFile
	}

	if in.DumpHeader != "" {
		headerWriter, closeHeaderWriter, err := openCurlOutputFile(in.DumpHeader)
		if err != nil {
			return curlError(in, fmt.Errorf("creating dump header file: %w", err))
		}
		defer closeHeaderWriter()
		writeCurlResponseHeaders(headerWriter, resp)
	}

	if in.Fail && resp.StatusCode >= 400 {
		if in.WriteOut != "" {
			fmt.Fprint(os.Stdout, expandCurlWriteOut(in.WriteOut, curlWriteOutStats{
				statusCode: resp.StatusCode,
				timeTotal:  time.Since(start),
			}))
		}
		return curlError(in, fmt.Errorf("HTTP error: %s", resp.Status))
	}

	if include {
		writeCurlResponseHeaders(writer, resp)
	}

	var sizeDownload int64
	if !in.Head {
		sizeDownload, err = io.Copy(writer, resp.Body)
		if err != nil {
			if in.OutputFile != "" {
				return curlError(in, fmt.Errorf("writing output file: %w", err))
			}
			return curlError(in, err)
		}
	}

	if in.WriteOut != "" {
		fmt.Fprint(os.Stdout, expandCurlWriteOut(in.WriteOut, curlWriteOutStats{
			statusCode:   resp.StatusCode,
			timeTotal:    time.Since(start),
			sizeDownload: sizeDownload,
		}))
	}
	return nil
}

func (b BrowsersCmd) rawCurlRequest(ctx context.Context, in BrowsersCurlInput, method, body string) (*http.Client, *http.Request, error) {
	// Seed the SDK's browser route cache before constructing the raw curl client.
	if _, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{}); err != nil {
		return nil, nil, util.CleanedUpSdkError{Err: err}
	}
	client, err := b.browsers.HTTPClient(in.Identifier)
	if err != nil {
		return nil, nil, util.CleanedUpSdkError{Err: err}
	}
	if in.MaxTime > 0 {
		client.Timeout = in.MaxTime
	}

	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, in.URL, bodyReader)
	if err != nil {
		return nil, nil, fmt.Errorf("creating request: %w", err)
	}
	for key, values := range parseCurlHeaders(in.Headers) {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if body != "" && !hasCurlHeader(req.Header, "Content-Type") {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return client, req, nil
}

func (b BrowsersCmd) encodedCurl(ctx context.Context, in BrowsersCurlInput, method, body string) (*http.Response, error) {
	encoding := kernel.BrowserCurlParamsResponseEncoding(in.ResponseEncoding)
	switch encoding {
	case kernel.BrowserCurlParamsResponseEncodingUtf8, kernel.BrowserCurlParamsResponseEncodingBase64:
	default:
		return nil, fmt.Errorf("--response-encoding must be utf8 or base64")
	}
	params := kernel.BrowserCurlParams{
		URL:              in.URL,
		Method:           kernel.BrowserCurlParamsMethod(method),
		ResponseEncoding: encoding,
		Headers:          make(map[string]string),
	}
	if in.MaxTime != 0 {
		if in.MaxTime < time.Second || in.MaxTime > time.Minute {
			return nil, fmt.Errorf("--max-time must be between 1 and 60 seconds with --response-encoding")
		}
		params.TimeoutMs = kernel.Int(in.MaxTime.Milliseconds())
	}
	headers := parseCurlHeaders(in.Headers)
	for key, values := range headers {
		if len(values) != 1 {
			return nil, fmt.Errorf("--response-encoding only supports one value per request header")
		}
		params.Headers[key] = values[0]
	}
	if body != "" {
		params.Body = kernel.String(body)
		if !hasCurlHeader(headers, "Content-Type") {
			params.Headers["Content-Type"] = "application/x-www-form-urlencoded"
		}
	}

	res, err := b.browsers.Curl(ctx, in.Identifier, params, option.WithMaxRetries(0))
	if err != nil {
		return nil, util.CleanedUpSdkError{Err: err}
	}
	if res == nil || res.Status < 100 || res.Status > 999 {
		return nil, fmt.Errorf("invalid encoded browser response: missing target HTTP status")
	}
	// The API does not report the target's HTTP protocol version.
	status := strconv.FormatInt(res.Status, 10)
	if reason := http.StatusText(int(res.Status)); reason != "" {
		status += " " + reason
	}
	return &http.Response{
		Status:     status,
		StatusCode: int(res.Status),
		Header:     http.Header(res.Headers),
		Body:       io.NopCloser(strings.NewReader(res.Body)),
	}, nil
}

func writeCurlResponseHeaders(w io.Writer, resp *http.Response) {
	if resp.Proto != "" {
		fmt.Fprint(w, resp.Proto+" ")
	}
	fmt.Fprint(w, resp.Status+"\r\n")
	for key, vals := range resp.Header {
		for _, value := range vals {
			fmt.Fprintf(w, "%s: %s\r\n", key, value)
		}
	}
	fmt.Fprint(w, "\r\n")
}

func runBrowsersCurl(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers

	method, _ := cmd.Flags().GetString("request")
	headers, _ := cmd.Flags().GetStringArray("header")
	data, _ := cmd.Flags().GetString("data")
	dataFile, _ := cmd.Flags().GetString("data-file")
	maxTime, _ := cmd.Flags().GetFloat64("max-time")
	responseEncoding, _ := cmd.Flags().GetString("response-encoding")
	outputFile, _ := cmd.Flags().GetString("output")
	head, _ := cmd.Flags().GetBool("head")
	include, _ := cmd.Flags().GetBool("include")
	dumpHeader, _ := cmd.Flags().GetString("dump-header")
	writeOut, _ := cmd.Flags().GetString("write-out")
	fail, _ := cmd.Flags().GetBool("fail")
	silent, _ := cmd.Flags().GetBool("silent")

	b := BrowsersCmd{browsers: &svc}
	return b.Curl(cmd.Context(), BrowsersCurlInput{
		Identifier:       args[0],
		URL:              args[1],
		Method:           method,
		Headers:          headers,
		Data:             data,
		DataFile:         dataFile,
		MaxTime:          time.Duration(maxTime * float64(time.Second)),
		ResponseEncoding: responseEncoding,
		OutputFile:       outputFile,
		Head:             head,
		Include:          include,
		DumpHeader:       dumpHeader,
		WriteOut:         writeOut,
		Fail:             fail,
		Silent:           silent,
	})
}

func truncateURL(url string, maxLen int) string {
	if !table.IsStdoutTTY() {
		return url
	}
	if len(url) <= maxLen {
		return url
	}
	return url[:maxLen-3] + "..."
}
