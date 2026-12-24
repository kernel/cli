package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/pterm/pterm"
)

type vaultFillResult struct {
	Type   string                 `json:"type"`
	Status string                 `json:"status"`
	Fields []vaultFillFieldResult `json:"fields"`
}

type vaultFillFieldResult struct {
	Index     *int   `json:"index"`
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
}

var vaultFillResultFields = vaultOutputFields{
	"type": nil, "status": nil,
	"fields": vaultFieldsOf("index status error_code"),
}

const vaultFillUncertain = "browser fields may have been written; fill never submits, so a retry is safe. retry only after checking the page, and never in an automatic loop. do not fall back to aliases."

var vaultFillErrorMessages = map[string]string{
	"invalid_request":      "check field names, formats, and browser parameters; follow the item's fill description, which says whether to omit fields",
	"invalid_selector":     "inspect the page and correct the selector",
	"duplicate_target":     "multiple bindings resolve to the same element; use distinct targets",
	"timeout":              "the fill deadline elapsed",
	"target_changed":       "the page or target changed; inspect the current page",
	"page_not_found":       "no open page matches page_url; use the exact current url",
	"ambiguous_page":       "more than one page matches; identify exactly one open page",
	"element_not_found":    "no editable target matches a selector; inspect the page and correct the binding",
	"ambiguous_selector":   "a selector matches multiple targets across frames; use a unique selector",
	"element_not_editable": "choose an editable input or select",
	"option_not_found":     "the select has no matching option value",
	"field_unavailable":    "a field has no usable stored value; inspect definitions and presence, and collect missing values",
	"conflict":             "the item or browser is not ready; inspect readiness, binding, and unresolved prior operations",
	"destination_denied":   "destination or browser vault binding is not authorized; check the bound browser and destination",
	"not_found":            "check the vault, item, browser identifiers, and project",
	"execution_failed":     "fill execution failed",
}

// vaultFillLookupError reports the item lookup status without response details; the fill was never sent.
func vaultFillLookupError(err error, operation string) error {
	var apiErr *kernel.Error
	if errors.As(err, &apiErr) {
		var body struct {
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(apiErr.RawJSON()), &body) == nil {
			if _, ok := vaultFillErrorMessages[body.Code]; ok {
				return fmt.Errorf("could not retrieve vault item: %s (http %d); %s was not invoked", body.Code, apiErr.StatusCode, operation)
			}
		}
		return fmt.Errorf("could not retrieve vault item (http %d); %s was not invoked", apiErr.StatusCode, operation)
	}
	return fmt.Errorf("could not retrieve vault item; %s was not invoked", operation)
}

// vaultOperationRequestError reports a failed operation request. rejected maps the HTTP
// statuses the API returns before the operation runs to their guidance; every other
// failure, including transport loss, gets the uncertain guidance.
func vaultOperationRequestError(err error, operation string, messages map[string]string, rejected map[int]string, uncertain string) error {
	var apiErr *kernel.Error
	if !errors.As(err, &apiErr) {
		// Do not wrap SDK/transport errors: they can contain request or response data,
		// and the root error handler extracts raw SDK error messages through Unwrap.
		return fmt.Errorf("%s result unavailable; %s", operation, uncertain)
	}
	guidance, ok := rejected[apiErr.StatusCode]
	if !ok {
		guidance = uncertain
	}
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(apiErr.RawJSON()), &body) == nil {
		if message, ok := messages[body.Code]; ok {
			return fmt.Errorf("%s failed: %s (http %d): %s; %s", operation, body.Code, apiErr.StatusCode, message, guidance)
		}
	}
	return fmt.Errorf("%s request failed (http %d); %s", operation, apiErr.StatusCode, guidance)
}

const vaultFillNotWritten = "no fields were written by this request; correct the cause and retry"

var vaultFillRejected = map[int]string{400: vaultFillNotWritten, 403: vaultFillNotWritten, 404: vaultFillNotWritten, 409: vaultFillNotWritten}

