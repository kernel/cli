package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/kernel/kernel-go-sdk/packages/param"
	"github.com/kernel/kernel-go-sdk/packages/ssestream"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

// BrowserTelemetryService defines the subset we use for browser telemetry streaming.
type BrowserTelemetryService interface {
	StreamStreaming(ctx context.Context, id string, query kernel.BrowserTelemetryStreamParams, opts ...option.RequestOption) (stream *ssestream.Stream[kernel.BrowserTelemetryStreamResponse])
	Events(ctx context.Context, id string, query kernel.BrowserTelemetryEventsParams, opts ...option.RequestOption) (res *pagination.OffsetPagination[kernel.BrowserTelemetryEventsResponse], err error)
	EventsAutoPaging(ctx context.Context, id string, query kernel.BrowserTelemetryEventsParams, opts ...option.RequestOption) *pagination.OffsetPaginationAutoPager[kernel.BrowserTelemetryEventsResponse]
}

type BrowsersTelemetryStreamInput struct {
	Identifier string
	Categories []string
	Types      []string
	Seq        int64
	Replay     string
	Output     string
}

type BrowsersTelemetryEventsInput struct {
	Identifier string
	Limit      int64
	Offset     int64
	Order      string
	Since      string
	Until      string
	Categories []string
	Types      []string
	All        bool
	Output     string
}

const telemetryCategoryFlagHelp = "Default categories: control, connection, system, and captcha. Use CATEGORY=false to turn one off (e.g. --telemetry=console,system=false)."

const networkTelemetryVaultHelp = "Network telemetry stays off on a browser linked to a vault with 1Password items, even if requested."

const pageCrashTelemetryHelp = `The page_crashed event reports a renderer crash while the browser itself stays
running. Capture it with --telemetry=page on the browser. In --output=json,
source.metadata includes target_id and target_type, plus cdp_session_id if a
CDP session is attached. Chrome may also report data.status (for example,
crashed, killed, or oom) and data.error_code. On Linux, the code is typically a
POSIX signal number, or 0 when Chrome has no specific code.`

const proxyErrorTelemetryHelp = `Use --types=proxy_error --output=json to see proxy-layer error codes, including
origin_stream_reset, when the browser captures network telemetry. Unrecognized
codes appear as unknown, with the original value in raw_code.`

const captchaTelemetryHelp = `Newer browsers report captcha outcomes with captcha_solve_result. Older
browsers may still emit the deprecated captcha_challenge_result event.`

// parseTelemetryCategories parses a comma-separated list of category overrides.
// A bare name enables the category. Omitted categories keep their defaults or
// existing values, depending on the endpoint.
func parseTelemetryCategories(s string) (kernel.BrowserTelemetryCategoriesConfigParam, error) {
	p := kernel.BrowserTelemetryCategoriesConfigParam{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, specified := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		enabled := true
		if specified {
			switch strings.TrimSpace(value) {
			case "true":
			case "false":
				enabled = false
			default:
				return p, fmt.Errorf("invalid telemetry setting %q: a category value must be true or false", part)
			}
		}
		category := kernel.BrowserTelemetryCategoryConfigParam{Enabled: kernel.Bool(enabled)}
		switch name {
		case "console":
			p.Console = category
		case "network":
			p.Network = category
		case "page":
			p.Page = category
		case "interaction":
			p.Interaction = category
		case "control":
			p.Control.Enabled = category.Enabled
		case "connection":
			p.Connection = category
		case "system":
			p.System = category
		case "screenshot":
			p.Screenshot = category
		case "platform":
			p.Platform = category
		case "captcha":
			p.Captcha = category
		default:
			return p, fmt.Errorf("unknown category %q: must be one of %s", name, strings.Join(settableCategories, ", "))
		}
	}
	return p, nil
}

