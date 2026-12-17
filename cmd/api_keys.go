package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/kernel/cli/pkg/interactive"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

type APIKeysService interface {
	New(ctx context.Context, body kernel.APIKeyNewParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error)
	Get(ctx context.Context, id string, query kernel.APIKeyGetParams, opts ...option.RequestOption) (*kernel.APIKey, error)
	Update(ctx context.Context, id string, body kernel.APIKeyUpdateParams, opts ...option.RequestOption) (*kernel.APIKey, error)
	List(ctx context.Context, query kernel.APIKeyListParams, opts ...option.RequestOption) (*pagination.OffsetPagination[kernel.APIKey], error)
	Rotate(ctx context.Context, id string, body kernel.APIKeyRotateParams, opts ...option.RequestOption) (*kernel.CreatedAPIKey, error)
	Delete(ctx context.Context, id string, opts ...option.RequestOption) error
}

type APIKeysCmd struct {
	apiKeys  APIKeysService
	prompter interactive.Prompter
}

type APIKeysCreateInput struct {
	Name             string
	DaysToExpire     Int64Flag
	ExpiresAt        string
	ProjectID        string
	ServiceAccountID string
	Policy           string
	PolicyProvided   bool
	Output           string
}

type APIKeysListInput struct {
	Limit              int
	Offset             int
	Name               string
	Query              string
	Status             string
	CreatedBy          string
	ProjectID          string
	ServiceAccountID   string
	PrincipalType      string
	SourceIPRestricted BoolFlag
	IncludeDeleted     bool
	SortBy             string
	SortDirection      string
	Output             string
}

type APIKeysGetInput struct {
	ID             string
	IncludeDeleted bool
	Output         string
}

type APIKeysRotateInput struct {
	ID           string
	DaysToExpire Int64Flag
	ExpireInDays Int64Flag
	SkipConfirm  bool
	Output       string
}

type APIKeysUpdateInput struct {
	ID             string
	Name           string
	NameProvided   bool
	Policy         string
	PolicyProvided bool
	SourceNetworks []string // nil leaves the restriction unchanged; an empty slice clears it.
	Output         string
}

type APIKeysDeleteInput struct {
	ID          string
	SkipConfirm bool
}

func parseAPIKeyPolicy[T any](raw, flag string) (T, error) {
	var zero T
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return zero, fmt.Errorf("--%s must be a JSON object with a statements array", flag)
	}

	var shape struct {
		Statements []json.RawMessage `json:"statements"`
	}
	if err := json.Unmarshal([]byte(trimmed), &shape); err != nil {
		return zero, fmt.Errorf("--%s must be a JSON object with a statements array: %w", flag, err)
	}
	if len(shape.Statements) < 1 || len(shape.Statements) > 256 {
		return zero, fmt.Errorf("--%s statements must contain between 1 and 256 entries", flag)
	}
	for i, rawStatement := range shape.Statements {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawStatement, &fields); err != nil || fields == nil {
			return zero, fmt.Errorf("--%s statements[%d] must be an object", flag, i)
		}
		if condition, ok := fields["condition"]; ok && strings.TrimSpace(string(condition)) == "null" {
			return zero, fmt.Errorf("--%s statements[%d].condition must be an object when present", flag, i)
		}
		var statement struct {
			Action    string                      `json:"action"`
			Resource  string                      `json:"resource"`
			Condition *apiKeyPolicyConditionInput `json:"condition"`
		}
		if err := json.Unmarshal(rawStatement, &statement); err != nil {
			return zero, fmt.Errorf("--%s statements[%d] must be an object: %w", flag, i, err)
		}
		if strings.TrimSpace(statement.Action) == "" || strings.TrimSpace(statement.Resource) == "" {
			return zero, fmt.Errorf("--%s statements[%d] requires non-empty action and resource", flag, i)
		}
		if statement.Condition != nil {
			if err := validateAPIKeyPolicyCondition(flag, i, *statement.Condition); err != nil {
				return zero, err
			}
		}
	}

	var policy T
	if err := json.Unmarshal([]byte(trimmed), &policy); err != nil {
		return zero, fmt.Errorf("invalid --%s JSON: %w", flag, err)
	}
	return policy, nil
}

