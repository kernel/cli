package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/pterm/pterm"
)

type vaultJSON map[string]json.RawMessage
type vaultOutputFields map[string]vaultOutputFields

func vaultFieldsOf(names string) vaultOutputFields {
	fields := make(vaultOutputFields)
	for _, name := range strings.Fields(names) {
		fields[name] = nil
	}
	return fields
}

var vaultFields = vaultFieldsOf("id name created_at updated_at")
var vaultOperationFields = vaultFieldsOf("type description")
var vaultTotalFields = vaultFieldsOf("type display_text amount")
var onePasswordRequestEntryFields = vaultOutputFields{
	"id": nil, "type": nil, "reason": nil, "keywords": nil,
	"parameters": vaultFieldsOf("website"),
}
var onePasswordRequestFields = vaultOutputFields{"version": nil, "goal": nil, "entries": onePasswordRequestEntryFields}
var vaultMethodFields = vaultOutputFields{
	"id": nil, "provider": nil, "type": nil, "is_default": nil,
	"status": nil, "status_reason": nil, "expires_at": nil, "issuer_reference": nil, "valid_until": nil,
	"action":       vaultFieldsOf("name url"),
	"balance":      {"available": vaultFieldsOf("amount currency")},
	"display":      vaultFieldsOf("label brand last4"),
	"capabilities": {"single_use_card": vaultFieldsOf("eligible reasons")},
}
var vaultLinkUserInfoFields = vaultOutputFields{
	"id": nil, "email": nil, "name": nil, "first_name": nil, "last_name": nil, "phone": nil,
	"address":                        vaultFieldsOf("line1 line2 city state postal_code country"),
	"eligible_for_balance":           nil,
	"default_spend_request_currency": nil,
	"agent_wallet_spend_limits": {
		"per_transaction": vaultFieldsOf("limit"),
		"daily":           vaultFieldsOf("limit used remaining"),
		"thirty_day":      vaultFieldsOf("limit used remaining"),
	},
	"agent_wallet_step_up": vaultFieldsOf("status action_url"),
}
var vaultLinkShippingAddressFields = vaultOutputFields{
	"id": nil, "is_default": nil, "nickname": nil,
	"address": vaultFieldsOf("name line_1 line_2 locality dependent_locality administrative_area postal_code sorting_code country_code"),
}
var vaultItemFields = vaultOutputFields{
	"id": nil, "key": nil, "type": nil, "version": nil, "created_at": nil, "updated_at": nil, "expires_at": nil, "description": nil,
	"available_operations": vaultOperationFields,
	"available_expansions": vaultOperationFields,
	"action":               vaultFieldsOf("name url connect_url expires_at instructions"),
	"expanded": {
		"payment_methods":         vaultMethodFields,
		"link_user_info":          vaultLinkUserInfoFields,
		"link_shipping_addresses": vaultLinkShippingAddressFields,
	},
	"spec": {
		"provider": nil, "wallet": nil, "card_mode": nil, "user_id": nil, "payment_method_id": nil, "card_id": nil, "checkout_origin": nil,
		"amount": nil, "currency": nil, "merchant": nil, "merchant_name": nil, "merchant_url": nil, "merchant_country": nil, "merchant_category": nil, "merchant_category_code": nil,
		"subtotal": nil, "shipping": nil, "tax": nil, "discount": nil,
		"context": nil, "expires_at": nil, "description": nil, "domain": nil, "account": nil, "connection_id": nil,
		"requests":        onePasswordRequestFields,
		"fields":          vaultFieldsOf("name label type required sensitive"),
		"provider_config": vaultFieldsOf("id name"),
		"authorization":   {"method": nil, "token_refresh": nil, "client": {"type": nil, "provider_config": vaultFieldsOf("id name")}},
		"single_use_card": vaultFieldsOf("reference"),
		"totals":          vaultTotalFields,
		"recurring":       vaultFieldsOf("interval interval_count"),
		"line_items": {
			"name": nil, "title": nil, "quantity": nil, "unit_amount": nil, "amount": nil, "description": nil,
			"brand": nil, "options": nil, "sku": nil, "url": nil, "image_url": nil, "product_url": nil, "totals": vaultTotalFields,
		},
	},
	"state": {
		"provider": nil, "status": nil, "status_reason": nil, "credential_type": nil, "user_id": nil, "domains": nil, "access_request_id": nil,
		"access_request": {
			"id": nil, "state": nil, "goal": nil, "createdAt": nil, "has_autofill_token": nil, "granted_count": nil,
			"request": onePasswordRequestFields, "entries": onePasswordRequestEntryFields,
			"resolved": vaultFieldsOf("reference entryId"),
		},
		"source":            nil,
		"funding_status":    nil,
		"payment_method_id": nil,
		"fields":            {"*": vaultFieldsOf("has_value type")},
		"masks":             vaultFieldsOf("brand last4 token_last4"),
		"aliases":           vaultFieldsOf("number cvc exp_month exp_year"),
		"preparation":       vaultFieldsOf("id status browser_id merchant_origin environment psp created_at expires_at approval_url"),
		"authorization":     vaultFieldsOf("id status psp merchant amount amount_cents currency created_at expires_at approval_url browser_id reason psp_error_code expected_cents actual_cents amount_authority amount_verified charged_amount_cents charged_currency charged_kind replay_attempted replay_status replay_delivered"),
	},
}
var vaultEventFields = vaultOutputFields{
	"id": nil, "name": nil, "created_at": nil, "browser_id": nil,
	"data": vaultFieldsOf("reason operation status authorization_id preparation_id vault_session_id request_kind outcome_reason provider_status provider_code provider_request_id provider_payment_status provider_error_type provider_error_code provider_decline_code provider_error_param provider_http_status provider_response_bytes provider_latency_ms payment_intent_id payment_method_id checkout_session_id replay_attempted replay_delivered charged_amount_cents charged_currency charged_kind expected_cents actual_cents currency actual_currency intent_status amount_verified psp_error_code"),
}