// cdpCommandMethods are the browser-control commands the CDP proxy reports as
// cdp_command events, and so the values --telemetry-cdp-exclude accepts.
var cdpCommandMethods = []string{
	"Input.dispatchMouseEvent",
	"Input.dispatchKeyEvent",
	"Input.insertText",
	"Input.imeSetComposition",
	"Input.dispatchTouchEvent",
	"Input.dispatchDragEvent",
	"Input.cancelDragging",
	"Input.emulateTouchFromMouseEvent",
	"Input.synthesizePinchGesture",
	"Input.synthesizeScrollGesture",
	"Input.synthesizeTapGesture",
	"DOM.setFileInputFiles",
	"DOM.focus",
	"DOM.scrollIntoViewIfNeeded",
	"Page.bringToFront",
	"Page.captureScreenshot",
	"Page.captureSnapshot",
	"Page.handleJavaScriptDialog",
	"Page.navigate",
	"Page.navigateToHistoryEntry",
	"Page.reload",
	"Page.printToPDF",
	"Page.startScreencast",
	"Page.stopScreencast",
	"Page.stopLoading",
	"Page.close",
	"Page.setWebLifecycleState",
	"Target.activateTarget",
	"Target.closeTarget",
	"Target.createTarget",
	"Target.createBrowserContext",
	"Target.disposeBrowserContext",
	"Target.openDevTools",
	"Browser.cancelDownload",
	"Browser.close",
	"Browser.setWindowBounds",
	"Browser.setContentsSize",
	"Autofill.trigger",
}

// telemetryCdpExcludeNone is the --telemetry-cdp-exclude value that clears the
// exclusion list rather than naming methods to drop.
const telemetryCdpExcludeNone = "none"

// parseTelemetryCdpExcludedMethods parses a --telemetry-cdp-exclude value into the
// exclusion list carried by the control category. "none" resolves to an empty list,
// which tells the API to report every supported method again. Method names are
// matched case-insensitively and returned in their canonical CDP spelling.
func parseTelemetryCdpExcludedMethods(s string) ([]kernel.BrowserCdpCommandMethod, error) {
	methods := []kernel.BrowserCdpCommandMethod{}
	if strings.TrimSpace(s) == telemetryCdpExcludeNone {
		return methods, nil
	}
	for _, part := range strings.Split(s, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		i := slices.IndexFunc(cdpCommandMethods, func(m string) bool { return strings.EqualFold(m, name) })
		if i < 0 {
			return nil, fmt.Errorf("unknown CDP method %q: must be one of %s, or %q to clear the exclusion list", name, strings.Join(cdpCommandMethods, ", "), telemetryCdpExcludeNone)
		}
		methods = append(methods, kernel.BrowserCdpCommandMethod(cdpCommandMethods[i]))
	}
	return methods, nil
}

// resolveTelemetryFlag interprets the --telemetry and --telemetry-cdp-exclude flag
// values shared by every browser and browser-pool command: "all" enables the default
// set, "off" disables capture, and a comma-separated list overrides the named
// categories. Excluded CDP methods are merged into the control category independently
// of the selection, so they survive a later update that only names categories. It
// returns the resolved (enabled, browser) pair so each endpoint can assemble its own
// param type.
func resolveTelemetryFlag(s, cdpExclude string) (param.Opt[bool], kernel.BrowserTelemetryCategoriesConfigParam, error) {
	var enabled param.Opt[bool]
	var p kernel.BrowserTelemetryCategoriesConfigParam
	switch s {
	case "all":
		enabled = kernel.Opt(true)
	case "off":
		enabled = kernel.Opt(false)
	default:
		var err error
		if p, err = parseTelemetryCategories(s); err != nil {
			return enabled, p, err
		}
	}
	if cdpExclude == "" {
		return enabled, p, nil
	}
	// Exclusion is a control-telemetry setting, so it has no meaning in a request
	// that turns capture off. Error messages never lead with a flag token — the
	// error style title-cases the first word.
	if s == "off" {
		return enabled, p, fmt.Errorf("cannot combine --telemetry=off with --telemetry-cdp-exclude: excluding CDP methods only applies while control telemetry is captured")
	}
	methods, err := parseTelemetryCdpExcludedMethods(cdpExclude)
	if err != nil {
		return enabled, p, err
	}
	p.Control.Cdp.ExcludedMethods = methods
	return enabled, p, nil
}

// telemetryExportOff is the --telemetry-export-otlp value that turns export off
// rather than naming a destination.
const telemetryExportOff = "off"