type apiKeyPolicyConditionInput struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values"`
}

func validateAPIKeyPolicyCondition(flag string, statement int, condition apiKeyPolicyConditionInput) error {
	if condition.Key != "source_ip" {
		return fmt.Errorf("--%s statements[%d].condition.key must be source_ip", flag, statement)
	}
	if condition.Operator != "in" {
		return fmt.Errorf("--%s statements[%d].condition.operator must be in", flag, statement)
	}
	if len(condition.Values) < 1 || len(condition.Values) > 16 {
		return fmt.Errorf("--%s statements[%d].condition.values must contain between 1 and 16 CIDR networks", flag, statement)
	}
	for i, value := range condition.Values {
		ip, network, err := net.ParseCIDR(value)
		if err != nil || !ip.Equal(network.IP) || (ip.To4() != nil && strings.Contains(value, ":")) {
			return fmt.Errorf("--%s statements[%d].condition.values[%d] must be a canonical IPv4 or IPv6 CIDR network", flag, statement, i)
		}
	}
	return nil
}

func (c APIKeysCmd) Create(ctx context.Context, in APIKeysCreateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Name == "" {
		return fmt.Errorf("--name is required")
	}

	if in.DaysToExpire.Set && in.ExpiresAt != "" {
		return fmt.Errorf("--days-to-expire and --expires-at are mutually exclusive")
	}

	params := kernel.APIKeyNewParams{Name: in.Name}
	if in.DaysToExpire.Set {
		if in.DaysToExpire.Value < 1 || in.DaysToExpire.Value > 3650 {
			return fmt.Errorf("--days-to-expire must be between 1 and 3650")
		}
		params.DaysToExpire = kernel.Int(in.DaysToExpire.Value)
	}
	if in.ExpiresAt != "" {
		expiresAt, err := time.Parse(time.RFC3339, in.ExpiresAt)
		if err != nil {
			return fmt.Errorf("--expires-at must be an RFC3339 timestamp")
		}
		if !expiresAt.After(time.Now()) {
			return fmt.Errorf("--expires-at must be in the future")
		}
		params.ExpiresAt = kernel.Opt(expiresAt)
	}
	if in.ProjectID != "" {
		params.ProjectID = kernel.String(in.ProjectID)
	}
	policyProvided := in.PolicyProvided || strings.TrimSpace(in.Policy) != ""
	if in.ServiceAccountID != "" {
		params.ServiceAccountID = kernel.String(in.ServiceAccountID)
		if in.ProjectID == "" {
			return fmt.Errorf("--service-account-id requires --project-id")
		}
		if !policyProvided {
			return fmt.Errorf("--service-account-id requires --policy")
		}
	}
	if policyProvided {
		policy, err := parseAPIKeyPolicy[kernel.APIKeyNewParamsPolicy](in.Policy, "policy")
		if err != nil {
			return err
		}
		params.Policy = policy
	}

	key, err := c.apiKeys.New(ctx, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(key)
	}

	pterm.Success.Printf("Created API key: %s\n", key.ID)
	renderCreatedAPIKey(key)
	return nil
}