func (c VaultsCmd) fill(ctx context.Context, vault, key string, params *vaultFillParams, output string, provider string) error {
	request := kernel.FillVaultItemOperationRequestParam{
		BrowserID: params.BrowserID,
		Type:      kernel.FillVaultItemOperationRequestTypeFill,
	}
	if params.PageURL != "" {
		request.PageURL = kernel.Opt(params.PageURL)
	}
	if params.TimeoutMS != nil {
		request.TimeoutMs = kernel.Opt(int64(*params.TimeoutMS))
	}
	for _, field := range params.Fields {
		binding := kernel.VaultFillFieldParam{Field: field.Field, Selector: field.Selector}
		if field.Format != "" {
			binding.Format = kernel.VaultFillFieldFormat(field.Format)
		}
		request.Fields = append(request.Fields, binding)
	}
	response, err := c.vaults.Items.PerformOperation(ctx, key, kernel.VaultItemPerformOperationParams{IDOrName: vault, OfFill: &request}, vaultWriteRequestOptions()...)
	if err != nil {
		messages := vaultFillErrorMessages
		if provider == "kernel" {
			messages = make(map[string]string, len(vaultFillErrorMessages))
			for code, message := range vaultFillErrorMessages {
				messages[code] = message
			}
			messages["field_unavailable"] = "this KERNEL item does not store the requested field; payment-method-funded cards and payment requests have no billing fields, so enter billing details on the merchant page; single-use cards expose only cardholder and billing fields supplied at creation"
		}
		return vaultOperationRequestError(err, "fill", messages, vaultFillRejected, vaultFillUncertain)
	}
	if response == nil {
		return fmt.Errorf("empty fill result; %s", vaultFillUncertain)
	}
	result, err := parseVaultFillResult(json.RawMessage(response.RawJSON()), len(params.Fields))
	if err != nil {
		return err
	}
	if output == "json" {
		if err := printVaultJSON(result); err != nil {
			return err
		}
	} else {
		pterm.Printf("fill: %s\n", result.Status)
		if len(result.Fields) > 0 {
			rows := pterm.TableData{{"field index", "status", "error code"}}
			for _, field := range result.Fields {
				rows = append(rows, []string{strconv.Itoa(*field.Index), field.Status, field.ErrorCode})
			}
			PrintTableNoPad(rows, true)
		}
		switch {
		case result.Status != "completed":
			pterm.Println(vaultFillUncertain)
		case len(result.Fields) == 0:
			pterm.Println("the checkout received the payment credential; fill never submits payment. submit the checkout yourself.")
		default:
			pterm.Println("fields filled; this does not confirm website acceptance or form submission.")
		}
	}
	if result.Status != "completed" {
		return vaultOperationOutcomeError{operation: "fill", status: result.Status}
	}
	return nil
}

// The result has already been printed; retain a nonzero exit without diagnostics.
type vaultOperationOutcomeError struct{ operation, status string }

func (e vaultOperationOutcomeError) Error() string { return e.operation + " " + e.status }
func (e vaultOperationOutcomeError) Silent() bool  { return true }

func parseVaultFillResult(raw json.RawMessage, count int) (*vaultFillResult, error) {
	invalid := fmt.Errorf("invalid fill result; %s", vaultFillUncertain)
	safe, err := filterVaultJSON(raw, vaultFillResultFields)
	if err != nil {
		return nil, invalid
	}
	var result vaultFillResult
	if json.Unmarshal(safe, &result) != nil || result.Type != "fill" || len(result.Fields) != count {
		return nil, invalid
	}
	// If the whole result is lost, all bindings are unknown rather than
	// not_attempted after the first unknown. Still validate indexes and codes.
	allUnknown := result.Status == "unknown" && !slices.ContainsFunc(result.Fields, func(field vaultFillFieldResult) bool {
		return field.Status != "unknown"
	})
	status := "completed"
	if allUnknown {
		status = "unknown"
	}
	stopped := false
	for i, field := range result.Fields {
		if field.Index == nil || *field.Index != i {
			return nil, invalid
		}
		switch {
		case allUnknown:
		case stopped:
			if field.Status != "not_attempted" {
				return nil, invalid
			}
		default:
			switch field.Status {
			case "filled":
			case "failed", "unknown":
				status, stopped = field.Status, true
			default:
				return nil, invalid
			}
		}
		if field.ErrorCode != "" {
			if field.Status != "failed" && field.Status != "unknown" {
				return nil, invalid
			}
			switch field.ErrorCode {
			case "target_changed", "element_not_found", "ambiguous_selector", "element_not_editable", "option_not_found", "timeout", "execution_failed":
			default:
				return nil, invalid
			}
		}
	}
	// A fill without field bindings reports only an overall status.
	if count == 0 && (result.Status == "failed" || result.Status == "unknown") {
		status = result.Status
	}
	if result.Status != status {
		return nil, invalid
	}
	return &result, nil
}