// resolveTelemetryExportFlag interprets a --telemetry-export-otlp flag value:
// "off" disables OTLP export, and any other value selects a destination by ID or
// name. Setting a destination implies enabled=true server-side, so enabled is only
// sent for "off" (the API rejects enabled=false combined with a destination).
// It returns the resolved (enabled, id, name) triple so each endpoint can assemble
// its own param type.
func resolveTelemetryExportFlag(s string) (enabled param.Opt[bool], id, name string, err error) {
	val := strings.TrimSpace(s)
	if val == telemetryExportOff {
		return kernel.Opt(false), "", "", nil
	}
	if val == "" {
		return param.Opt[bool]{}, "", "", fmt.Errorf("empty --telemetry-export-otlp value: pass an OTLP destination ID or name, or %q to disable export", telemetryExportOff)
	}
	// Destination names cannot be shaped like an ID, so the same CUID shape test
	// the CLI uses for other ID-or-name references tells the two apart without a
	// lookup.
	if cuidRegex.MatchString(val) {
		return param.Opt[bool]{}, val, "", nil
	}
	return param.Opt[bool]{}, "", val, nil
}

// telemetryFlagEnablesCapture reports whether a --telemetry value turns capture on.
// A destination requires capture to be enabled, so the create paths use this to
// decide whether to imply it.
func telemetryFlagEnablesCapture(s string) bool {
	return s != "" && s != "off"
}

// validateTelemetryExportCombo checks an export destination against the --telemetry
// value in the same command. The API validates the request payload on its own — it
// does not consult the stored config — so a destination is rejected unless that
// same request also enables capture, whether via enabled=true or category settings.
//
// canImply is true on the create paths, where there is no stored selection to
// clobber and capture can safely be turned on for the user. On update and login it
// is false: enabling capture there would replace the connection's current category
// selection, so the user has to say what to capture.
//
// Error messages never lead with a flag token — the error style title-cases the
// first word and treats - and = as word boundaries inside it.
func validateTelemetryExportCombo(telemetry, id, name string, canImply bool) error {
	if id == "" && name == "" {
		return nil
	}
	if telemetry == "off" {
		return fmt.Errorf("cannot combine --telemetry=off with an export destination: export requires telemetry capture to be enabled")
	}
	if telemetry == "" && !canImply {
		return fmt.Errorf("setting an export destination also requires --telemetry in the same command: use --telemetry=all for the default set, or --telemetry=console,network to select categories")
	}
	return nil
}

// resolveTelemetryStorageFlag interprets a --telemetry-storage flag value: "on"
// persists captured telemetry to Kernel storage (the server default) and "off"
// leaves events only on the live stream and the OTLP export. Storage can only be
// turned off alongside an export destination in the same command, since the API
// validates the request payload on its own and the setting cannot be changed once
// a browser exists.
//
// canImply mirrors buildManagedAuthTelemetryParam: on update and login a
// connection stores the browser config as sent, so a storage setting on its own
// would drop the connection's category selection.
func resolveTelemetryStorageFlag(storage, telemetry, export string, canImply bool) (param.Opt[bool], error) {
	var enabled param.Opt[bool]
	switch strings.TrimSpace(storage) {
	case "":
		return enabled, nil
	case "on":
		enabled = kernel.Opt(true)
	case "off":
		enabled = kernel.Opt(false)
		if v := strings.TrimSpace(export); v == "" || v == telemetryExportOff {
			return enabled, fmt.Errorf("turning telemetry storage off requires an export destination in the same command: pass --telemetry-export-otlp=<destination ID or name> so captured events have somewhere to go")
		}
	default:
		return enabled, fmt.Errorf("invalid telemetry storage value %q: must be on or off", storage)
	}
	if telemetry == "" && !canImply {
		return enabled, fmt.Errorf("setting --telemetry-storage also requires --telemetry in the same command: the connection stores its browser config as sent, so a storage setting on its own would drop its category selection")
	}
	return enabled, nil
}

// buildNewTelemetryParam converts --telemetry, --telemetry-cdp-exclude and
// --telemetry-export-otlp flag values to the create API param.
func buildNewTelemetryParam(s, cdpExclude, export string) (kernel.BrowserNewParamsTelemetry, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	p := kernel.BrowserNewParamsTelemetry{Enabled: enabled, Browser: browser}
	if err != nil || export == "" {
		return p, err
	}
	exEnabled, id, name, err := resolveTelemetryExportFlag(export)
	if err != nil {
		return p, err
	}
	if err := validateTelemetryExportCombo(s, id, name, true); err != nil {
		return p, err
	}
	// A destination needs capture on. Nothing exists yet to clobber on create, so
	// imply the default set rather than making the user repeat --telemetry=all.
	if (id != "" || name != "") && !telemetryFlagEnablesCapture(s) {
		p.Enabled = kernel.Opt(true)
	}
	p.Export = kernel.BrowserNewParamsTelemetryExport{
		Otlp: kernel.BrowserNewParamsTelemetryExportOtlp{
			Enabled: exEnabled,
			Destination: kernel.BrowserNewParamsTelemetryExportOtlpDestination{
				ID:   optIfSet(id),
				Name: optIfSet(name),
			},
		},
	}
	return p, nil
}