func (c APIKeysCmd) List(ctx context.Context, in APIKeysListInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Limit < 0 {
		return fmt.Errorf("--limit must be non-negative")
	}
	if in.Offset < 0 {
		return fmt.Errorf("--offset must be non-negative")
	}

	params := kernel.APIKeyListParams{}
	if in.Limit > 0 {
		params.Limit = kernel.Int(int64(in.Limit))
	}
	if in.Offset > 0 {
		params.Offset = kernel.Int(int64(in.Offset))
	}
	if in.Name != "" {
		params.Name = kernel.String(in.Name)
	}
	if in.Query != "" {
		params.Query = kernel.String(in.Query)
	}
	if in.CreatedBy != "" {
		params.CreatedBy = kernel.String(in.CreatedBy)
	}
	if in.ProjectID != "" {
		params.ProjectID = kernel.String(in.ProjectID)
	}
	if in.ServiceAccountID != "" {
		params.ServiceAccountID = kernel.String(in.ServiceAccountID)
	}
	if in.PrincipalType != "" {
		switch in.PrincipalType {
		case "user":
			params.PrincipalType = kernel.APIKeyListParamsPrincipalTypeUser
		case "service_account":
			params.PrincipalType = kernel.APIKeyListParamsPrincipalTypeServiceAccount
		default:
			return fmt.Errorf("invalid --principal-type value: %s (must be 'user' or 'service_account')", in.PrincipalType)
		}
	}
	if in.SourceIPRestricted.Set {
		params.SourceIPRestricted = kernel.Bool(in.SourceIPRestricted.Value)
	}
	// Prefer the newer --status filter; fall back to the deprecated
	// --include-deleted so existing scripts keep working.
	if in.Status != "" {
		switch in.Status {
		case "active":
			params.Status = kernel.APIKeyListParamsStatusActive
		case "expired":
			params.Status = kernel.APIKeyListParamsStatusExpired
		case "deleted":
			params.Status = kernel.APIKeyListParamsStatusDeleted
		case "all":
			params.Status = kernel.APIKeyListParamsStatusAll
		default:
			return fmt.Errorf("invalid --status value: %s (must be 'active', 'expired', 'deleted', or 'all')", in.Status)
		}
	} else if in.IncludeDeleted {
		params.IncludeDeleted = kernel.Opt(true)
	}
	if in.SortBy != "" {
		switch in.SortBy {
		case "created_at":
			params.SortBy = kernel.APIKeyListParamsSortByCreatedAt
		case "name":
			params.SortBy = kernel.APIKeyListParamsSortByName
		case "expires_at":
			params.SortBy = kernel.APIKeyListParamsSortByExpiresAt
		case "last_used_at":
			params.SortBy = kernel.APIKeyListParamsSortByLastUsedAt
		default:
			return fmt.Errorf("invalid --sort-by value: %s (must be 'created_at', 'name', 'expires_at', or 'last_used_at')", in.SortBy)
		}
	}
	if in.SortDirection != "" {
		switch in.SortDirection {
		case "asc":
			params.SortDirection = kernel.APIKeyListParamsSortDirectionAsc
		case "desc":
			params.SortDirection = kernel.APIKeyListParamsSortDirectionDesc
		default:
			return fmt.Errorf("invalid --sort-direction value: %s (must be 'asc' or 'desc')", in.SortDirection)
		}
	}

	page, err := c.apiKeys.List(ctx, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	var keys []kernel.APIKey
	if page != nil {
		keys = page.Items
	}

	if in.Output == "json" {
		return util.PrintPrettyJSONSlice(keys)
	}

	if len(keys) == 0 {
		pterm.Info.Println("No API keys found")
		return nil
	}

	// Only surface Deleted At when the filter can actually return deleted keys.
	showDeletedAt := in.IncludeDeleted || in.Status == "deleted" || in.Status == "all"
	header := []string{"ID", "Name", "Scope", "Principal", "Project", "Masked Key", "Expires At", "Last Used At", "Created At"}
	if showDeletedAt {
		header = append(header, "Deleted At")
	}
	table := pterm.TableData{header}
	for _, key := range keys {
		row := []string{
			key.ID,
			key.Name,
			formatAPIKeyScope(key),
			formatAPIKeyPrincipal(key),
			formatAPIKeyProject(key),
			key.MaskedKey,
			formatAPIKeyExpiresAt(key),
			formatAPIKeyLastUsedAt(key),
			util.FormatLocal(key.CreatedAt),
		}
		if showDeletedAt {
			row = append(row, util.FormatLocal(key.DeletedAt))
		}
		table = append(table, row)
	}
	PrintTableNoPad(table, true)
	return nil
}

func (c APIKeysCmd) Get(ctx context.Context, in APIKeysGetInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	params := kernel.APIKeyGetParams{}
	if in.IncludeDeleted {
		params.IncludeDeleted = kernel.Bool(true)
	}

	key, err := c.apiKeys.Get(ctx, in.ID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(key)
	}

	renderAPIKeyDetails(key)
	return nil
}

func (c APIKeysCmd) Update(ctx context.Context, in APIKeysUpdateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	nameProvided := in.NameProvided || in.Name != ""
	policyProvided := in.PolicyProvided || strings.TrimSpace(in.Policy) != ""
	params := kernel.APIKeyUpdateParams{SourceNetworks: in.SourceNetworks}
	if nameProvided {
		if strings.TrimSpace(in.Name) == "" {
			return fmt.Errorf("--name must not be empty")
		}
		params.Name = kernel.String(in.Name)
	}
	if policyProvided {
		policy, err := parseAPIKeyPolicy[kernel.APIKeyUpdateParamsPolicy](in.Policy, "policy")
		if err != nil {
			return err
		}
		params.Policy = policy
	}
	if !nameProvided && !policyProvided && in.SourceNetworks == nil {
		return fmt.Errorf("specify at least one of --name, --policy, or --source-networks")
	}

	key, err := c.apiKeys.Update(ctx, in.ID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(key)
	}

	pterm.Success.Printf("Updated API key: %s\n", key.ID)
	return nil
}

// Rotate issues a replacement API key. Grace-period and natural expiry do not
// end browser sessions. An immediate rotation does, so all rotations prompt
// because the old key stops working and the immediate form is also disruptive.
func (c APIKeysCmd) Rotate(ctx context.Context, in APIKeysRotateInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	params := kernel.APIKeyRotateParams{}
	if in.DaysToExpire.Set {
		if in.DaysToExpire.Value < 1 || in.DaysToExpire.Value > 3650 {
			return fmt.Errorf("--days-to-expire must be between 1 and 3650")
		}
		params.DaysToExpire = kernel.Int(in.DaysToExpire.Value)
	}
	if in.ExpireInDays.Set {
		if in.ExpireInDays.Value < 0 {
			return fmt.Errorf("--expire-in-days must be non-negative; use 0 to expire the rotated key immediately")
		}
		params.ExpireInDays = kernel.Int(in.ExpireInDays.Value)
	}

	if !in.SkipConfirm {
		warning := fmt.Sprintf("Are you sure you want to rotate API key '%s'? The current key stops working after its grace period.", in.ID)
		if in.ExpireInDays.Set && in.ExpireInDays.Value == 0 {
			warning = fmt.Sprintf("Are you sure you want to rotate API key '%s' immediately? Browser sessions attributed to the current key will end asynchronously and unsaved profile changes will be discarded.", in.ID)
		}
		ok, err := c.prompter.Confirm(
			fmt.Sprintf("rotate API key '%s'", in.ID),
			warning,
		)
		if err != nil {
			return err
		}
		if !ok {
			pterm.Info.Println("Rotation cancelled")
			return nil
		}
	}

	key, err := c.apiKeys.Rotate(ctx, in.ID, params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(key)
	}

	pterm.Success.Printf("Rotated API key %s into new key: %s\n", in.ID, key.ID)
	renderCreatedAPIKey(key)
	return nil
}

func (c APIKeysCmd) Delete(ctx context.Context, in APIKeysDeleteInput) error {
	if !in.SkipConfirm {
		ok, err := c.prompter.Confirm(
			fmt.Sprintf("delete API key '%s'", in.ID),
			fmt.Sprintf("Are you sure you want to delete API key '%s'? Browser sessions attributed to it will end asynchronously and unsaved profile changes will be discarded.", in.ID),
		)
		if err != nil {
			return err
		}
		if !ok {
			pterm.Info.Println("Deletion cancelled")
			return nil
		}
	}

	if err := c.apiKeys.Delete(ctx, in.ID); err != nil {
		if util.IsNotFound(err) {
			return fmt.Errorf("API key %q not found", in.ID)
		}
		return util.CleanedUpSdkError{Err: err}
	}

	pterm.Success.Printf("Deleted API key: %s\n", in.ID)
	return nil
}

func renderCreatedAPIKey(key *kernel.CreatedAPIKey) {
	rows := pterm.TableData{
		{"Field", "Value"},
		{"ID", key.ID},
		{"Name", key.Name},
		{"Key", key.Key},
		{"Scope", formatAPIKeyScope(key.APIKey)},
		{"Principal", formatAPIKeyPrincipal(key.APIKey)},
		{"Project", formatAPIKeyProject(key.APIKey)},
		{"Masked Key", key.MaskedKey},
		{"Expires At", formatAPIKeyExpiresAt(key.APIKey)},
	}
	rows = appendAPIKeyAccessRows(rows, key.APIKey)
	PrintTableNoPad(rows, true)
}

func renderAPIKeyDetails(key *kernel.APIKey) {
	rows := pterm.TableData{
		{"Field", "Value"},
		{"ID", key.ID},
		{"Name", key.Name},
		{"Scope", formatAPIKeyScope(*key)},
		{"Principal", formatAPIKeyPrincipal(*key)},
		{"Project", formatAPIKeyProject(*key)},
		{"Masked Key", key.MaskedKey},
		{"Created By", formatAPIKeyCreator(*key)},
		{"Expires At", formatAPIKeyExpiresAt(*key)},
		{"Last Used At", formatAPIKeyLastUsedAt(*key)},
		{"Created At", util.FormatLocal(key.CreatedAt)},
	}
	rows = appendAPIKeyAccessRows(rows, *key)
	PrintTableNoPad(rows, true)
}

func appendAPIKeyAccessRows(rows pterm.TableData, key kernel.APIKey) pterm.TableData {
	if len(key.SourceNetworks) > 0 {
		rows = append(rows, []string{"Source Networks", strings.Join(key.SourceNetworks, ", ")})
	}
	for i, statement := range key.Policy.Statements {
		value := statement.Action + " " + statement.Resource
		if statement.JSON.Condition.Valid() {
			condition := statement.Condition
			value += fmt.Sprintf(" when %s %s [%s]", condition.Key, condition.Operator, strings.Join(condition.Values, ", "))
		}
		rows = append(rows, []string{fmt.Sprintf("Policy %d", i+1), value})
	}
	return rows
}

func formatAPIKeyPrincipal(key kernel.APIKey) string {
	if key.JSON.Principal.Valid() && key.Principal.Type != "" && key.Principal.ID != "" {
		return fmt.Sprintf("%s:%s", key.Principal.Type, key.Principal.ID)
	}
	if key.JSON.ServiceAccountID.Valid() && key.ServiceAccountID != "" {
		return "service_account:" + key.ServiceAccountID
	}
	return "-"
}

func formatAPIKeyProject(key kernel.APIKey) string {
	if key.JSON.ProjectName.Valid() && key.ProjectName != "" {
		return key.ProjectName
	}
	if key.JSON.ProjectID.Valid() && key.ProjectID != "" {
		return key.ProjectID
	}
	return "-"
}

func formatAPIKeyScope(key kernel.APIKey) string {
	if key.JSON.ProjectID.Valid() && key.ProjectID != "" {
		return "Project"
	}
	return "Org"
}

func formatAPIKeyCreator(key kernel.APIKey) string {
	if key.CreatedBy.JSON.Name.Valid() && key.CreatedBy.Name != "" {
		return key.CreatedBy.Name
	}
	if key.CreatedBy.JSON.Email.Valid() && key.CreatedBy.Email != "" {
		return key.CreatedBy.Email
	}
	return "-"
}

func formatAPIKeyExpiresAt(key kernel.APIKey) string {
	if !key.JSON.ExpiresAt.Valid() {
		return "Never"
	}
	return util.FormatLocal(key.ExpiresAt)
}

func formatAPIKeyLastUsedAt(key kernel.APIKey) string {
	if !key.JSON.LastUsedAt.Valid() {
		return "-"
	}
	return util.FormatLocal(key.LastUsedAt)
}

func getAPIKeysHandler(cmd *cobra.Command) APIKeysCmd {
	client := getKernelClient(cmd)
	return APIKeysCmd{apiKeys: &client.APIKeys}
}

func runAPIKeysCreate(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	name, _ := cmd.Flags().GetString("name")
	daysToExpire, _ := cmd.Flags().GetInt64("days-to-expire")
	expiresAt, _ := cmd.Flags().GetString("expires-at")
	projectID, _ := cmd.Flags().GetString("project-id")
	serviceAccountID, _ := cmd.Flags().GetString("service-account-id")
	policy, _ := cmd.Flags().GetString("policy")
	output, _ := cmd.Flags().GetString("output")

	return c.Create(cmd.Context(), APIKeysCreateInput{
		Name: name,
		DaysToExpire: Int64Flag{
			Set:   cmd.Flags().Changed("days-to-expire"),
			Value: daysToExpire,
		},
		ExpiresAt:        expiresAt,
		ProjectID:        projectID,
		ServiceAccountID: serviceAccountID,
		Policy:           policy,
		PolicyProvided:   cmd.Flags().Changed("policy"),
		Output:           output,
	})
}

func runAPIKeysList(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	limit, _ := cmd.Flags().GetInt("limit")
	offset, _ := cmd.Flags().GetInt("offset")
	name, _ := cmd.Flags().GetString("name")
	query, _ := cmd.Flags().GetString("query")
	status, _ := cmd.Flags().GetString("status")
	createdBy, _ := cmd.Flags().GetString("created-by")
	projectID, _ := cmd.Flags().GetString("project-id")
	serviceAccountID, _ := cmd.Flags().GetString("service-account-id")
	principalType, _ := cmd.Flags().GetString("principal-type")
	includeDeleted, _ := cmd.Flags().GetBool("include-deleted")
	sortBy, _ := cmd.Flags().GetString("sort-by")
	sortDirection, _ := cmd.Flags().GetString("sort-direction")
	output, _ := cmd.Flags().GetString("output")
	return c.List(cmd.Context(), APIKeysListInput{
		Limit:              limit,
		Offset:             offset,
		Name:               name,
		Query:              query,
		Status:             status,
		CreatedBy:          createdBy,
		ProjectID:          projectID,
		ServiceAccountID:   serviceAccountID,
		PrincipalType:      principalType,
		SourceIPRestricted: readBoolFlag(cmd.Flags(), "source-ip-restricted"),
		IncludeDeleted:     includeDeleted,
		SortBy:             sortBy,
		SortDirection:      sortDirection,
		Output:             output,
	})
}

func runAPIKeysGet(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	output, _ := cmd.Flags().GetString("output")
	includeDeleted, _ := cmd.Flags().GetBool("include-deleted")
	return c.Get(cmd.Context(), APIKeysGetInput{ID: args[0], IncludeDeleted: includeDeleted, Output: output})
}

func runAPIKeysRotate(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	daysToExpire, _ := cmd.Flags().GetInt64("days-to-expire")
	expireInDays, _ := cmd.Flags().GetInt64("expire-in-days")
	skip, _ := cmd.Flags().GetBool("yes")
	output, _ := cmd.Flags().GetString("output")
	return c.Rotate(cmd.Context(), APIKeysRotateInput{
		ID:           args[0],
		DaysToExpire: Int64Flag{Set: cmd.Flags().Changed("days-to-expire"), Value: daysToExpire},
		ExpireInDays: Int64Flag{Set: cmd.Flags().Changed("expire-in-days"), Value: expireInDays},
		SkipConfirm:  skip,
		Output:       output,
	})
}

func runAPIKeysUpdate(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	name, _ := cmd.Flags().GetString("name")
	policy, _ := cmd.Flags().GetString("policy")
	output, _ := cmd.Flags().GetString("output")
	var sourceNetworks []string
	if cmd.Flags().Changed("source-networks") {
		sourceNetworks, _ = cmd.Flags().GetStringSlice("source-networks")
	}
	return c.Update(cmd.Context(), APIKeysUpdateInput{
		ID:             args[0],
		Name:           name,
		NameProvided:   cmd.Flags().Changed("name"),
		Policy:         policy,
		PolicyProvided: cmd.Flags().Changed("policy"),
		SourceNetworks: sourceNetworks,
		Output:         output,
	})
}

func runAPIKeysDelete(cmd *cobra.Command, args []string) error {
	c := getAPIKeysHandler(cmd)
	skip, _ := cmd.Flags().GetBool("yes")
	return c.Delete(cmd.Context(), APIKeysDeleteInput{ID: args[0], SkipConfirm: skip})
}

var apiKeysCmd = &cobra.Command{
	Use:     "api-keys",
	Aliases: []string{"api-key", "apikeys", "apikey"},
	Short:   "Manage API keys",
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

const apiKeyPolicyActionsHelp = `In --policy, browsers:* selects all browser actions, *:delete selects all delete
actions applicable to the resource, and *:* selects all applicable actions.
Wildcards must replace a whole component: brow*:use and a bare * are invalid.
The stored policy contains only the concrete actions, so it does not grant actions
added later. List api_keys:issue_beyond_expiry explicitly if needed. Wildcard actions
are not accepted in workload identity rules or deployment runtime policies.`

var apiKeysCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a personal or service-account API key",
	Long: `Create a personal API key, or link a key to an organization-owned service account.

By default the new key is org-wide. Use --project-id to scope it to a project; the
global --project flag only scopes this CLI request. Service-account keys require
organization-administrator access plus --service-account-id, --project-id, and a
non-empty --policy.

A policy restricts the key to its listed actions and resources. Each statement may
include a source_ip condition whose values are CIDR networks. Requests from outside
those networks are rejected even if the key secret is valid.

If your organization restricts new personal keys to their source IP, the key
can only be used from the address you create it from, with or without a policy.
Use 'kernel api-keys update --source-networks' to replace or remove this separate
restriction.

` + apiKeyPolicyActionsHelp,
	Args: cobra.NoArgs,
	RunE: runAPIKeysCreate,
}

var apiKeysListCmd = &cobra.Command{
	Use:   "list",
	Short: "List API keys",
	Long: `List API keys. By default only non-deleted, non-expired keys are returned;
use --status expired, deleted, or all for other lifecycle states.

Use --source-ip-restricted to show only keys with a network restriction or a
policy that limits every statement by source IP. Use --source-ip-restricted=false
for keys usable from any network, or omit the flag to include both.

Last-used timestamps are accurate to within about 20 minutes; '-' means no use
has been recorded since tracking began.`,
	Args: cobra.NoArgs,
	RunE: runAPIKeysList,
}

var apiKeysGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get an API key",
	Long:  "Get an API key. The last-used timestamp is accurate to within about 20 minutes; '-' means no use has been recorded since tracking began.",
	Args:  cobra.ExactArgs(1),
	RunE:  runAPIKeysGet,
}