// Vault output is a display-safe projection, not raw provider JSON. Keep presence
// information while dropping unknown fields and opaque event data at every level.
func filterVaultJSON(raw json.RawMessage, fields vaultOutputFields) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty vault response")
	}
	if bytes.Equal(raw, []byte("null")) {
		return raw, nil
	}
	if raw[0] == '[' {
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for i, value := range values {
			filtered, err := filterVaultJSON(value, fields)
			if err != nil {
				return nil, err
			}
			values[i] = filtered
		}
		return json.Marshal(values)
	}
	if fields == nil {
		if raw[0] == '{' {
			return json.RawMessage("null"), nil
		}
		return raw, nil
	}
	var object vaultJSON
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("invalid vault response shape")
	}
	result := make(vaultJSON)
	for key, children := range fields {
		if key == "*" {
			for name, value := range object {
				filtered, err := filterVaultJSON(value, children)
				if err != nil {
					return nil, err
				}
				result[name] = filtered
			}
			continue
		}
		if value, ok := object[key]; ok {
			isNullActionURL := key == "action_url" && bytes.Equal(bytes.TrimSpace(value), []byte("null"))
			if (key == "url" || key == "connect_url" || key == "approval_url" || key == "action_url" || key == "merchant_url" || key == "merchant_origin" || key == "image_url" || key == "product_url" || key == "website") && !isNullActionURL {
				var address string
				if json.Unmarshal(value, &address) != nil {
					continue
				}
				var name string
				approval := key == "url" && json.Unmarshal(object["name"], &name) == nil && name == "1password_access_approval"
				if !vaultDisplayURL(address) && !(approval && onePasswordApprovalURL(address)) {
					continue
				}
			}
			filtered, err := filterVaultJSON(value, children)
			if err != nil {
				return nil, err
			}
			result[key] = filtered
		}
	}
	if _, item := fields["available_operations"]; item {
		var state struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(result["state"], &state) == nil && state.Status == "recovery_required" {
			var operations []vaultItemOperation
			if err := json.Unmarshal(result["available_operations"], &operations); err != nil {
				return nil, err
			}
			allowed := make([]vaultItemOperation, 0)
			for _, op := range operations {
				if op.Type == "restart_verification" {
					allowed = append(allowed, op)
				}
			}
			result["available_operations"], _ = json.Marshal(allowed)
			delete(result, "action")
			var stateFields vaultJSON
			if err := json.Unmarshal(result["state"], &stateFields); err != nil {
				return nil, err
			}
			for _, field := range []string{"authorization", "preparation"} {
				if len(stateFields[field]) == 0 || string(stateFields[field]) == "null" {
					continue
				}
				var detail vaultJSON
				if err := json.Unmarshal(stateFields[field], &detail); err != nil {
					return nil, err
				}
				delete(detail, "approval_url")
				stateFields[field], _ = json.Marshal(detail)
			}
			result["state"], _ = json.Marshal(stateFields)
		}
	}
	var itemType string
	if result["spec"] != nil && result["state"] != nil && json.Unmarshal(result["type"], &itemType) == nil && itemType == "credential" {
		if err := preservePublicCredentialValues(object, result); err != nil {
			return nil, err
		}
	}
	return json.Marshal(result)
}

func preservePublicCredentialValues(source, result vaultJSON) error {
	type definition struct {
		Name      string `json:"name"`
		Type      string `json:"type"`
		Sensitive *bool  `json:"sensitive"`
	}
	var spec struct {
		Provider string       `json:"provider"`
		Fields   []definition `json:"fields"`
	}
	var values struct {
		Fields map[string]struct {
			HasValue bool    `json:"has_value"`
			Value    *string `json:"value,omitempty"`
		} `json:"fields"`
	}
	if json.Unmarshal(source["spec"], &spec) != nil || json.Unmarshal(source["state"], &values) != nil || values.Fields == nil {
		return nil
	}
	// Managed auth state lists binding names and types only; values are never returned.
	if spec.Provider == "managed_auth" {
		return nil
	}
	definitions := make(map[string]definition, len(spec.Fields))
	for _, field := range spec.Fields {
		definitions[field.Name] = field
	}
	for name, field := range values.Fields {
		definition := definitions[name]
		if definition.Sensitive == nil || *definition.Sensitive || (definition.Type != "text" && definition.Type != "email") || !field.HasValue {
			field.Value = nil
		}
		values.Fields[name] = field
	}
	var state vaultJSON
	if err := json.Unmarshal(result["state"], &state); err != nil {
		return err
	}
	fields, err := json.Marshal(values.Fields)
	if err != nil {
		return err
	}
	state["fields"] = fields
	result["state"], err = json.Marshal(state)
	return err
}