// optIfSet wraps a non-empty string as a set param, leaving it omitted otherwise.
func optIfSet(s string) param.Opt[string] {
	if s == "" {
		return param.Opt[string]{}
	}
	return kernel.Opt(s)
}

// buildUpdateTelemetryParam converts --telemetry and --telemetry-cdp-exclude flag
// values to the update API param.
func buildUpdateTelemetryParam(s, cdpExclude string) (kernel.BrowserUpdateParamsTelemetry, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	return kernel.BrowserUpdateParamsTelemetry{Enabled: enabled, Browser: browser}, err
}

// buildManagedAuthTelemetryParam converts --telemetry, --telemetry-cdp-exclude and
// --telemetry-export-otlp flag values to the browser telemetry config carried by an
// auth connection's browser settings, shared by create, update, and login.
//
// canImply is true only on create, where there is no stored selection to clobber
// and capture can safely be turned on for the user so a destination works on its
// own. On update and login it is false: enabling capture there would replace the
// connection's current category selection rather than merge onto it.
func buildManagedAuthTelemetryParam(s, cdpExclude, export string, canImply bool) (kernel.ManagedAuthBrowserConfigTelemetryParam, error) {
	enabled, browser, err := resolveTelemetryFlag(s, cdpExclude)
	p := kernel.ManagedAuthBrowserConfigTelemetryParam{Enabled: enabled, Browser: browser}
	if err != nil {
		return p, err
	}
	// A connection stores the browser config as sent rather than resolving it, so a
	// request carrying only CDP exclusions would drop the connection's category
	// selection. On update and login the user has to restate what to capture; on
	// create there is nothing to lose.
	if cdpExclude != "" && s == "" && !canImply {
		return p, fmt.Errorf("setting --telemetry-cdp-exclude also requires --telemetry in the same command: the connection stores its browser config as sent, so exclusions on their own would drop its category selection")
	}
	if export == "" {
		return p, nil
	}
	exEnabled, id, name, err := resolveTelemetryExportFlag(export)
	if err != nil {
		return p, err
	}
	if err := validateTelemetryExportCombo(s, id, name, canImply); err != nil {
		return p, err
	}
	if canImply && (id != "" || name != "") && !telemetryFlagEnablesCapture(s) {
		p.Enabled = kernel.Opt(true)
	}
	p.Export = kernel.ManagedAuthBrowserConfigTelemetryExportParam{
		Otlp: kernel.ManagedAuthBrowserConfigTelemetryExportOtlpParam{
			Enabled: exEnabled,
			Destination: kernel.ManagedAuthBrowserConfigTelemetryExportOtlpDestinationParam{
				ID:   optIfSet(id),
				Name: optIfSet(name),
			},
		},
	}
	return p, nil
}

// formatManagedAuthTelemetry renders an auth connection's default browser telemetry
// config for the details table.
func formatManagedAuthTelemetry(cfg kernel.ManagedAuthBrowserConfigTelemetry) string {
	base := func() string {
		if on := telemetryEnabledCategories(kernel.BrowserTelemetryConfig{Browser: cfg.Browser}); len(on) > 0 {
			return strings.Join(on, ", ")
		}
		// The API preserves the create-browser config verbatim rather than resolving
		// it, so `{"enabled": true}` with no per-category settings means the default
		// set. Reporting that as "disabled" would invert the connection's state.
		if cfg.Enabled {
			return "enabled (default categories)"
		}
		return "disabled"
	}()
	if ex := formatCdpExcludedMethods(cfg.Browser.Control.Cdp.ExcludedMethods); ex != "" {
		base += " (excluding CDP methods: " + ex + ")"
	}
	if dest := managedAuthExportDestination(cfg.Export); dest != "" {
		return base + " (exporting to " + dest + ")"
	}
	return base
}