var apiKeysUpdateCmd = &cobra.Command{
	Use:   "update <id>",
	Short: "Update an API key's name, policy, or source networks",
	Long: `Update an API key without rotating its credential.

--name renames the key. A present --policy fully replaces its current permissions,
including source_ip conditions, and applies to new requests within the authorization
cache. Requests outside allowed CIDR networks are rejected and recorded in the audit
log with the client address. Renaming requires api_keys:write; replacing
permissions requires api_keys:set_policy.

--source-networks replaces the CIDR networks the key can be used from, separately
from any policy. Omit the flag to leave the restriction unchanged. Pass
--source-networks="" to remove it without changing the policy. Changing or removing
these networks requires api_keys:set_policy.

` + apiKeyPolicyActionsHelp,
	Args: cobra.ExactArgs(1),
	RunE: runAPIKeysUpdate,
}

var apiKeysRotateCmd = &cobra.Command{
	Use:   "rotate <id>",
	Short: "Rotate an API key",
	Long:  "Issue a replacement API key. The rotated key keeps working for a grace period (7 days by default) so callers can migrate. Use --expire-in-days 0 to expire it immediately; browser sessions attributed to the old key then end asynchronously and unsaved profile changes are discarded. Grace-period and natural expiry do not end existing browser sessions. If immediate cleanup cannot be scheduled, the rotation is not completed. Service-account keys retain their service principal and policy; the rotating administrator is recorded separately for audit.",
	Args:  cobra.ExactArgs(1),
	RunE:  runAPIKeysRotate,
}