const onePasswordFillUncertain = "the form may have been filled or submitted; 1pw_fill can submit the form, so never retry automatically. check the page first before retrying."

const onePasswordFillNotSubmitted = "nothing was submitted by this request; inspect the item, browser, and page_url. 1pw_fill can submit the form, so never retry automatically. check the page first before retrying."

// Only these statuses are returned before the extension is invoked.
var onePasswordFillRejected = map[int]string{
	400: onePasswordFillNotSubmitted, 403: onePasswordFillNotSubmitted, 404: onePasswordFillNotSubmitted,
	409: "nothing was submitted by this request; if several open pages have page_url, pass target_id. if several entries are approved and the page origin does not identify exactly one, pass entry_id from items get -o json. the 1Password extension decides whether the login matches and refuses pages that do not. 1pw_fill can submit the form, so never retry automatically. check the page first before retrying.",
}

var onePasswordFillResultFields = vaultFieldsOf("type status error_code")

func (c VaultsCmd) onePasswordFill(ctx context.Context, vault, key string, request *kernel.VaultItemPerformOperationParams, output string) error {
	params := *request
	params.IDOrName = vault
	response, err := c.vaults.Items.PerformOperation(ctx, key, params, vaultWriteRequestOptions()...)
	if err != nil {
		var apiErr *kernel.Error
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case 503:
				return fmt.Errorf("1pw_fill unavailable (http 503): %s", onePasswordUnavailable)
			case 409:
				var body struct {
					Code string `json:"code"`
				}
				if json.Unmarshal([]byte(apiErr.RawJSON()), &body) == nil && body.Code == "network_telemetry_enabled" {
					return fmt.Errorf("1pw_fill failed: network_telemetry_enabled (http 409): nothing was filled or submitted; turn off network capture with 'kernel browsers update %s --telemetry=network=false' before retrying", request.Of1pwFill.BrowserID)
				}
			}
		}
		return vaultOperationRequestError(err, "1pw_fill", vaultFillErrorMessages, onePasswordFillRejected, onePasswordFillUncertain)
	}
	if response == nil {
		return fmt.Errorf("empty 1pw_fill result; %s", onePasswordFillUncertain)
	}
	safe, err := filterVaultJSON(json.RawMessage(response.RawJSON()), onePasswordFillResultFields)
	if err != nil {
		return fmt.Errorf("invalid 1pw_fill result; %s", onePasswordFillUncertain)
	}
	var result struct {
		Type      string `json:"type"`
		Status    string `json:"status"`
		ErrorCode string `json:"error_code,omitempty"`
	}
	if json.Unmarshal(safe, &result) != nil || result.Type != "1pw_fill" {
		return fmt.Errorf("invalid 1pw_fill result; %s", onePasswordFillUncertain)
	}
	switch result.Status {
	case "fill_submitted", "fill_failed", "fill_unknown":
	default:
		return fmt.Errorf("invalid 1pw_fill result; %s", onePasswordFillUncertain)
	}
	if output == "json" {
		if err := printVaultJSON(result); err != nil {
			return err
		}
	} else {
		pterm.Printf("1Password fill: %s\n", result.Status)
		if result.ErrorCode != "" {
			pterm.Printf("error code: %s\n", result.ErrorCode)
		}
		switch result.Status {
		case "fill_submitted":
			pterm.Println("the extension filled and submitted the form; this does not confirm the website accepted the login. check the page.")
		case "fill_failed":
			pterm.Println("the extension reported a failure. 1pw_fill can submit the form, so never retry automatically. check the page first before retrying.")
		default:
			pterm.Println(onePasswordFillUncertain)
		}
	}
	if result.Status != "fill_submitted" {
		return vaultOperationOutcomeError{operation: "1pw_fill", status: result.Status}
	}
	return nil
}