// managedAuthExportDestination returns the OTLP destination an auth connection's
// sessions export to, or "" when export is off or unset.
func managedAuthExportDestination(ex kernel.ManagedAuthBrowserConfigTelemetryExport) string {
	if !ex.Otlp.Enabled {
		return ""
	}
	if id := ex.Otlp.Destination.ID; id != "" {
		return id
	}
	return ex.Otlp.Destination.Name
}

// settableCategories are the categories accepted by --telemetry=<categories>.
// The monitor category is not settable: it is collector-health metadata that
// flows automatically whenever a CDP category is captured.
var settableCategories = []string{
	"console", "network", "page", "interaction",
	"control", "connection", "system", "screenshot", "platform", "captcha",
}

// streamFilterCategories are the categories accepted by `telemetry stream --categories`.
// This is the full set of categories an event may carry, including the auto-managed monitor.
var streamFilterCategories = append(append([]string{}, settableCategories...), "monitor")

// telemetryEnabledCategories returns the categories captured by a session's
// telemetry config, in display order.
func telemetryEnabledCategories(cfg kernel.BrowserTelemetryConfig) []string {
	b := cfg.Browser
	ordered := []struct {
		name string
		on   bool
	}{
		{"console", b.Console.Enabled},
		{"network", b.Network.Enabled},
		{"page", b.Page.Enabled},
		{"interaction", b.Interaction.Enabled},
		{"control", b.Control.Enabled},
		{"connection", b.Connection.Enabled},
		{"system", b.System.Enabled},
		{"screenshot", b.Screenshot.Enabled},
		{"platform", b.Platform.Enabled},
		{"captcha", b.Captcha.Enabled},
	}
	on := make([]string, 0, len(ordered))
	for _, c := range ordered {
		if c.on {
			on = append(on, c.name)
		}
	}
	return on
}

// printTelemetrySummary echoes the categories telemetry will capture, so the
// effect of an opt-in selection is obvious after create/update.
func printTelemetrySummary(cfg kernel.BrowserTelemetryConfig) {
	on := telemetryEnabledCategories(cfg)
	if len(on) == 0 {
		pterm.Info.Println("Telemetry: disabled")
		return
	}
	pterm.Info.Printf("Telemetry capturing: %s\n", strings.Join(on, ", "))
	if ex := formatCdpExcludedMethods(cfg.Browser.Control.Cdp.ExcludedMethods); ex != "" {
		pterm.Info.Printf("Telemetry excluding CDP methods: %s\n", ex)
	}
	if cfg.Export.Otlp.Enabled {
		// The response reports the resolved destination by ID even when the request
		// selected it by name.
		if dest := cfg.Export.Otlp.Destination; dest != "" {
			pterm.Info.Printf("Telemetry exporting over OTLP to: %s\n", dest)
		} else {
			pterm.Info.Println("Telemetry exporting over OTLP")
		}
	}
	// Storage defaults on and is omitted for browsers created before the setting
	// existed, so only call it out when the response reports it off.
	if cfg.Storage.JSON.Enabled.Valid() && !cfg.Storage.Enabled {
		pterm.Info.Println("Telemetry storage: off (events are only available on the live stream and through any configured export)")
	}
}

// formatCdpExcludedMethods renders the CDP methods left out of control
// telemetry's cdp_command stream, or "" when every supported method is reported.
func formatCdpExcludedMethods(methods []kernel.BrowserCdpCommandMethod) string {
	if len(methods) == 0 {
		return ""
	}
	names := make([]string, 0, len(methods))
	for _, m := range methods {
		names = append(names, string(m))
	}
	return strings.Join(names, ", ")
}

// shouldEmit applies client-side category/type filters to a telemetry event.
func shouldEmit(category, eventType string, categories, types []string) bool {
	if len(categories) > 0 && !slices.Contains(categories, category) {
		return false
	}
	if len(types) > 0 && !slices.Contains(types, eventType) {
		return false
	}
	return true
}

