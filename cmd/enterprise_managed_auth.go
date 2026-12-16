package cmd

import (
	"fmt"
	"strings"

	"github.com/kernel/cli/pkg/interactive"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/packages/param"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const enterpriseManagedAuthAccessHelp = `Requires a signed-in organization administrator. API keys, OAuth access tokens
(including those from 'kernel login'), Enterprise Managed Auth access tokens,
and service accounts are not accepted.`

func init() {
	orgCmd.AddCommand(newEnterpriseManagedAuthCommand())
}

func newEnterpriseManagedAuthCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "enterprise-managed-auth",
		Short: "Manage the organization's trusted identity assertion issuers",
		Long:  "Manage Enterprise Managed Auth settings and trusted issuers.\n\n" + enterpriseManagedAuthAccessHelp,
	}
	get := &cobra.Command{
		Use:   "get",
		Short: "Get Enterprise Managed Auth settings",
		Long: `Show whether the organization accepts identity assertions from trusted issuers.
The organization ID is the tenant ID to give the issuer. An assertion that
specifies a tenant audience must match it. If Available is false, settings can
be prepared but no assertions are accepted yet.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.NoArgs,
		RunE: runEnterpriseManagedAuthGet,
	}
	update := &cobra.Command{
		Use:   "update --enabled=<true|false>",
		Short: "Turn Enterprise Managed Auth on or off",
		Long: `Use --enabled=true to turn on Enterprise Managed Auth, or --enabled=false to
turn it off. Turning it off ends all access tokens issued through it.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.NoArgs,
		RunE: runEnterpriseManagedAuthUpdate,
	}
	update.Flags().Bool("enabled", false, "Whether to accept identity assertions; explicitly set true or false (false ends all access tokens issued through Enterprise Managed Auth)")
	_ = update.MarkFlagRequired("enabled")
	addJSONOutputFlag(get)
	addJSONOutputFlag(update)

	connections := &cobra.Command{Use: "connections", Short: "View enterprise single sign-on connections"}
	listConnections := &cobra.Command{
		Use:   "list",
		Short: "List active enterprise single sign-on connections",
		Long: `List the organization's active enterprise single sign-on connections. Use a
connection ID from this list as --sso-connection-id to bind an idp issuer.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.NoArgs,
		RunE: runEnterpriseManagedAuthConnectionsList,
	}
	addJSONOutputFlag(listConnections)
	connections.AddCommand(listConnections)

	permissions := &cobra.Command{Use: "permissions", Short: "View the trusted issuer permission catalog"}
	getPermissions := &cobra.Command{
		Use:   "get",
		Short: "List the permissions a trusted issuer can grant",
		Long: `Show the policy option keys accepted by --member-policy-options and
--admin-policy-options. Organization-wide options require the issuer to use
--project-scope-mode=all_projects.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.NoArgs,
		RunE: runEnterpriseManagedAuthPermissionsGet,
	}
	addJSONOutputFlag(getPermissions)
	permissions.AddCommand(getPermissions)
	group.AddCommand(get, update, newEnterpriseManagedAuthIssuersCommand(), connections, permissions)
	return group
}

func runEnterpriseManagedAuthGet(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	res, err := client.EnterpriseManagedAuth.Get(cmd.Context())
	return printEnterpriseManagedAuthSettings(res, output, err)
}

func runEnterpriseManagedAuthUpdate(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	enabled, _ := cmd.Flags().GetBool("enabled")
	client := getKernelClient(cmd)
	res, err := client.EnterpriseManagedAuth.Update(cmd.Context(), kernel.EnterpriseManagedAuthUpdateParams{Enabled: enabled})
	return printEnterpriseManagedAuthSettings(res, output, err)
}

func printEnterpriseManagedAuthSettings(settings *kernel.EnterpriseManagedAuthSettings, output string, err error) error {
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if settings == nil {
		return fmt.Errorf("no Enterprise Managed Auth settings were returned")
	}
	if output == "json" {
		return util.PrintPrettyJSON(settings)
	}
	PrintTableNoPad(pterm.TableData{
		{"Field", "Value"},
		{"Organization ID (Tenant ID)", settings.OrgID},
		{"Enabled", fmt.Sprint(settings.Enabled)},
		{"Available", fmt.Sprint(settings.Available)},
		{"Updated At", util.FormatLocal(settings.UpdatedAt)},
	}, true)
	return nil
}

func runEnterpriseManagedAuthConnectionsList(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	res, err := client.EnterpriseManagedAuth.Connections.List(cmd.Context())
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var items []kernel.EnterpriseManagedAuthConnection
	if res != nil {
		items = *res
	}
	if output == "json" {
		return util.PrintPrettyJSONSlice(items)
	}
	if len(items) == 0 {
		pterm.Info.Println("No active enterprise single sign-on connections found")
		return nil
	}
	rows := pterm.TableData{{"Connection ID", "Name", "Protocol", "OIDC Issuer", "SAML Issuer"}}
	for _, c := range items {
		rows = append(rows, []string{c.SSOConnectionID, c.Name, string(c.SSOProtocol), util.OrDash(c.OidcIssuer), util.OrDash(c.SAMLIssuer)})
	}
	PrintTableNoPad(rows, true)
	return nil
}

func runEnterpriseManagedAuthPermissionsGet(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	catalog, err := client.EnterpriseManagedAuth.Permissions.Get(cmd.Context())
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if catalog == nil {
		return fmt.Errorf("no permission catalog was returned")
	}
	if output == "json" {
		return util.PrintPrettyJSON(catalog)
	}
	rows := pterm.TableData{{"Group", "Option Key", "Permission", "Default", "Requires", "Organization-wide"}}
	for _, group := range catalog.Groups {
		for _, option := range group.Options {
			rows = append(rows, []string{group.Title, option.Key, option.Label, fmt.Sprint(option.Default), util.OrDash(option.Requires), fmt.Sprint(group.Organization)})
		}
	}
	if len(rows) == 1 {
		pterm.Info.Println("No permission options found")
		return nil
	}
	PrintTableNoPad(rows, true)
	return nil
}

func newEnterpriseManagedAuthIssuersCommand() *cobra.Command {
	group := &cobra.Command{Use: "issuers", Short: "Manage trusted Enterprise Managed Auth issuers"}
	create := &cobra.Command{
		Use:   "create",
		Short: "Add a trusted identity assertion issuer",
		Long: `Trust an issuer of identity assertions. An issuer URL can be trusted by only one
organization. New issuers are disabled unless you set --enabled.

Use --issuer-kind=claude for a Claude organization at
https://identity.anthropic.com/issuers/<issuer-id>. Members are matched by
verified email. If --allowed-client-ids is omitted or empty for a Claude issuer,
only Claude's public client can present its assertions.

Use --issuer-kind=idp for other identity providers. Set --allowed-client-ids to
every client the issuer serves. With --sso-connection-id, members are matched
by the bound connection's single sign-on subject, never by email. Include
Claude's client ID if the issuer serves Claude. Without a connection, members
are matched by verified email and only confidential clients may be listed.

If SSO Index Started is false, use 'issuers update' with the same SSO flags to
retry indexing.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.NoArgs,
		RunE: runEnterpriseManagedAuthIssuersCreate,
	}
	create.Flags().String("issuer-kind", "", "Identity assertion issuer type: claude or idp")
	create.Flags().String("issuer-url", "", "Exact issuer URL from its identity assertions (1-2048 characters)")
	addEnterpriseIssuerFlags(create)
	for _, flag := range []string{"name", "issuer-kind", "issuer-url", "project-scope-mode"} {
		_ = create.MarkFlagRequired(flag)
	}

	get := &cobra.Command{
		Use:   "get <id>",
		Short: "Get a trusted issuer by ID",
		Long:  "Get a trusted issuer's configuration and security version.\n\n" + enterpriseManagedAuthAccessHelp,
		Args:  cobra.ExactArgs(1),
		RunE:  runEnterpriseManagedAuthIssuersGet,
	}
	addJSONOutputFlag(get)

	update := &cobra.Command{
		Use:   "update <id> --expected-version <version>",
		Short: "Update a trusted issuer's configuration",
		Long: `Update the specified issuer without changing omitted settings. Use the Security
Version from 'kernel org enterprise-managed-auth issuers get' as --expected-version.
If the issuer has changed since, the update is refused.

Any change other than its name ends the issuer's access tokens. To disable an
issuer without rechecking its project or enterprise connection or starting
single sign-on user indexing, set --enabled=false with no other changes.
Use --clear-admin-policy-options to restore the member policy for administrators,
--clear-selected-project-id when switching away from selected_project, and
--clear-sso to unbind the enterprise connection. Set --jit-project-auto-create=false
when switching away from per_user_project.

If SSO Index Started is false, the issuer was saved but indexing could not be
started. Update the issuer with the SSO flags again to retry.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.ExactArgs(1),
		RunE: runEnterpriseManagedAuthIssuersUpdate,
	}
	addEnterpriseIssuerFlags(update)
	update.Flags().Int64("expected-version", 0, "Current issuer security version (at least 1); the update fails if it has changed")
	_ = update.MarkFlagRequired("expected-version")
	update.Flags().Bool("clear-admin-policy-options", false, "Remove the administrator policy override so administrators receive the member policy")
	update.Flags().Bool("clear-selected-project-id", false, "Clear the selected project when switching away from selected_project")
	update.Flags().Bool("clear-sso", false, "Unbind the enterprise single sign-on connection")
	update.MarkFlagsMutuallyExclusive("admin-policy-options", "clear-admin-policy-options")
	update.MarkFlagsMutuallyExclusive("selected-project-id", "clear-selected-project-id")
	for _, flag := range []string{"sso-connection-id", "saml-nameid-format", "saml-name-qualifier", "saml-sp-name-qualifier"} {
		update.MarkFlagsMutuallyExclusive(flag, "clear-sso")
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List trusted issuers",
		Long:  "List trusted issuers, oldest first.\n\n" + enterpriseManagedAuthAccessHelp,
		Args:  cobra.NoArgs,
		RunE:  runEnterpriseManagedAuthIssuersList,
	}
	list.Flags().Int("page", 1, "Page number (1-based)")
	list.Flags().Int("per-page", 20, "Items per page (maximum 99)")
	addJSONOutputFlag(list)
	list.Flags().Lookup("output").Usage = "Output format: json for issuer records and page metadata"

	deleteIssuer := &cobra.Command{
		Use:   "delete <id>",
		Short: "Remove a trusted issuer",
		Long: `Stop trusting the issuer, end the access tokens issued through it, and free its
URL for other organizations to use.

` + enterpriseManagedAuthAccessHelp,
		Args: cobra.ExactArgs(1),
		RunE: runEnterpriseManagedAuthIssuersDelete,
	}
	deleteIssuer.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")
	group.AddCommand(create, get, update, list, deleteIssuer)
	return group
}

func addEnterpriseIssuerFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.String("name", "", "Issuer name (1-128 characters)")
	flags.Bool("enabled", false, "Whether to accept assertions from this issuer")
	flags.String("project-scope-mode", "", "Token scope: selected_project (one project), all_projects (includes future projects), or per_user_project (the member's personal project)")
	flags.String("selected-project-id", "", "Project ID for selected_project scope")
	flags.Bool("jit-project-auto-create", false, "Create the member's personal project on first use (per_user_project only; off by default on create)")
	flags.StringSlice("allowed-client-ids", nil, "Client IDs allowed to present assertions (up to 16, 1-2048 characters each; repeat or comma-separate)")
	flags.StringSlice("member-policy-options", nil, "Permission option keys granted to members (repeat or comma-separate); new issuers default to viewing and using project resources")
	flags.StringSlice("admin-policy-options", nil, "Permission option keys granted to administrators instead of the member policy (repeat or comma-separate)")
	flags.String("sso-connection-id", "", "Bind an idp issuer to an active enterprise single sign-on connection (1-128 characters); see 'kernel org enterprise-managed-auth connections list'")
	flags.String("saml-nameid-format", "", "SAML NameID format (required for SAML connections, at most 255 characters); transient formats are not accepted")
	flags.String("saml-name-qualifier", "", "NameQualifier the SAML provider sends, if any (at most 1024 characters)")
	flags.String("saml-sp-name-qualifier", "", "SPNameQualifier the SAML provider sends, if any (at most 1024 characters)")
	addJSONOutputFlag(cmd)
}

type enterpriseIssuerOptions struct {
	name, selectedProjectID    param.Opt[string]
	enabled, autoCreateProject param.Opt[bool]
	projectScope               kernel.EnterpriseManagedAuthProjectScopeMode
	adminPolicy, memberPolicy  []string
	allowedClientIDs           []string
	sso                        kernel.EnterpriseManagedAuthSSOConfigParam
}

func readEnterpriseIssuerOptions(flags *pflag.FlagSet) (opts enterpriseIssuerOptions, err error) {
	stringOpt := func(name string) param.Opt[string] {
		if !flags.Changed(name) {
			return param.Opt[string]{}
		}
		value, _ := flags.GetString(name)
		return kernel.Opt(value)
	}
	slice := func(name string) []string {
		if !flags.Changed(name) {
			return nil
		}
		value, _ := flags.GetStringSlice(name)
		return value
	}
	opts.name = stringOpt("name")
	if opts.name.Valid() && opts.name.Value == "" {
		return opts, fmt.Errorf("issuer name must not be empty")
	}
	opts.selectedProjectID = stringOpt("selected-project-id")
	if flag := readBoolFlag(flags, "enabled"); flag.Set {
		opts.enabled = kernel.Opt(flag.Value)
	}
	if flag := readBoolFlag(flags, "jit-project-auto-create"); flag.Set {
		opts.autoCreateProject = kernel.Opt(flag.Value)
	}
	if scope := stringOpt("project-scope-mode"); scope.Valid() {
		opts.projectScope = kernel.EnterpriseManagedAuthProjectScopeMode(scope.Value)
		switch opts.projectScope {
		case kernel.EnterpriseManagedAuthProjectScopeModeSelectedProject,
			kernel.EnterpriseManagedAuthProjectScopeModeAllProjects,
			kernel.EnterpriseManagedAuthProjectScopeModePerUserProject:
		default:
			return opts, fmt.Errorf("invalid --project-scope-mode %q: use selected_project, all_projects, or per_user_project", scope.Value)
		}
	}
	opts.adminPolicy = slice("admin-policy-options")
	opts.memberPolicy = slice("member-policy-options")
	opts.allowedClientIDs = slice("allowed-client-ids")
	connectionID := stringOpt("sso-connection-id")
	if connectionID.Valid() || flags.Changed("saml-nameid-format") || flags.Changed("saml-name-qualifier") || flags.Changed("saml-sp-name-qualifier") {
		if connectionID.Value == "" {
			return opts, fmt.Errorf("provide a non-empty --sso-connection-id to configure single sign-on")
		}
		opts.sso = kernel.EnterpriseManagedAuthSSOConfigParam{
			SSOConnectionID:     connectionID.Value,
			SAMLNameidFormat:    stringOpt("saml-nameid-format"),
			SAMLNameQualifier:   stringOpt("saml-name-qualifier"),
			SAMLSpNameQualifier: stringOpt("saml-sp-name-qualifier"),
		}
	}
	return opts, nil
}

func runEnterpriseManagedAuthIssuersCreate(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	opts, err := readEnterpriseIssuerOptions(cmd.Flags())
	if err != nil {
		return err
	}
	kind, _ := cmd.Flags().GetString("issuer-kind")
	issuerKind := kernel.EnterpriseManagedAuthIssuerKind(kind)
	switch issuerKind {
	case kernel.EnterpriseManagedAuthIssuerKindClaude, kernel.EnterpriseManagedAuthIssuerKindIdp:
	default:
		return fmt.Errorf("invalid --issuer-kind %q: use claude or idp", kind)
	}
	url, _ := cmd.Flags().GetString("issuer-url")
	if url == "" {
		return fmt.Errorf("issuer URL must not be empty")
	}
	if opts.projectScope == kernel.EnterpriseManagedAuthProjectScopeModeSelectedProject && opts.selectedProjectID.Value == "" {
		return fmt.Errorf("provide --selected-project-id for selected_project scope")
	}
	if issuerKind == kernel.EnterpriseManagedAuthIssuerKindIdp && len(opts.allowedClientIDs) == 0 {
		return fmt.Errorf("provide --allowed-client-ids for an idp issuer")
	}
	client := getKernelClient(cmd)
	issuer, err := client.EnterpriseManagedAuth.Issuers.New(cmd.Context(), kernel.EnterpriseManagedAuthIssuerNewParams{
		IssuerKind:           issuerKind,
		IssuerURL:            url,
		Name:                 opts.name.Value,
		ProjectScopeMode:     opts.projectScope,
		Enabled:              opts.enabled,
		JitProjectAutoCreate: opts.autoCreateProject,
		SelectedProjectID:    opts.selectedProjectID,
		AdminPolicyOptions:   opts.adminPolicy,
		AllowedClientIDs:     opts.allowedClientIDs,
		MemberPolicyOptions:  opts.memberPolicy,
		SSO:                  opts.sso,
	})
	return printEnterpriseManagedAuthIssuer(issuer, output, err)
}

func runEnterpriseManagedAuthIssuersGet(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	issuer, err := client.EnterpriseManagedAuth.Issuers.Get(cmd.Context(), args[0])
	return printEnterpriseManagedAuthIssuer(issuer, output, err)
}

func runEnterpriseManagedAuthIssuersUpdate(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	version, _ := cmd.Flags().GetInt64("expected-version")
	if version < 1 {
		return fmt.Errorf("invalid --expected-version: must be at least 1")
	}
	opts, err := readEnterpriseIssuerOptions(cmd.Flags())
	if err != nil {
		return err
	}
	params := kernel.EnterpriseManagedAuthIssuerUpdateParams{
		ExpectedVersion:      version,
		Name:                 opts.name,
		ProjectScopeMode:     opts.projectScope,
		Enabled:              opts.enabled,
		JitProjectAutoCreate: opts.autoCreateProject,
		SelectedProjectID:    opts.selectedProjectID,
		AdminPolicyOptions:   opts.adminPolicy,
		AllowedClientIDs:     opts.allowedClientIDs,
		MemberPolicyOptions:  opts.memberPolicy,
		SSO:                  opts.sso,
	}
	if clear, _ := cmd.Flags().GetBool("clear-admin-policy-options"); clear {
		params.AdminPolicyOptions = param.NullSlice[[]string]()
	}
	if clear, _ := cmd.Flags().GetBool("clear-selected-project-id"); clear {
		params.SelectedProjectID = param.Null[string]()
	}
	if clear, _ := cmd.Flags().GetBool("clear-sso"); clear {
		params.SSO = param.NullStruct[kernel.EnterpriseManagedAuthSSOConfigParam]()
	}
	client := getKernelClient(cmd)
	issuer, err := client.EnterpriseManagedAuth.Issuers.Update(cmd.Context(), args[0], params)
	return printEnterpriseManagedAuthIssuer(issuer, output, err)
}

func printEnterpriseManagedAuthIssuer(issuer *kernel.EnterpriseManagedAuthIssuer, output string, err error) error {
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if issuer == nil {
		return fmt.Errorf("no trusted issuer was returned")
	}
	if output == "json" {
		return util.PrintPrettyJSON(issuer)
	}
	rows := pterm.TableData{
		{"Field", "Value"},
		{"ID", issuer.ID},
		{"Name", issuer.Name},
		{"Kind", string(issuer.IssuerKind)},
		{"Issuer URL", issuer.IssuerURL},
		{"Enabled", fmt.Sprint(issuer.Enabled)},
		{"Allowed Client IDs", util.OrDash(strings.Join(issuer.AllowedClientIDs, ", "))},
		{"Member Policy Options", util.OrDash(strings.Join(issuer.MemberPolicyOptions, ", "))},
		{"Project Scope", string(issuer.ProjectScopeMode)},
		{"Selected Project ID", util.OrDash(issuer.SelectedProjectID)},
		{"Create Personal Project on First Use", fmt.Sprint(issuer.JitProjectAutoCreate)},
		{"Security Version", fmt.Sprint(issuer.SecurityVersion)},
		{"Updated At", util.FormatLocal(issuer.UpdatedAt)},
	}
	if issuer.JSON.AdminPolicyOptions.Valid() {
		rows = append(rows, []string{"Administrator Policy Options", util.OrDash(strings.Join(issuer.AdminPolicyOptions, ", "))})
	} else {
		rows = append(rows, []string{"Administrator Policy Options", "Same as members"})
	}
	if sso := issuer.SSO; sso.SSOConnectionID != "" {
		rows = append(rows, []string{"SSO Connection ID", sso.SSOConnectionID}, []string{"SSO Protocol", string(sso.SSOProtocol)})
		for _, row := range [][]string{
			{"OIDC Issuer", sso.OidcIssuer},
			{"SAML Issuer", sso.SAMLIssuer},
			{"SAML NameID Format", sso.SAMLNameidFormat},
			{"SAML NameQualifier", sso.SAMLNameQualifier},
			{"SAML SPNameQualifier", sso.SAMLSpNameQualifier},
		} {
			if row[1] != "" {
				rows = append(rows, row)
			}
		}
	}
	if issuer.JSON.SSOIndexStarted.Valid() {
		rows = append(rows, []string{"SSO Index Started", fmt.Sprint(issuer.SSOIndexStarted)})
	}
	if issuer.Problem != "" {
		rows = append(rows, []string{"Problem", string(issuer.Problem)})
	}
	PrintTableNoPad(rows, true)
	return nil
}

type enterpriseManagedAuthIssuerListInput struct {
	Page, PerPage int
	Output        string
}

func runEnterpriseManagedAuthIssuersList(cmd *cobra.Command, args []string) error {
	var in enterpriseManagedAuthIssuerListInput
	in.Page, _ = cmd.Flags().GetInt("page")
	in.PerPage, _ = cmd.Flags().GetInt("per-page")
	in.Output, _ = cmd.Flags().GetString("output")
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Page <= 0 {
		in.Page = 1
	}
	if in.PerPage <= 0 {
		in.PerPage = 20
	}
	if in.PerPage > 99 {
		return fmt.Errorf("invalid --per-page: must be at most 99")
	}
	client := getKernelClient(cmd)
	page, err := client.EnterpriseManagedAuth.Issuers.List(cmd.Context(), kernel.EnterpriseManagedAuthIssuerListParams{
		Limit:  kernel.Opt(int64(in.PerPage + 1)),
		Offset: kernel.Opt(int64(in.Page-1) * int64(in.PerPage)),
	})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var items []kernel.EnterpriseManagedAuthIssuer
	if page != nil {
		items = page.Items
	}
	hasMore := len(items) > in.PerPage
	if hasMore {
		items = items[:in.PerPage]
	}
	if in.Output == "json" {
		return util.PrintPageJSON(items, in.Page, in.PerPage, hasMore)
	}
	if len(items) == 0 {
		pterm.Info.Println("No trusted issuers found")
	} else {
		rows := pterm.TableData{{"ID", "Name", "Kind", "Issuer URL", "Enabled", "Security Version"}}
		for _, issuer := range items {
			rows = append(rows, []string{issuer.ID, issuer.Name, string(issuer.IssuerKind), issuer.IssuerURL, fmt.Sprint(issuer.Enabled), fmt.Sprint(issuer.SecurityVersion)})
		}
		PrintTableNoPad(rows, true)
	}
	next := fmt.Sprintf("kernel org enterprise-managed-auth issuers list --page %d --per-page %d", in.Page+1, in.PerPage)
	printListPaginationFooter(in.Page, in.PerPage, len(items), hasMore, next)
	return nil
}

func runEnterpriseManagedAuthIssuersDelete(cmd *cobra.Command, args []string) error {
	id := args[0]
	yes, _ := cmd.Flags().GetBool("yes")
	if !yes {
		ok, err := interactive.Confirm(fmt.Sprintf("delete trusted issuer %q", id),
			fmt.Sprintf("Delete trusted issuer %q and end the access tokens issued through it?", id))
		if err != nil {
			return err
		}
		if !ok {
			pterm.Info.Println("Delete cancelled")
			return nil
		}
	}
	client := getKernelClient(cmd)
	if err := client.EnterpriseManagedAuth.Issuers.Delete(cmd.Context(), id); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	pterm.Success.Printf("Removed trusted issuer: %s\n", id)
	return nil
}