func vaultSafeJSONSlice[T util.RawJSONProvider](items []T, fields vaultOutputFields) ([]vaultJSON, error) {
	result := make([]vaultJSON, 0, len(items))
	for _, item := range items {
		raw, err := filterVaultJSON(json.RawMessage(item.RawJSON()), fields)
		if err != nil {
			return nil, err
		}
		var value vaultJSON
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}

func printVaultJSON(value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func printVault(v *kernel.Vault, output string) error {
	if output == "json" {
		raw, err := filterVaultJSON(json.RawMessage(v.RawJSON()), vaultFields)
		if err != nil {
			return err
		}
		return printVaultJSON(raw)
	}
	PrintTableNoPad(pterm.TableData{
		{"property", "value"}, {"id", v.ID}, {"name (immutable)", v.Name},
		{"created at", util.FormatLocal(v.CreatedAt)}, {"updated at", util.FormatLocal(v.UpdatedAt)},
	}, true)
	return nil
}

// The encryption key is public, so JSON output passes the API response through unchanged.
func printVaultEncryptionKey(k *kernel.VaultEncryptionKeyUnion, output string) error {
	if output == "json" {
		return printVaultJSON(json.RawMessage(k.RawJSON()))
	}
	rows := pterm.TableData{
		{"property", "value"}, {"key id (kid)", k.Kid}, {"algorithm (alg)", k.Alg}, {"encryption (enc)", k.Enc},
		{"jwk kty", k.Jwk.Kty},
	}
	switch k.Jwk.Kty {
	case "EC":
		rows = append(rows, []string{"jwk crv", k.Jwk.Crv}, []string{"jwk x", k.Jwk.X}, []string{"jwk y", k.Jwk.Y})
	case "RSA":
		rows = append(rows, []string{"jwk n", k.Jwk.N}, []string{"jwk e", k.Jwk.E})
	case "AKP":
		rows = append(rows, []string{"jwk alg", k.Jwk.Alg}, []string{"jwk pub", k.Jwk.Pub})
	}
	PrintTableNoPad(rows, true)
	return nil
}

func vaultDisplayURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	fragment, err := url.ParseQuery(u.Fragment)
	if err != nil {
		return false
	}
	for _, values := range []url.Values{query, fragment} {
		for key := range values {
			switch strings.ToLower(key) {
			case "code", "access_token", "refresh_token", "id_token", "client_secret", "password":
				return false
			}
		}
	}
	return true
}

// The native 1Password approval link is handed to the account owner unchanged; it
// grants nothing until they approve in their own 1Password app.
func onePasswordApprovalURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "onepassword" || u.Host != "grant-brokered-access" || u.User != nil || u.Fragment != "" {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(query) == 1 && len(query["access_request_reference"]) == 1 && query.Get("access_request_reference") != ""
}

func vaultShellArgument(value string) string {
	if vaultNamePattern.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func printVaultOperationHints(item *kernel.VaultItemUnion, vault, key, project string) error {
	actions, err := effectiveVaultItemActions(item)
	if err != nil {
		return err
	}
	prefix := "kernel vaults items invoke"
	if project != "" {
		prefix += " --project=" + vaultShellArgument(project)
	}
	for _, op := range actions.Operations {
		command := prefix
		if op.Type == "1pw_update_access_token" || op.Type == "update_access_token" {
			command += " --spec-file '<path|->'"
		} else if vaultOperationTakesParams(op.Type) {
			command += " --params '<json>'"
		}
		if isPasskeyOperation(op.Type) {
			command += " --browser-id '<browser-session-id>'"
			if op.Type != "disarm_passkey" {
				command += " --field '<passkey-field>'"
			}
		}
		if op.Type == "authorize" {
			if isVGSCardItem(item) || (item.State.Status == "requested" && isVaultPurchaseItem(item, "kernel")) {
				command += " --browser-id '<browser-session-id>'"
			} else if item.State.Status == "requested" && isVaultPurchaseItem(item, "link") {
				command += " --browser-id '<browser-session-id>' --page-url '<checkout-page-url>'"
			}
		}
		pterm.Printf("invoke: %s -- %s %s %s\n", command, vaultShellArgument(vault), vaultShellArgument(key), vaultShellArgument(op.Type))
	}
	return nil
}

func printVaultItem(item *kernel.VaultItemUnion, output string) error {
	raw, err := filterVaultJSON(json.RawMessage(item.RawJSON()), vaultItemFields)
	if err != nil {
		return err
	}
	if output == "json" {
		return printVaultJSON(raw)
	}
	var safe kernel.VaultItemUnion
	if err := json.Unmarshal(raw, &safe); err != nil {
		return fmt.Errorf("invalid vault item response")
	}
	item = &safe
	actions, err := effectiveVaultItemActions(item)
	if err != nil {
		return err
	}
	rows := pterm.TableData{
		{"property", "value"}, {"key (immutable)", item.Key}, {"id", item.ID},
		{"type", item.Type}, {"provider", item.Spec.Provider}, {"status", item.State.Status},
	}
	if item.Type == "credential" {
		rows = append(rows, []string{"version", fmt.Sprint(item.Version)})
		if item.Spec.Domain != "" {
			rows = append(rows, []string{"domain", item.Spec.Domain})
		}
		if item.Spec.Provider == "1password" {
			if item.Spec.Account != "" {
				rows = append(rows, []string{"1Password account (immutable)", item.Spec.Account})
			} else {
				rows = append(rows, []string{"1Password account", "stored token (developer-supplied)"})
			}
			for _, entry := range item.Spec.Requests.Entries {
				rows = append(rows, []string{"requested login", entry.Parameters.Website})
			}
			if item.State.JSON.AccessRequest.Valid() {
				rows = append(rows, []string{"access request state", item.State.AccessRequest.State})
				entryRow := func(id, website string) {
					if id != "" {
						rows = append(rows, []string{"entry id", id + " " + website})
					}
				}
				for _, entry := range item.State.AccessRequest.Entries {
					entryRow(entry.ID, entry.Parameters.Website)
				}
				if len(item.State.AccessRequest.Entries) == 0 {
					for _, entry := range item.State.AccessRequest.Request.Entries {
						entryRow(entry.ID, entry.Parameters.Website)
					}
				}
				for _, resolved := range item.State.AccessRequest.Resolved {
					label := resolved.Reference
					if resolved.EntryID != "" {
						label += " (entry " + resolved.EntryID + ")"
					}
					rows = append(rows, []string{"resolved 1Password reference", label})
				}
			}
		} else if item.Spec.Provider == "managed_auth" {
			rows = append(rows, []string{"managed auth connection (immutable)", item.Spec.ConnectionID})
		} else {
			pterm.Info.Println("use -o json for field definitions, presence, and non-sensitive values; sensitive values are omitted")
		}
	}
	if item.Type == "wallet" {
		configID, configName := item.Spec.ProviderConfig.ID, item.Spec.ProviderConfig.Name
		if item.Spec.Provider == "link" || item.Spec.Provider == "shop_pay" {
			client := item.Spec.Authorization.Client
			rows = append(rows, []string{"OAuth client type", client.Type})
			if item.Spec.Provider == "link" {
				configID, configName = client.ProviderConfig.ID, client.ProviderConfig.Name
				if item.Spec.Authorization.JSON.TokenRefresh.Valid() {
					rows = append(rows, []string{"token refresh owner (immutable)", item.Spec.Authorization.TokenRefresh})
				}
			}
		}
		if configID != "" {
			rows = append(rows, []string{"provider config id (immutable)", configID})
		} else if configName != "" {
			rows = append(rows, []string{"provider config name", configName})
		}
	}
	if item.State.StatusReason != "" {
		rows = append(rows, []string{"status reason", item.State.StatusReason})
	}
	if item.State.JSON.CredentialType.Valid() && item.State.CredentialType != "" {
		rows = append(rows, []string{"credential type", item.State.CredentialType})
	}
	if item.Type == "card" || item.Type == "payment_request" {
		merchant := item.Spec.MerchantName
		if item.Spec.Provider == "agentcard" {
			merchant = item.Spec.Merchant
		}
		rows = append(rows, []string{"wallet key", item.Spec.Wallet}, []string{"merchant", merchant}, []string{"amount (minor units)", fmt.Sprintf("%d %s", item.Spec.Amount, item.Spec.Currency)})
		if item.State.JSON.Source.Valid() {
			rows = append(rows, []string{"funding source", string(item.State.Source)})
		}
		if item.Spec.PaymentMethodID != "" {
			rows = append(rows, []string{"payment method id", item.Spec.PaymentMethodID})
		}
		if item.Spec.JSON.SingleUseCard.Valid() && item.Spec.SingleUseCard.Reference != "" {
			rows = append(rows, []string{"single-use card reference", item.Spec.SingleUseCard.Reference})
		}
		if item.Spec.Provider == "link" && item.Spec.JSON.Recurring.Valid() {
			intervalCount := "1 (default)"
			if item.Spec.Recurring.JSON.IntervalCount.Valid() {
				intervalCount = fmt.Sprint(item.Spec.Recurring.IntervalCount)
			}
			rows = append(rows,
				[]string{"recurring interval", item.Spec.Recurring.Interval},
				[]string{"recurring interval count", intervalCount},
			)
		}
		if item.Spec.Provider == "agentcard" {
			if item.Spec.CheckoutOrigin != "" {
				rows = append(rows, []string{"checkout origin", item.Spec.CheckoutOrigin})
			}
			for i, line := range item.Spec.LineItems.OfCardVaultItemSpecAgentcardLineItems {
				value := fmt.Sprintf("%s × %d", line.Title, line.Quantity)
				if line.JSON.Amount.Valid() {
					value += fmt.Sprintf("; line total %d", line.Amount)
				} else if line.JSON.UnitAmount.Valid() {
					value += fmt.Sprintf("; unit amount %d", line.UnitAmount)
				}
				if line.Brand != "" {
					value += "; brand " + line.Brand
				}
				if line.Options != "" {
					value += "; " + line.Options
				}
				rows = append(rows, []string{fmt.Sprintf("cart line %d", i+1), value})
			}
			for _, total := range []struct {
				label   string
				value   int64
				present bool
			}{
				{"cart subtotal", item.Spec.Subtotal, item.Spec.JSON.Subtotal.Valid()},
				{"shipping", item.Spec.Shipping, item.Spec.JSON.Shipping.Valid()},
				{"tax", item.Spec.Tax, item.Spec.JSON.Tax.Valid()},
				{"discount", item.Spec.Discount, item.Spec.JSON.Discount.Valid()},
			} {
				if total.present {
					rows = append(rows, []string{total.label + " (minor units)", fmt.Sprint(total.value)})
				}
			}
		}
		if (item.Spec.Provider == "kernel" || item.Spec.Provider == "shop_pay" || item.Spec.Provider == "vgs") && item.Spec.MerchantURL != "" {
			rows = append(rows, []string{"merchant url", item.Spec.MerchantURL})
		}
		if (item.Spec.Provider == "kernel" || item.Spec.Provider == "shop_pay") && item.Spec.MerchantCountry != "" {
			rows = append(rows, []string{"merchant country", item.Spec.MerchantCountry})
		}
		if item.State.JSON.FundingStatus.Valid() {
			rows = append(rows, []string{"funding status", string(item.State.FundingStatus)})
		}
		if item.State.JSON.PaymentMethodID.Valid() && item.State.PaymentMethodID != item.Spec.PaymentMethodID {
			rows = append(rows, []string{"funding payment method id", item.State.PaymentMethodID})
		}
		if masks := item.State.Masks; masks.Last4 != "" || masks.TokenLast4 != "" {
			rows = append(rows, []string{"card last4", util.OrDash(masks.Last4)})
			if masks.TokenLast4 != "" {
				rows = append(rows, []string{"network token last4", masks.TokenLast4})
			}
		}
	}
	if item.State.JSON.Domains.Valid() {
		rows = append(rows, []string{"permitted domains (provider-assigned)", strings.Join(item.State.Domains, ", ")})
	}
	if actions.RequiredAction != "" {
		rows = append(rows, []string{"required action", actions.RequiredAction})
	}
	if !item.ExpiresAt.IsZero() {
		rows = append(rows, []string{"expires at", util.FormatLocal(item.ExpiresAt)})
	}
	if item.State.JSON.Aliases.Valid() {
		a := item.State.Aliases
		rows = append(rows, []string{"checkout alias: number", a.Number}, []string{"checkout alias: cvc", a.Cvc}, []string{"checkout alias: exp_month", a.ExpMonth}, []string{"checkout alias: exp_year", a.ExpYear})
	}
	if item.State.JSON.Preparation.Valid() {
		p := item.State.Preparation
		rows = append(rows, []string{"preparation id", p.ID}, []string{"preparation status", string(p.Status)},
			[]string{"preparation browser", p.BrowserID}, []string{"merchant origin", p.MerchantOrigin},
			[]string{"environment", string(p.Environment)})
		if p.Psp != "" {
			rows = append(rows, []string{"processor", string(p.Psp)})
		}
		if !p.ExpiresAt.IsZero() {
			rows = append(rows, []string{"submit before", util.FormatLocal(p.ExpiresAt)})
		}
	}
	if item.State.JSON.Authorization.Valid() {
		a := item.State.Authorization
		rows = append(rows, []string{"checkout authorization", a.ID}, []string{"authorization status", string(a.Status)})
		if a.Reason != "" {
			rows = append(rows, []string{"authorization reason", a.Reason})
		}
		if a.JSON.AmountAuthority.Valid() {
			rows = append(rows, []string{"approved amount source", string(a.AmountAuthority)})
		}
		if a.JSON.AmountVerified.Valid() {
			rows = append(rows, []string{"processor amount verified", fmt.Sprint(a.AmountVerified)})
		}
		if a.JSON.ChargedKind.Valid() {
			rows = append(rows, []string{"charged kind", string(a.ChargedKind)})
		}
		if a.JSON.ChargedAmountCents.Valid() || a.JSON.ChargedCurrency.Valid() {
			amount, currency := "-", "-"
			if a.JSON.ChargedAmountCents.Valid() {
				amount = fmt.Sprint(a.ChargedAmountCents)
			}
			if a.JSON.ChargedCurrency.Valid() {
				currency = a.ChargedCurrency
			}
			rows = append(rows, []string{"charged (minor units)", amount + " " + currency})
		}
		if a.JSON.ReplayDelivered.Valid() {
			rows = append(rows, []string{"processor response delivered", fmt.Sprint(a.ReplayDelivered)})
		}
	}
	PrintTableNoPad(rows, true)
	printVaultItemGuidance(item, actions)
	return nil
}

func printVaultItemGuidance(item *kernel.VaultItemUnion, actions vaultItemActions) {
	if actions.RecoveryRequired {
		guidance := kernelSupportGuidance
		if item.Spec.Provider == "shop_pay" {
			guidance = shopPayRecoveryHelp
		}
		if actions.advertises("restart_verification") {
			guidance = vaultRecoveryHelp
		}
		pterm.Warning.Println("recovery_required: the original operation is unresolved, not declined or expired. " + guidance)
		for _, op := range actions.Operations {
			pterm.Printf("available operation: %s — %s\n", op.Type, op.Description)
		}
		return
	}
	if item.Type == "wallet" && item.Spec.Provider == "link" && item.Spec.Authorization.Client.Type == "customer_managed" {
		if item.Spec.Authorization.TokenRefresh == "customer" {
			pterm.Info.Println("your backend owns refresh-token rotation. before each operation that reaches Link, replace the stored access token with items invoke update_access_token --spec-file. KERNEL never refreshes or revokes this grant.")
		} else if item.State.Status == "degraded" {
			pterm.Warning.Println("imported grant is degraded; there is no in-place reauthorization. import a fresh backend OAuth grant under a new wallet key for new work only. existing cards stay bound to the old wallet; retain them and reconcile uncertain payments before further action.")
		}
	}
	if actions.RequiredAction != "" && actions.ActionURL != "" {
		pterm.Printf("action url:\n%s\n", actions.ActionURL)
	}
	if actions.ConnectURL != "" {
		pterm.Printf("1Password connect url:\n%s\n", actions.ConnectURL)
	}
	if actions.ApprovalURL != "" {
		pterm.Printf("approval url:\n%s\n", actions.ApprovalURL)
	}
	for _, op := range actions.Operations {
		pterm.Printf("available operation: %s — %s\n", op.Type, op.Description)
	}
	if item.Type == "credential_account" {
		if actions.RequiredAction != "" && actions.ConnectURL != "" {
			pterm.Info.Println("share both 1Password links with the account owner. the connect url is for their own device: it opens the 1Password app on mobile and the browser elsewhere, including sign-up. existing desktop users can use the action url. after sign-up, use the action url if the account is still pending. the first link the owner approves or declines settles it and disables the other. both expire at expires_at; after that, rerun credentials connect with the same vault and key for fresh links. observe the connection with items get --wait 60; never ask for 1Password passwords or codes.")
		} else if actions.RequiredAction != "" {
			pterm.Info.Println("share the 1Password authorization url with the account owner. observe the connection with items get --wait 60; never ask for 1Password passwords or codes.")
		} else if item.State.Status == "revoking" {
			pterm.Info.Println("this 1Password account cannot be used while KERNEL keeps retrying its revoke in the background. after a disconnect, link it again to use its credentials; after a delete, it is removed once 1Password confirms the revoke.")
		} else if item.State.Status == "reconnect_required" || item.State.Status == "declined" {
			pterm.Info.Println("this 1Password account is not connected. ask the owner before running credentials connect again with the same key; use 1pw_recover first if it is advertised.")
		}
		return
	}
	if item.Type == "credential" && item.Spec.Provider == "1password" {
		if item.Action.Instructions != "" {
			pterm.Printf("approval instructions:\n%s\n", item.Action.Instructions)
		}
		pterm.Info.Println("ready means the account owner approved access, not that sign-in succeeded. 1pw_fill can submit the form, so never retry automatically. check the page first before retrying. never retry an access request automatically; after an uncertain outcome, do not delete and recreate the item.")
		return
	}
	if item.Type == "credential" && item.Spec.Provider == "managed_auth" {
		pterm.Info.Println("fill reads the managed auth connection's saved credential at fill time; use -o json for fill binding names. ready means a saved credential exists, not that login succeeded. fill only when advertised; fill does not submit the form.")
		return
	}
	if item.Type == "credential" {
		if actions.RequiredAction != "" {
			pterm.Info.Println("share the collection url with the user to complete the credential form. observe readiness with items get --wait 60; for edits to an already-ready item, compare versions without --wait.")
		}
		pterm.Info.Println("do not use credential items for credit card data. use wallet and card item types for credit cards and payment checkout instead; where enabled, use payment_request for one Link or KERNEL purchase.")
		pterm.Info.Println("ready means required fields are populated, not that login succeeded. fill only when advertised; fill does not submit the form. passkey fields are never filled: use register_passkey, arm_passkey, and disarm_passkey only when advertised.")
		return
	}
	if item.Type == "card" || item.Type == "payment_request" {
		if item.Spec.Provider == "kernel" {
			if item.State.Source == kernel.KernelCardStateSourceSingleUseCard {
				pterm.Info.Println("this caller-supplied single-use card supports only fill. it fills on any https page in the permitted registrable domain, is not consumed by fill, and expires at expires_at; KERNEL deletes its stored details shortly afterward. card details are delivered for only a few minutes after fill, so submit promptly.")
			} else {
				switch item.State.Status {
				case "requested", "pending_authorization", "ready":
					pterm.Info.Println("Visa may require passkey approval through spend_approval; an alias-mode card may instead require fresh security-code collection. share the link privately and never open it for the cardholder; an unused link expires after 30 minutes. alias-mode cards expire by default five or fifteen minutes after collection, depending on the card's storage backend. ready means card details are available, not that the merchant charged the card; fill and submit before expires_at.")
				}
				switch item.State.Status {
				case "ready", "declined", "expired", "consumed":
					pterm.Info.Println(kernelTerminalHelp)
				}
			}
		}
		if item.State.JSON.Preparation.Valid() {
			switch item.State.Status {
			case "preparing":
				pterm.Info.Println("keep the approval page open and poll items get --wait 60 until ready_to_submit before submitting native Pay.")
			case "ready_to_submit":
				pterm.Info.Println("submit native Pay before preparation.expires_at; polling does not extend the deadline.")
			}
			pterm.Info.Println("preparations are single-use, including after failure or expiry. preparation consumed means claimed, not payment success. do not retry automatically.")
		}
		if item.Type == "card" {
			card := item.AsCard()
			for _, expansion := range card.AvailableExpansions {
				pterm.Printf("available expansion: %s — %s\n", expansion.Type, expansion.Description)
			}
		} else {
			request := item.AsPaymentRequest()
			for _, expansion := range request.AvailableExpansions {
				pterm.Printf("available expansion: %s — %s\n", expansion.Type, expansion.Description)
			}
		}
		if item.State.JSON.Aliases.Valid() {
			pterm.Info.Println("aliases are non-secret checkout values. use only in a browser created with this vault attached; ready does not mean paid.")
		}
		switch item.Spec.Provider {
		case "kernel":
			if item.State.Source == kernel.KernelCardStateSourceSingleUseCard {
				pterm.Info.Println("fill exposes only the cardholder and billing fields supplied at creation; omitted fields return field_unavailable. ready and fill do not confirm merchant payment.")
			} else {
				pterm.Info.Println(kernelTransactionHelp + ". payment-method-funded kernel cards and payment_request purchases have no stored billing fields; billing_* returns field_unavailable. enter billing details on the merchant page.")
				if item.State.JSON.FundingStatus.Valid() {
					pterm.Info.Println(kernelFundingStatusHelp + ".")
				}
			}
		case "link":
			switch {
			case item.State.JSON.CredentialType.Valid() && item.State.CredentialType == "link_pay_token":
				pterm.Info.Println("credential type link_pay_token: invoke fill without field bindings; KERNEL supplies the Link Pay Token through the checkout's Link WebMCP tool.")
			case item.State.JSON.CredentialType.Valid() && item.State.CredentialType == "card":
				pterm.Info.Println("credential type card: invoke fill with the field bindings advertised by the item.")
			case item.State.Status == "ready":
				pterm.Info.Println("no credential type was returned; a ready Link item without state.credential_type fills like card, so use the advertised card field bindings.")
			}
			pterm.Info.Println("fill never submits payment; submit the checkout yourself. if the result of submitting payment is unclear, check the merchant's order confirmation or order history before paying again. if authorization is declined or expires, delete this purchase item and create a new one.")
			if item.Spec.JSON.Recurring.Valid() {
				pterm.Info.Println("this recurring Link purchase remains ready for merchant-scheduled charges until it expires or is deleted; do not create a new card each period, or a new payment_request for the same recurring purchase. deleting the item, wallet, or vault revokes the Link credential but does not cancel the merchant subscription. if deletion returns 409 provider_revocation_pending, retry deletion.")
			}
		case "shop_pay":
			pterm.Info.Println("Shop Pay fill never submits payment. submit checkout yourself, then report the observed merchant outcome once with confirm_transaction when advertised; reporting consumes the card whatever the outcome. never infer success or repeat an unknown checkout. " + shopPayRecoveryHelp + ".")
		case "agentcard":
			pterm.Info.Println("amount_authority reports where the approved amount came from: processor, agent, page, none, or display_only. agent and display_only do not prove what the processor charged. charged_kind none means checkout produced a token or payment method for a later merchant charge; absent charged fields mean the provider reported no charge information. inspect item events and the merchant's order record before deciding whether to pay again. never retry automatically; if recovery permits abandonment, delete the purchase item only after explicit user confirmation before creating a replacement.")
		case "vgs":
			switch item.State.Status {
			case "requested":
				pterm.Info.Println("authorize only when advertised. it sends the card's aliases (only the CVC alias for a cvc_only card) through KERNEL's VGS outbound proxy; the proxy resolves them and replaces the revealed card details with KERNEL vault aliases before the response reaches KERNEL, so the CLI never receives the card. provider_unavailable leaves the item requested; re-get it and invoke authorize again only if freshly advertised, never automatically. a missing or stale CVC alias declines the item and requires a new card with a fresh alias.")
			case "ready":
				pterm.Info.Println("fill on merchant_url's exact origin and submit checkout before expires_at, normally five minutes after authorize. fill writes protected KERNEL aliases; the VGS proxy replaces them with card details only when the browser submits checkout. ready and fill do not prove merchant payment.")
			case "declined":
				switch item.State.StatusReason {
				case "invalid_card":
					pterm.Info.Println("VGS rejected aliases that do not match the card or an expired card. VGS cards cannot be updated; fix the input, delete this item, and create a new card.")
				case "alias_not_found":
					pterm.Info.Println("the customer's VGS vault no longer has one of the aliases, usually an expired CVC alias. collect the CVC again, delete this item, and create a new card with the fresh alias.")
				case "provider_credentials_rejected":
					pterm.Info.Println("VGS rejected the provider configuration's service account. rotate its client secret, then delete this item and create a new card; this card cannot be updated.")
				default:
					pterm.Info.Println("VGS cards cannot be updated. follow status_reason, collect a fresh CVC alias when needed, then delete this item and create a new card. never infer that an unknown merchant payment failed.")
				}
			case "expired":
				pterm.Info.Println("the VGS card's live window or CVC alias expired. collect a fresh CVC alias, delete this item, and create a new card; VGS cards cannot be updated.")
			}
		default:
			pterm.Info.Println("inspect items events for payment outcomes. never retry automatically; if recovery permits abandonment, delete the purchase item only after explicit user confirmation before creating a replacement.")
		}
	} else if item.Type == "wallet" {
		wallet := item.AsWallet()
		if item.Description != "" {
			pterm.Info.Println(item.Description)
		}
		if item.Spec.Provider == "kernel" {
			pterm.Info.Println(kernelWalletHelp)
		}
		if item.Spec.Provider == "shop_pay" {
			pterm.Info.Println("the connected wallet's payment_methods expansion lists the shopper's saved Shop Pay cards. create a separate card item for each purchase and follow its advertised authorize, fill, and confirm_transaction operations.")
		}
		if item.Spec.Provider == "vgs" {
			pterm.Info.Println("this VGS wallet binds one provider configuration but stores no cards or payment methods. each purchase is a separate VGS card whose aliases are supplied through cards create --spec-file. pending_authorization or degraded means creation did not finish; reading retries it, and a wallet that stays degraded can be deleted and created again. provider credentials are checked when a card is authorized.")
		}
		for _, expansion := range wallet.AvailableExpansions {
			pterm.Printf("available expansion: %s — %s\n", expansion.Type, expansion.Description)
		}
	}
	if item.Expanded.JSON.PaymentMethods.Valid() {
		printVaultPaymentMethods(item.Spec.Provider, item.Expanded.PaymentMethods)
	}
	if item.Expanded.JSON.LinkUserInfo.Valid() {
		printVaultLinkUserInfo(item.Expanded.LinkUserInfo)
	}
	if item.Expanded.JSON.LinkShippingAddresses.Valid() {
		printVaultLinkShippingAddresses(item.Expanded.LinkShippingAddresses)
	}
	if actions.RequiredAction != "" {
		pterm.Info.Println("complete the returned action with the provider; never put card data, VGS aliases, or OAuth codes in shell arguments. observe with items get --wait 60.")
	}
}

var vaultAddPaymentMethodResultFields = vaultOutputFields{"type": nil, "payment_method": vaultMethodFields}
var vaultRemovePaymentMethodResultFields = vaultFieldsOf("type status payment_method_id")

func printVaultPaymentMethodOperationResult(response *kernel.VaultItemOperationResponseUnion, operation, output string) error {
	if response == nil || response.Type != operation {
		return fmt.Errorf("unexpected %s response; inspect the wallet before retrying", operation)
	}
	fields := vaultAddPaymentMethodResultFields
	if operation == "remove_payment_method" {
		fields = vaultRemovePaymentMethodResultFields
	}
	raw, err := filterVaultJSON(json.RawMessage(response.RawJSON()), fields)
	if err != nil {
		return fmt.Errorf("invalid %s response; inspect the wallet before retrying", operation)
	}
	if output == "json" {
		return printVaultJSON(raw)
	}
	if operation == "add_payment_method" {
		result := response.AsAddPaymentMethodVaultItemOperationResult()
		pterm.Success.Println("Started payment method enrollment")
		printVaultPaymentMethods("kernel", []kernel.VaultPaymentMethod{result.PaymentMethod})
		if result.PaymentMethod.Action.Name == "card_ingest" {
			pterm.Info.Println("have the card's issuer post the card to the single-use card_ingest url from its backend; never open it in a browser or share it with the cardholder. it expires after 5 minutes. every call creates a separate url, so never retry automatically. observe completion with wallets payment-methods; an expired or failed enrollment does not affect other methods.")
		} else {
			pterm.Info.Println("share the single-use card_enrollment url only with the intended cardholder; it expires after 30 minutes. every call creates a separate link, so never retry automatically. observe completion with wallets payment-methods; an expired or failed enrollment does not affect other methods.")
		}
		return nil
	}
	result := response.AsRemovePaymentMethodVaultItemOperationResult()
	pterm.Success.Printf("Removed payment method: %s\n", result.PaymentMethodID)
	pterm.Info.Println("removal is not proof that an unresolved payment did not occur; reconcile the purchase separately.")
	return nil
}

func printVaultLinkBalanceSetupResult(response *kernel.VaultItemOperationResponseUnion, output string) (string, error) {
	const operation = "link_balance_setup"
	if response == nil || response.Type != operation {
		return "", fmt.Errorf("unexpected %s response; inspect the wallet before retrying", operation)
	}
	result := response.AsLinkBalanceSetupVaultItemOperationResult()
	setupURL, err := url.Parse(result.URL)
	if err != nil || setupURL.Scheme != "https" || setupURL.Hostname() == "" || setupURL.User != nil {
		return "", fmt.Errorf("invalid %s URL; inspect the wallet before retrying", operation)
	}
	// The setup URL is an intended user-facing capability and may contain a
	// one-time-looking query key such as "code". Build the safe response from the
	// typed fields instead of applying the generic vault URL redaction policy.
	raw, err := json.Marshal(struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	}{Type: operation, URL: result.URL})
	if err != nil {
		return "", fmt.Errorf("invalid %s response; inspect the wallet before retrying", operation)
	}
	if output == "json" {
		if err := printVaultJSON(json.RawMessage(raw)); err != nil {
			return "", err
		}
		return result.URL, nil
	}
	pterm.Success.Println("Created Link balance setup page")
	pterm.Printf("Link balance setup URL:\n%s\n", result.URL)
	pterm.Info.Println("only the Link user can complete this page. the URL does not expire and is reused for setup, adding money, and changing the approval threshold. check wallets payment-methods for a balance method and its live available amount instead of assuming the user finished.")
	return result.URL, nil
}

func printVaultPaymentMethods(provider string, methods []kernel.VaultPaymentMethod) {
	if len(methods) == 0 {
		pterm.Info.Println("no payment methods returned")
		return
	}
	showIssuerReference, showValidUntil, showBalance := false, false, false
	for _, method := range methods {
		showIssuerReference = showIssuerReference || method.JSON.IssuerReference.Valid()
		showValidUntil = showValidUntil || method.JSON.ValidUntil.Valid()
		showBalance = showBalance || method.JSON.Balance.Valid()
	}
	headers := []string{"payment method id", "provider", "type", "label", "brand", "last4", "default", "status", "single-use eligible", "reasons", "status reason", "expires at"}
	if showBalance {
		headers = append(headers, "available balance (minor units)", "balance currency")
	}
	if showIssuerReference {
		headers = append(headers, "issuer reference")
	}
	if showValidUntil {
		headers = append(headers, "valid until")
	}
	rows := pterm.TableData{headers}
	for _, m := range methods {
		capability := m.Capabilities.SingleUseCard
		eligible := "unknown"
		if capability.JSON.Eligible.Valid() {
			eligible = fmt.Sprint(capability.Eligible)
		}
		expiresAt := ""
		if m.JSON.ExpiresAt.Valid() && !m.ExpiresAt.IsZero() {
			expiresAt = util.FormatLocal(m.ExpiresAt)
		}
		row := []string{m.ID, m.Provider, m.Type, m.Display.Label, m.Display.Brand, m.Display.Last4, fmt.Sprint(m.IsDefault), string(m.Status), eligible, strings.Join(capability.Reasons, ", "), m.StatusReason, expiresAt}
		if showBalance {
			available, currency := "", ""
			if m.Balance.JSON.Available.Valid() {
				available = fmt.Sprint(m.Balance.Available.Amount)
				currency = m.Balance.Available.Currency
			}
			row = append(row, available, currency)
		}
		if showIssuerReference {
			row = append(row, m.IssuerReference)
		}
		if showValidUntil {
			validUntil := ""
			if m.JSON.ValidUntil.Valid() && !m.ValidUntil.IsZero() {
				validUntil = util.FormatLocal(m.ValidUntil)
			}
			row = append(row, validUntil)
		}
		rows = append(rows, row)
	}
	PrintTableNoPad(rows, true)
	for _, method := range methods {
		if method.Action.JSON.URL.Valid() && vaultDisplayURL(method.Action.URL) {
			pterm.Printf("payment method %s %s url:\n%s\n", method.ID, method.Action.Name, method.Action.URL)
		}
	}
	if provider == "kernel" {
		pterm.Info.Println("select payment_method_id explicitly for payment_request items and for card items when the wallet has no default card. omitting it from a card spec selects the default card (id card), which exists only on KERNEL wallets created before add_payment_method. " + kernelEligibilityHelp)
		pterm.Info.Println("pending_enrollment needs the returned action: card_enrollment is a hosted link for the cardholder, while card_ingest is for the card's issuer backend. removal_pending means retry remove_payment_method later; recovery_required handling depends on status_reason.")
	} else {
		pterm.Info.Println("select an id explicitly in the purchase --spec json: Link uses payment_method_id; AgentCard cards use card_id (or omit it for cardholder selection). capabilities are advisory; missing means unknown, not ineligible.")
	}
}

func vaultExpandedString(value, raw string) string {
	if raw == "" || raw == "null" {
		return "—"
	}
	return value
}

func vaultExpandedLimit(value int64, raw string) string {
	if raw == "null" {
		return "unlimited"
	}
	if raw == "" {
		return "—"
	}
	return fmt.Sprint(value)
}

func compactVaultAddress(parts ...string) string {
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			values = append(values, part)
		}
	}
	return strings.Join(values, ", ")
}