func (b BrowsersCmd) TelemetryStream(ctx context.Context, in BrowsersTelemetryStreamInput) error {
	if b.telemetry == nil {
		return fmt.Errorf("telemetry service not available")
	}
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Seq != -1 && in.Seq < 1 {
		return fmt.Errorf("invalid --seq value %d: must be >= 1 (resumes after sequence N; omit --seq to stream from now)", in.Seq)
	}
	for _, c := range in.Categories {
		if !slices.Contains(streamFilterCategories, c) {
			return fmt.Errorf("invalid --categories value %q: must be one of %s", c, strings.Join(streamFilterCategories, ", "))
		}
	}
	if in.Replay != "" && in.Replay != "all" {
		return fmt.Errorf("invalid --replay value %q: only \"all\" is supported (omit --replay to stream from now)", in.Replay)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	br, err := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	params := kernel.BrowserTelemetryStreamParams{}
	if in.Seq >= 0 {
		params.LastEventID = kernel.Opt(strconv.FormatInt(in.Seq, 10))
	}
	if in.Replay != "" {
		params.Replay = kernel.Opt(in.Replay)
	}
	// Filter types server-side so skipped events are never sent. The client-side
	// shouldEmit check below still applies, and is the only filter for categories.
	if len(in.Types) > 0 {
		params.Type = in.Types
	}
	stream := b.telemetry.StreamStreaming(ctx, br.SessionID, params)
	defer stream.Close()
	for stream.Next() {
		ev := stream.Current()
		cat := ev.Event.Category
		if !shouldEmit(cat, ev.Event.Type, in.Categories, in.Types) {
			continue
		}
		if in.Output == "json" {
			if err := util.PrintCompactJSONLine(ev); err != nil {
				return err
			}
			continue
		}
		ts := time.UnixMicro(ev.Event.Ts).Local().Format("2006-01-02 15:04:05")
		pterm.Printf("%s\t[%s]\t%s\n", ts, cat, ev.Event.Type)
	}
	if err := stream.Err(); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		return util.CleanedUpSdkError{Err: err}
	}
	return nil
}

func runBrowsersTelemetryStream(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	out, _ := cmd.Flags().GetString("output")
	categories, _ := cmd.Flags().GetStringSlice("categories")
	types, _ := cmd.Flags().GetStringSlice("types")
	seq, _ := cmd.Flags().GetInt64("seq")
	replay, _ := cmd.Flags().GetString("replay")
	b := BrowsersCmd{browsers: &svc, telemetry: &svc.Telemetry}
	return b.TelemetryStream(cmd.Context(), BrowsersTelemetryStreamInput{
		Identifier: args[0],
		Categories: categories,
		Types:      types,
		Seq:        seq,
		Replay:     replay,
		Output:     out,
	})
}