var apiKeysDeleteCmd = &cobra.Command{
	Use:   "delete <id>",
	Short: "Delete an API key",
	Long:  "Delete an API key and asynchronously end browser sessions attributed to it, discarding unsaved profile changes. A key cannot delete itself; use a different key. If browser cleanup cannot be scheduled, the key is not deleted.",
	Args:  cobra.ExactArgs(1),
	RunE:  runAPIKeysDelete,
}

func init() {
	addJSONOutputFlag(apiKeysCreateCmd)
	apiKeysCreateCmd.Flags().String("name", "", "API key name (required)")
	apiKeysCreateCmd.Flags().Int64("days-to-expire", 0, "Number of days until expiry (1-3650); omit for never; mutually exclusive with --expires-at")
	apiKeysCreateCmd.Flags().String("expires-at", "", "Exact future expiry time in RFC3339 format; cannot be later than the issuing credential's expiry; mutually exclusive with --days-to-expire")
	apiKeysCreateCmd.Flags().String("project-id", "", "Create a project-scoped API key for this project ID; required for service-account keys")
	apiKeysCreateCmd.Flags().String("service-account-id", "", "Link the key to this organization-owned service account; requires --project-id and --policy")
	apiKeysCreateCmd.Flags().String("policy", "", `JSON policy object; actions allow whole-component wildcards; statements may include {"condition":{"key":"source_ip","operator":"in","values":["203.0.113.0/24"]}}; unlisted access is denied`)
	apiKeysCreateCmd.MarkFlagsMutuallyExclusive("days-to-expire", "expires-at")
	_ = apiKeysCreateCmd.MarkFlagRequired("name")

	addJSONOutputFlag(apiKeysListCmd)
	apiKeysListCmd.Flags().Int("limit", 0, "Maximum number of results to return")
	apiKeysListCmd.Flags().Int("offset", 0, "Number of results to skip")
	apiKeysListCmd.Flags().String("name", "", "Filter by exact API key name (names are not unique, so several keys may match)")
	apiKeysListCmd.Flags().String("query", "", "Search API keys by name, creator, or project (identifiers and masked keys match by exact value or prefix)")
	apiKeysListCmd.Flags().String("status", "", "Filter by status: active (default), expired, deleted, or all")
	apiKeysListCmd.Flags().String("created-by", "", "Return only keys created by this user ID (the same person described by each key's created_by field)")
	apiKeysListCmd.Flags().String("project-id", "", "Return only keys scoped to this project ID; use 'org' for keys not scoped to a project")
	apiKeysListCmd.Flags().String("service-account-id", "", "Return only keys that belong to this service account")
	apiKeysListCmd.Flags().String("principal-type", "", "Return only keys acting as this principal type: user or service_account")
	apiKeysListCmd.Flags().Bool("source-ip-restricted", false, "Filter by source IP restriction: true for restricted keys, false for keys usable from any network; omit for both")
	apiKeysListCmd.Flags().Bool("include-deleted", false, "Deprecated: use --status all instead. Include soft-deleted API keys in the results")
	apiKeysListCmd.Flags().String("sort-by", "", "Sort by: created_at, name, expires_at, or last_used_at. Keys without an expiry sort last for expires_at; keys without recorded use sort last for last_used_at, in either direction")
	apiKeysListCmd.Flags().String("sort-direction", "", "Sort direction: asc or desc")

	addJSONOutputFlag(apiKeysGetCmd)
	apiKeysGetCmd.Flags().Bool("include-deleted", false, "Include soft-deleted API keys in the lookup")

	addJSONOutputFlag(apiKeysUpdateCmd)
	apiKeysUpdateCmd.Flags().String("name", "", "New API key name; omit to leave unchanged")
	apiKeysUpdateCmd.Flags().String("policy", "", "Replacement JSON policy; actions allow whole-component wildcards, and statements may include source_ip CIDR conditions")
	apiKeysUpdateCmd.Flags().StringSlice("source-networks", nil, `Replace the allowed source CIDR networks (repeat or comma-separated); pass --source-networks="" to remove the restriction`)
	apiKeysUpdateCmd.MarkFlagsOneRequired("name", "policy", "source-networks")

	addJSONOutputFlag(apiKeysRotateCmd)
	apiKeysRotateCmd.Flags().Int64("days-to-expire", 0, "Lifetime in days for the new key (1-3650); omit to reuse the rotated key's lifetime")
	apiKeysRotateCmd.Flags().Int64("expire-in-days", 0, "Grace period in days before the rotated key expires; 0 expires it immediately and asynchronously ends its browser sessions, omit for the default 7 days")
	apiKeysRotateCmd.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")

	apiKeysDeleteCmd.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")

	apiKeysCmd.AddCommand(apiKeysCreateCmd)
	apiKeysCmd.AddCommand(apiKeysListCmd)
	apiKeysCmd.AddCommand(apiKeysGetCmd)
	apiKeysCmd.AddCommand(apiKeysUpdateCmd)
	apiKeysCmd.AddCommand(apiKeysRotateCmd)
	apiKeysCmd.AddCommand(apiKeysDeleteCmd)

	rootCmd.AddCommand(apiKeysCmd)
}