func printVaultLinkUserInfo(info kernel.LinkUserInfo) {
	rows := pterm.TableData{{"Link user property", "value"}}
	addString := func(label, value, raw string) {
		if raw != "" {
			rows = append(rows, []string{label, vaultExpandedString(value, raw)})
		}
	}
	addString("id", info.ID, info.JSON.ID.Raw())
	addString("name", info.Name, info.JSON.Name.Raw())
	addString("first name", info.FirstName, info.JSON.FirstName.Raw())
	addString("last name", info.LastName, info.JSON.LastName.Raw())
	addString("email", info.Email, info.JSON.Email.Raw())
	addString("phone", info.Phone, info.JSON.Phone.Raw())
	if raw := info.JSON.Address.Raw(); raw != "" {
		address := "—"
		if raw != "null" {
			a := info.Address
			address = compactVaultAddress(a.Line1, a.Line2, a.City, a.State, a.PostalCode, a.Country)
			if address == "" {
				address = "—"
			}
		}
		rows = append(rows, []string{"address", address})
	}
	if raw := info.JSON.EligibleForBalance.Raw(); raw != "" {
		value := "—"
		if raw != "null" {
			value = fmt.Sprint(info.EligibleForBalance)
		}
		rows = append(rows, []string{"eligible for balance", value})
	}
	addString("default spend currency", info.DefaultSpendRequestCurrency, info.JSON.DefaultSpendRequestCurrency.Raw())
	if info.JSON.AgentWalletSpendLimits.Valid() {
		limits := info.AgentWalletSpendLimits
		if limits.JSON.PerTransaction.Raw() != "" {
			rows = append(rows, []string{"per-transaction limit", vaultExpandedLimit(limits.PerTransaction.Limit, limits.PerTransaction.JSON.Limit.Raw())})
		}
		if limits.JSON.Daily.Raw() != "" {
			rows = append(rows,
				[]string{"daily limit", vaultExpandedLimit(limits.Daily.Limit, limits.Daily.JSON.Limit.Raw())},
				[]string{"daily used", vaultExpandedLimit(limits.Daily.Used, limits.Daily.JSON.Used.Raw())},
				[]string{"daily remaining", vaultExpandedLimit(limits.Daily.Remaining, limits.Daily.JSON.Remaining.Raw())},
			)
		}
		if limits.JSON.ThirtyDay.Raw() != "" {
			rows = append(rows,
				[]string{"30-day limit", vaultExpandedLimit(limits.ThirtyDay.Limit, limits.ThirtyDay.JSON.Limit.Raw())},
				[]string{"30-day used", vaultExpandedLimit(limits.ThirtyDay.Used, limits.ThirtyDay.JSON.Used.Raw())},
				[]string{"30-day remaining", vaultExpandedLimit(limits.ThirtyDay.Remaining, limits.ThirtyDay.JSON.Remaining.Raw())},
			)
		}
	}
	if info.JSON.AgentWalletStepUp.Valid() {
		addString("verification status", info.AgentWalletStepUp.Status, info.AgentWalletStepUp.JSON.Status.Raw())
	}
	if len(rows) > 1 {
		PrintTableNoPad(rows, true)
	}
	if info.JSON.AgentWalletStepUp.Valid() && info.AgentWalletStepUp.JSON.ActionURL.Valid() && vaultDisplayURL(info.AgentWalletStepUp.ActionURL) {
		pterm.Printf("Link verification action url:\n%s\n", info.AgentWalletStepUp.ActionURL)
	}
	pterm.Info.Println("Link user info is live provider data and is not stored in the vault item.")
}