func (b BrowsersCmd) TelemetryEvents(ctx context.Context, in BrowsersTelemetryEventsInput) error {
	if b.telemetry == nil {
		return fmt.Errorf("telemetry service not available")
	}
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Limit != 0 && (in.Limit < 1 || in.Limit > 100) {
		return fmt.Errorf("invalid --limit value %d: must be between 1 and 100", in.Limit)
	}
	for _, c := range in.Categories {
		if !slices.Contains(streamFilterCategories, c) {
			return fmt.Errorf("invalid --categories value %q: must be one of %s", c, strings.Join(streamFilterCategories, ", "))
		}
	}
	if in.Order != "" && in.Order != "asc" && in.Order != "desc" {
		return fmt.Errorf("invalid --order value %q: must be asc or desc", in.Order)
	}
	// The endpoint rejects desc combined with a window start, since desc pages
	// backwards from --until (or the newest archived event) instead.
	if in.Order == "desc" && in.Since != "" {
		return fmt.Errorf("cannot combine --order desc with --since; use --until to bound the window instead")
	}

	// Resolve a name to a session ID. The events archive outlives the session, so
	// a 404 (ended or unknown session) is not fatal: fall back to the identifier
	// as-is, since its archive may still be readable. Surface any other error.
	sessionID := in.Identifier
	if br, gerr := b.browsers.Get(ctx, in.Identifier, kernel.BrowserGetParams{}); gerr == nil {
		sessionID = br.SessionID
	} else if !util.IsNotFound(gerr) {
		return util.CleanedUpSdkError{Err: gerr}
	}

	// Walk the whole window when --all is set; otherwise read a single page and
	// surface the X-Next-Offset cursor for manual --offset paging.
	fullScan := in.All

	params := kernel.BrowserTelemetryEventsParams{}
	if in.Limit > 0 {
		params.Limit = kernel.Opt(in.Limit)
	}
	if in.Order != "" {
		params.Order = kernel.Opt(in.Order)
	}
	if in.Offset > 0 && !fullScan {
		params.Offset = kernel.Opt(in.Offset)
	} else if in.Since != "" {
		// Offset is an opaque cursor that encodes the window start, so --since is
		// ignored once paging by offset; only send it for the first page. A full
		// scan ignores --offset entirely and walks the window from --since.
		params.Since = kernel.Opt(in.Since)
	}
	// --until still bounds the page even when paging by offset.
	if in.Until != "" {
		params.Until = kernel.Opt(in.Until)
	}
	// Send each category and type as a repeated query param. The SDK serializes a
	// []string field as a single comma-joined value, but the endpoint expects the
	// parameter repeated, so a comma-joined value matches nothing.
	opts := make([]option.RequestOption, 0, len(in.Categories)+len(in.Types)+1)
	for _, c := range in.Categories {
		opts = append(opts, option.WithQueryAdd("category", c))
	}
	for _, t := range in.Types {
		opts = append(opts, option.WithQueryAdd("type", t))
	}

	var items []kernel.BrowserTelemetryEventsResponse
	nextOffset := ""

	if fullScan {
		pager := b.telemetry.EventsAutoPaging(ctx, sessionID, params, opts...)
		for pager.Next() {
			items = append(items, pager.Current())
		}
		if err := pager.Err(); err != nil {
			return util.CleanedUpSdkError{Err: err}
		}
	} else {
		var raw *http.Response
		page, err := b.telemetry.Events(ctx, sessionID, params, append(opts, option.WithResponseInto(&raw))...)
		if err != nil {
			return util.CleanedUpSdkError{Err: err}
		}
		if page != nil {
			items = page.Items
		}
		// The API sets X-Has-More=true while more pages remain; X-Next-Offset is
		// the cursor to pass as --offset for the next page. Surface it (in JSON and
		// as the table hint) only when there is actually a next page.
		if raw != nil && strings.EqualFold(raw.Header.Get("X-Has-More"), "true") {
			nextOffset = raw.Header.Get("X-Next-Offset")
		}
	}

	if in.Output == "json" {
		events := make([]json.RawMessage, 0, len(items))
		for _, it := range items {
			r := it.RawJSON()
			if r == "" {
				r = "{}"
			}
			events = append(events, json.RawMessage(r))
		}
		payload := struct {
			Events     []json.RawMessage `json:"events"`
			NextOffset string            `json:"next_offset,omitempty"`
		}{Events: events, NextOffset: nextOffset}
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}

	if len(items) == 0 {
		pterm.Info.Println("No telemetry events found")
		// Filters apply within each page, so an empty filtered page can still be
		// followed by pages with matches.
		if nextOffset != "" {
			pterm.Info.Printf("More events available — re-run with --offset %s\n", nextOffset)
		}
		return nil
	}

	rows := pterm.TableData{{"Seq", "Time", "Category", "Type"}}
	for _, it := range items {
		ts := time.UnixMicro(it.Event.Ts).Local().Format("2006-01-02 15:04:05")
		rows = append(rows, []string{
			strconv.FormatInt(it.Seq, 10),
			ts,
			it.Event.Category,
			it.Event.Type,
		})
	}
	PrintTableNoPad(rows, true)
	if nextOffset != "" {
		pterm.Info.Printf("More events available — re-run with --offset %s\n", nextOffset)
	}
	return nil
}

func runBrowsersTelemetryEvents(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	svc := client.Browsers
	out, _ := cmd.Flags().GetString("output")
	limit, _ := cmd.Flags().GetInt64("limit")
	offset, _ := cmd.Flags().GetInt64("offset")
	order, _ := cmd.Flags().GetString("order")
	since, _ := cmd.Flags().GetString("since")
	until, _ := cmd.Flags().GetString("until")
	categories, _ := cmd.Flags().GetStringSlice("categories")
	types, _ := cmd.Flags().GetStringSlice("types")
	all, _ := cmd.Flags().GetBool("all")
	b := BrowsersCmd{browsers: &svc, telemetry: &svc.Telemetry}
	return b.TelemetryEvents(cmd.Context(), BrowsersTelemetryEventsInput{
		Identifier: args[0],
		Limit:      limit,
		Offset:     offset,
		Order:      order,
		Since:      since,
		Until:      until,
		Categories: categories,
		Types:      types,
		All:        all,
		Output:     out,
	})
}
