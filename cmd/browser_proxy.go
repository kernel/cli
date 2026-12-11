package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/packages/param"
)

const proxyModeHelp = "Egress mode: direct (no proxy) or auto (Kernel's default stealth proxy when challenge handling is enabled; direct otherwise). The deprecated spelling 'default' is accepted, but automatic mode is shown as 'auto'"

var proxyModes = []string{
	string(kernel.BrowserProxyModeDirect),
	string(kernel.BrowserProxyModeAuto),
	string(kernel.BrowserProxyModeDefault),
}

// proxySelection holds the mutually exclusive proxy flags shared by browser,
// pool, and auth-connection commands. The API accepts exactly one of id, name,
// or mode, so the CLI validates that before building the param.
type proxySelection struct {
	ID   string
	Name string
	Mode string
}

func validateChallengeHandlingFlags(stealth, challengeHandling, captchaSolver BoolFlag) error {
	if challengeHandling.Set && captchaSolver.Set && challengeHandling.Value != captchaSolver.Value {
		return fmt.Errorf("--challenge-handling and its deprecated alias --captcha-solver cannot have different values")
	}
	if stealth.Set && stealth.Value {
		if challengeHandling.Set && !challengeHandling.Value {
			return fmt.Errorf("--stealth=true cannot be combined with --challenge-handling=false")
		}
		if captchaSolver.Set && !captchaSolver.Value {
			return fmt.Errorf("--stealth=true cannot be combined with --captcha-solver=false; use --challenge-handling and --proxy-mode instead")
		}
	}
	return nil
}

const captchaSolverAliasHelp = "Deprecated alias for --challenge-handling; do not set them to different values"

func browserChallengeHandlingParam(enabled bool) kernel.BrowserChallengeHandlingParam {
	if enabled {
		return kernel.BrowserChallengeHandlingParam{Enabled: true}
	}
	// The SDK omits the zero-value object, but false is an explicit setting.
	return param.Override[kernel.BrowserChallengeHandlingParam](json.RawMessage(`{"enabled":false}`))
}

// Prefer the current response field; older sessions may report only the alias.
func reportedChallengeHandling(challenge kernel.BrowserChallengeHandling, captcha kernel.BrowserCaptchaSolver) (label string, enabled bool) {
	if challenge.JSON.Enabled.Valid() {
		return "Challenge Handling", challenge.Enabled
	}
	if captcha.JSON.Enabled.Valid() {
		return "CAPTCHA Solver", captcha.Enabled
	}
	return "", false
}

// browserCaptchaSolverParam uses an explicit JSON override because the SDK's
// optional object would otherwise treat {enabled:false} as its zero value and
// omit it, making --captcha-solver=false unable to disable an existing setting.
func browserCaptchaSolverParam(enabled bool) kernel.BrowserCaptchaSolverParam {
	raw := json.RawMessage(fmt.Sprintf(`{"enabled":%t}`, enabled))
	return param.Override[kernel.BrowserCaptchaSolverParam](raw)
}

// set reports whether any proxy flag was provided.
func (p proxySelection) set() bool {
	return p.ID != "" || p.Name != "" || p.Mode != ""
}

// buildProxyConfigParam converts the proxy flags to the API's proxy config.
// Callers should only use the result when set() is true: an empty config is
// rejected by the API rather than treated as "leave unchanged".
func buildProxyConfigParam(sel proxySelection) (kernel.BrowserProxyConfigParam, error) {
	p := kernel.BrowserProxyConfigParam{}

	provided := make([]string, 0, 3)
	if sel.ID != "" {
		provided = append(provided, "--proxy-id")
	}
	if sel.Name != "" {
		provided = append(provided, "--proxy-name")
	}
	if sel.Mode != "" {
		provided = append(provided, "--proxy-mode")
	}
	if len(provided) > 1 {
		return p, fmt.Errorf("must specify at most one of %s", strings.Join(provided, ", "))
	}

	switch {
	case sel.ID != "":
		p.ID = kernel.Opt(sel.ID)
	case sel.Name != "":
		p.Name = kernel.Opt(sel.Name)
	case sel.Mode != "":
		mode := strings.TrimSpace(strings.ToLower(sel.Mode))
		switch kernel.BrowserProxyMode(mode) {
		case kernel.BrowserProxyModeDirect, kernel.BrowserProxyModeAuto, kernel.BrowserProxyModeDefault:
			p.Mode = kernel.BrowserProxyMode(mode)
		default:
			return p, fmt.Errorf("unknown proxy mode %q: must be one of %s", sel.Mode, strings.Join(proxyModes, ", "))
		}
	}
	return p, nil
}

// formatBrowserProxy renders a session's resolved proxy configuration for a
// details table, or "" when the API reported none.
func formatBrowserProxy(p kernel.BrowserProxy) string {
	return formatProxyRef(p.ID, p.Name, p.Mode)
}

// formatBrowserProxyConfig renders a stored proxy configuration (such as an auth
// connection's browser default) for a details table, or "" when there is none.
func formatBrowserProxyConfig(p kernel.BrowserProxyConfig) string {
	return formatProxyRef(p.ID, p.Name, p.Mode)
}

// formatProxyRef shows a selected proxy by name (falling back to its ID), or the
// egress mode when no proxy is selected.
func formatProxyRef(id, name string, mode kernel.BrowserProxyMode) string {
	switch {
	case name != "" && id != "":
		return fmt.Sprintf("%s (%s)", name, id)
	case name != "":
		return name
	case id != "":
		return id
	case mode != "":
		return string(mode)
	default:
		return ""
	}
}