func printVaultLinkShippingAddresses(addresses []kernel.LinkShippingAddress) {
	if len(addresses) == 0 {
		pterm.Info.Println("no Link shipping addresses returned")
		return
	}
	rows := pterm.TableData{{"shipping address id", "nickname", "default", "recipient and address"}}
	for _, address := range addresses {
		isDefault := "—"
		if address.JSON.IsDefault.Valid() {
			isDefault = fmt.Sprint(address.IsDefault)
		}
		details := address.Address
		formatted := compactVaultAddress(details.Name, details.Line1, details.Line2, details.Locality, details.DependentLocality, details.AdministrativeArea, details.PostalCode, details.SortingCode, details.CountryCode)
		if formatted == "" {
			formatted = "—"
		}
		rows = append(rows, []string{
			address.ID,
			vaultExpandedString(address.Nickname, address.JSON.Nickname.Raw()),
			isDefault,
			formatted,
		})
	}
	PrintTableNoPad(rows, true)
	pterm.Info.Println("Link shipping addresses are live provider data and are not stored in the vault item.")
}

func printVaultEvents(events []kernel.VaultItemEvent, data []vaultJSON) {
	rows := pterm.TableData{{"event id", "time", "name", "browser id", "outcome data"}}
	for i, event := range events {
		rows = append(rows, []string{event.ID, util.FormatLocal(event.CreatedAt), event.Name, util.OrDash(event.BrowserID), string(data[i]["data"])})
	}
	PrintTableNoPad(rows, true)
}
