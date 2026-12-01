package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/kernel/cli/pkg/interactive"
	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/pterm/pterm"
	"github.com/samber/lo"
	"github.com/spf13/cobra"
)

var deployDeleteCmd = &cobra.Command{
	Use:   "delete <deployment_id>",
	Short: "Delete a deployment",
	Long:  "Stops a running deployment and marks it for deletion. If already stopped or failed, deletes immediately.",
	Args:  cobra.ExactArgs(1),
	RunE:  runDeployDelete,
}

var deployGetCmd = &cobra.Command{
	Use:   "get <deployment_id>",
	Short: "Get a deployment",
	Long:  "Retrieve detailed information about a deployment.",
	Args:  cobra.ExactArgs(1),
	RunE:  runDeployGet,
}

var deployLogsCmd = &cobra.Command{
	Use:   "logs <deployment_id>",
	Short: "Stream logs for a deployment",
	Args:  cobra.ExactArgs(1),
	RunE:  runDeployLogs,
}

var deployHistoryCmd = &cobra.Command{
	Use:   "history [app_name]",
	Short: "Show deployment history",
	Args:  cobra.RangeArgs(0, 1),
	RunE:  runDeployHistory,
}

const deployRuntimePolicyHelp = `Use --runtime-policy with a JSON policy to set permissions for the API key injected
into each invocation. This requires scoped deployments to be enabled. Grants must
stay within the deployment's project and, if your credential has a policy, within
its permissions. Use exact action names and existing IDs when naming specific
resources. For runtime callbacks, include an invocations:write statement on
projects/<project-id>/*. This grant is not added automatically. Do not include
api_keys:issue_beyond_expiry.

If you omit --runtime-policy and your credential has a policy, the runtime key gets
project-wide invocations:write and any of browsers:create, browsers:use, and
browsers:delete that the caller holds, also project-wide. For callback-only access,
pass a policy with just the invocations:write grant. If your credential has no
policy, omitting --runtime-policy keeps an unrestricted runtime key.
The policy outlives the deploying credential. Each invocation gets a fresh key
valid for 65 minutes from issuance. Scoped invokers must have permissions that
cover the runtime policy.`

var deployCmd = &cobra.Command{
	Use:   "deploy <entrypoint>",
	Short: "Deploy a Kernel application",
	Long:  "Deploy a Kernel application from a local entrypoint.\n\n" + deployRuntimePolicyHelp,
	Args:  cobra.ExactArgs(1),
	RunE:  runDeploy,
}

var deployGithubCmd = &cobra.Command{
	Use:   "github",
	Short: "Deploy from a GitHub repository",
	Long:  "Deploy a Kernel application from a GitHub repository.\n\n" + deployRuntimePolicyHelp,
	Args:  cobra.NoArgs,
	RunE:  runDeployGithub,
}

func addDeployFlags(cmd *cobra.Command, defaultRegion string) {
	cmd.Flags().String("version", "latest", "Specify a version for the app (default: latest)")
	cmd.Flags().Bool("force", false, "Allow overwrite of an existing version with the same name")
	cmd.Flags().String("region", defaultRegion, "Deployment region (currently only aws.us-east-1a)")
	cmd.Flags().StringArrayP("env", "e", []string{}, "Set environment variables (e.g., KEY=value). May be specified multiple times")
	cmd.Flags().StringArray("env-file", []string{}, "Read environment variables from a file (.env format). May be specified multiple times")
	cmd.Flags().StringP("output", "o", "", "Output format: json for JSONL streaming output")
	cmd.Flags().String("runtime-policy", "", "JSON allow policy for each invocation's injected API key (requires scoped deployments; see command help)")
}

func init() {
	addDeployFlags(deployCmd, "")

	// Subcommands under deploy
	addJSONOutputFlag(deployGetCmd)
	deployCmd.AddCommand(deployGetCmd)

	deployLogsCmd.Flags().BoolP("follow", "f", false, "Follow logs in real-time (stream continuously)")
	deployLogsCmd.Flags().StringP("since", "s", "", "How far back to retrieve logs. Supports duration formats: ns, us, ms, s, m, h (e.g., 5m, 2h, 1h30m). Note: 'd' not supported; use hours instead. Can also specify timestamps: 2006-01-02, 2006-01-02T15:04, 2006-01-02T15:04:05, 2006-01-02T15:04:05.000. Max lookback ~167h.")
	deployLogsCmd.Flags().BoolP("with-timestamps", "t", false, "Include timestamps in each log line")
	deployCmd.AddCommand(deployLogsCmd)

	deployDeleteCmd.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")
	deployCmd.AddCommand(deployDeleteCmd)

	deployHistoryCmd.Flags().Int("limit", 20, "Max deployments to return (default 20)")
	deployHistoryCmd.Flags().Int("per-page", 20, "Items per page (alias of --limit)")
	deployHistoryCmd.Flags().Int("page", 1, "Page number (1-based)")
	deployHistoryCmd.Flags().String("app-version", "", "Filter by application version (requires app_name)")
	deployHistoryCmd.Flags().String("query", "", "Search deployments by ID or app name")
	addJSONOutputFlag(deployHistoryCmd)
	deployCmd.AddCommand(deployHistoryCmd)

	// Flags for GitHub deploy
	deployGithubCmd.Flags().String("url", "", "GitHub repository URL (e.g., https://github.com/org/repo)")
	deployGithubCmd.Flags().String("ref", "", "Git ref to deploy (branch, tag, or commit SHA)")
	deployGithubCmd.Flags().String("entrypoint", "", "Entrypoint within the repo/path (e.g., src/index.ts)")
	deployGithubCmd.Flags().String("path", "", "Optional subdirectory within the repo (e.g., apps/api)")
	deployGithubCmd.Flags().String("github-token", "", "GitHub token for private repositories (PAT or installation access token)")
	addDeployFlags(deployGithubCmd, string(kernel.DeploymentNewParamsRegionAwsUsEast1a))
	_ = deployGithubCmd.MarkFlagRequired("url")
	_ = deployGithubCmd.MarkFlagRequired("ref")
	_ = deployGithubCmd.MarkFlagRequired("entrypoint")
	deployCmd.AddCommand(deployGithubCmd)
}

// reservedDeployEnvVars are set by the platform on every deployment; a
// user-supplied value is overridden and ignored. Mirrors the reserved set in
// the API's deploy activity.
var reservedDeployEnvVars = []string{"KERNEL_API_KEY", "ENTRYPOINT_RELPATH"}

// warnReservedEnvVars notifies the user when a supplied env var is reserved and
// will be ignored, so a silently-dropped value doesn't surprise them later.
func warnReservedEnvVars(envVars map[string]string) {
	for _, k := range reservedDeployEnvVars {
		if _, ok := envVars[k]; ok {
			pterm.Warning.Printfln("%s is reserved by Kernel and will be ignored (Kernel sets it automatically). Use a different variable name if you need your own value.", k)
		}
	}
}

func deploymentParamsFromFlags(cmd *cobra.Command) (kernel.DeploymentNewParams, error) {
	version, _ := cmd.Flags().GetString("version")
	if version == "" {
		version = "latest"
	}
	force, _ := cmd.Flags().GetBool("force")
	region, _ := cmd.Flags().GetString("region")
	params := kernel.DeploymentNewParams{
		Version: kernel.Opt(version),
		Force:   kernel.Opt(force),
		EnvVars: make(map[string]string),
	}
	if region != "" {
		if region != string(kernel.DeploymentNewParamsRegionAwsUsEast1a) {
			return params, fmt.Errorf("invalid --region value: %s (must be %s)", region, kernel.DeploymentNewParamsRegionAwsUsEast1a)
		}
		params.Region = kernel.DeploymentNewParamsRegionAwsUsEast1a
	}
	if cmd.Flags().Changed("runtime-policy") {
		raw, _ := cmd.Flags().GetString("runtime-policy")
		policy, err := parseAPIKeyPolicy[kernel.DeploymentNewParamsRuntimePolicy](raw, "runtime-policy")
		if err != nil {
			return params, err
		}
		params.RuntimePolicy = policy
	}

	envPairs, _ := cmd.Flags().GetStringArray("env")
	envFiles, _ := cmd.Flags().GetStringArray("env-file")
	// Load files first so explicit --env entries take precedence.
	for _, envFile := range envFiles {
		fileVars, err := godotenv.Read(envFile)
		if err != nil {
			return params, fmt.Errorf("failed to read env file %s: %w", envFile, err)
		}
		for k, v := range fileVars {
			params.EnvVars[k] = v
		}
	}
	for _, kv := range envPairs {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			return params, fmt.Errorf("invalid env variable format: %s (expected KEY=value)", kv)
		}
		params.EnvVars[key] = value
	}
	return params, nil
}

func runDeployGithub(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	params, err := deploymentParamsFromFlags(cmd)
	if err != nil {
		return err
	}

	if params.Region == "" {
		params.Region = kernel.DeploymentNewParamsRegionAwsUsEast1a
	}
	repoURL, _ := cmd.Flags().GetString("url")
	ref, _ := cmd.Flags().GetString("ref")
	entrypoint, _ := cmd.Flags().GetString("entrypoint")
	subpath, _ := cmd.Flags().GetString("path")
	ghToken, _ := cmd.Flags().GetString("github-token")
	params.Source = kernel.DeploymentNewParamsSource{
		Type:       "github",
		URL:        repoURL,
		Ref:        ref,
		Entrypoint: entrypoint,
	}
	if strings.TrimSpace(subpath) != "" {
		params.Source.Path = kernel.String(subpath)
	}
	if strings.TrimSpace(ghToken) != "" {
		params.Source.Auth = kernel.DeploymentNewParamsSourceAuth{Method: "github_token", Token: ghToken}
	}

	if output != "json" {
		warnReservedEnvVars(params.EnvVars)
		pterm.Info.Println("Deploying from GitHub source...")
	}
	startTime := time.Now()
	resp, err := client.Deployments.New(cmd.Context(), params, option.WithMaxRetries(0))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	return followDeployment(cmd.Context(), client, resp.ID, startTime, output, option.WithMaxRetries(0))
}

func runDeploy(cmd *cobra.Command, args []string) error {
	startTime := time.Now()
	client := getKernelClient(cmd)
	entrypoint := args[0]
	output, _ := cmd.Flags().GetString("output")

	if err := validateJSONOutput(output); err != nil {
		return err
	}
	params, err := deploymentParamsFromFlags(cmd)
	if err != nil {
		return err
	}
	resolvedEntrypoint, err := filepath.Abs(entrypoint)
	if err != nil {
		return fmt.Errorf("failed to resolve entrypoint: %w", err)
	}
	if _, err := os.Stat(resolvedEntrypoint); err != nil {
		return fmt.Errorf("entrypoint %s does not exist", resolvedEntrypoint)
	}

	sourceDir := filepath.Dir(resolvedEntrypoint)
	var spinner *pterm.SpinnerPrinter
	if output != "json" {
		spinner, _ = pterm.DefaultSpinner.Start("Compressing files...")
	}
	tmpFile := filepath.Join(os.TempDir(), fmt.Sprintf("kernel_%d.zip", time.Now().UnixNano()))
	logger.Debug("compressing files", logger.Args("sourceDir", sourceDir, "tmpFile", tmpFile))
	if err := util.ZipDirectory(sourceDir, tmpFile, nil); err != nil {
		if spinner != nil {
			spinner.Fail("Failed to compress files")
		}
		return err
	}
	if spinner != nil {
		spinner.Success("Compressed files")
	}
	defer os.Remove(tmpFile)

	// make io.Reader from tmpFile
	file, err := os.Open(tmpFile)
	if err != nil {
		return fmt.Errorf("failed to open tmpFile: %w", err)
	}
	defer file.Close()

	params.File = file
	params.EntrypointRelPath = kernel.String(filepath.Base(resolvedEntrypoint))
	logger.Debug("deploying app", logger.Args("version", params.Version.Value, "force", params.Force.Value, "entrypoint", params.EntrypointRelPath.Value))
	if output != "json" {
		warnReservedEnvVars(params.EnvVars)
		pterm.Info.Println("Deploying...")
	}

	resp, err := client.Deployments.New(cmd.Context(), params, option.WithMaxRetries(0))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	return followDeployment(cmd.Context(), client, resp.ID, startTime, output, option.WithMaxRetries(0))
}

func runDeployGet(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")

	if err := validateJSONOutput(output); err != nil {
		return err
	}

	deployment, err := client.Deployments.Get(cmd.Context(), args[0])
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if output == "json" {
		return util.PrintPrettyJSON(deployment)
	}

	tableData := pterm.TableData{
		{"Property", "Value"},
		{"ID", deployment.ID},
		{"Status", string(deployment.Status)},
		{"Status Reason", deployment.StatusReason},
		{"Region", string(deployment.Region)},
		{"Entrypoint", deployment.EntrypointRelPath},
		{"Created At", util.FormatLocal(deployment.CreatedAt)},
		{"Updated At", util.FormatLocal(deployment.UpdatedAt)},
	}
	if len(deployment.EnvVars) > 0 {
		envVars := lo.MapToSlice(deployment.EnvVars, func(key, value string) string {
			return fmt.Sprintf("%s=%s", key, value)
		})
		tableData = append(tableData, []string{"Env Vars", strings.Join(envVars, "\n")})
	}

	PrintTableNoPad(tableData, true)
	return nil
}

func quoteIfNeeded(s string) string {
	if strings.ContainsRune(s, ' ') {
		return fmt.Sprintf("\"%s\"", s)
	}
	return s
}

func runDeployDelete(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)
	deploymentID := args[0]
	skipConfirm, _ := cmd.Flags().GetBool("yes")

	if !skipConfirm {
		ok, err := interactive.Confirm(
			fmt.Sprintf("delete deployment '%s'", deploymentID),
			fmt.Sprintf("Are you sure you want to delete deployment '%s'? This cannot be undone.", deploymentID),
		)
		if err != nil {
			return err
		}
		if !ok {
			pterm.Info.Println("Deletion cancelled")
			return nil
		}
	}

	if err := client.Deployments.Delete(cmd.Context(), deploymentID); err != nil {
		if util.IsNotFound(err) {
			pterm.Warning.Printf("Deployment '%s' not found\n", deploymentID)
			return nil
		}
		return util.CleanedUpSdkError{Err: err}
	}

	pterm.Success.Printf("Deleted deployment %s\n", deploymentID)
	return nil
}

func runDeployLogs(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)

	deploymentID := args[0]
	pterm.Info.Printf("Streaming logs for deployment %s...\n", deploymentID)

	since, _ := cmd.Flags().GetString("since")
	follow, _ := cmd.Flags().GetBool("follow")
	ts, _ := cmd.Flags().GetBool("with-timestamps")

	stream := client.Deployments.FollowStreaming(cmd.Context(), deploymentID, kernel.DeploymentFollowParams{Since: kernel.Opt(since)}, option.WithMaxRetries(0))
	defer func() { _ = stream.Close() }()
	if stream.Err() != nil {
		return fmt.Errorf("failed to open log stream: %w", stream.Err())
	}

	if follow {
		for stream.Next() {
			data := stream.Current()
			switch data.Event {
			case "log":
				logEntry := data.AsLog()
				if ts {
					fmt.Printf("%s %s\n", logEntry.Timestamp.Format(time.RFC3339Nano), strings.TrimSuffix(logEntry.Message, "\n"))
				} else {
					fmt.Println(strings.TrimSuffix(logEntry.Message, "\n"))
				}
			case "error":
				errEvt := data.AsErrorEvent()
				return fmt.Errorf("%s: %s", errEvt.Error.Code, errEvt.Error.Message)
			}
		}
	} else {
		// Non-follow: exit after brief inactivity window (3s) like app logs
		timeout := time.NewTimer(3 * time.Second)
		defer timeout.Stop()
		for {
			nextCh := make(chan bool, 1)
			go func() { nextCh <- stream.Next() }()
			select {
			case hasNext := <-nextCh:
				if !hasNext {
					return nil
				}
				data := stream.Current()
				switch data.Event {
				case "log":
					logEntry := data.AsLog()
					if ts {
						fmt.Printf("%s %s\n", logEntry.Timestamp.Format(time.RFC3339Nano), strings.TrimSuffix(logEntry.Message, "\n"))
					} else {
						fmt.Println(strings.TrimSuffix(logEntry.Message, "\n"))
					}
				case "error":
					errEvt := data.AsErrorEvent()
					return fmt.Errorf("%s: %s", errEvt.Error.Code, errEvt.Error.Message)
				}
				timeout.Reset(3 * time.Second)
			case <-timeout.C:
				_ = stream.Close()
				return nil
			}
		}
	}

	if stream.Err() != nil {
		return fmt.Errorf("failed while streaming logs: %w", stream.Err())
	}
	return nil
}

func runDeployHistory(cmd *cobra.Command, args []string) error {
	client := getKernelClient(cmd)

	lim, _ := cmd.Flags().GetInt("limit")
	perPage, _ := cmd.Flags().GetInt("per-page")
	page, _ := cmd.Flags().GetInt("page")
	appVersionFilter, _ := cmd.Flags().GetString("app-version")
	queryFilter, _ := cmd.Flags().GetString("query")
	output, _ := cmd.Flags().GetString("output")

	if err := validateJSONOutput(output); err != nil {
		return err
	}

	// Prefer page/per-page when provided; map legacy --limit otherwise
	usePager := cmd.Flags().Changed("per-page") || cmd.Flags().Changed("page")
	if !usePager && cmd.Flags().Changed("limit") {
		if lim < 0 {
			lim = 0
		}
		perPage = lim
		page = 1
	}
	if perPage <= 0 {
		perPage = 20
	}
	if page <= 0 {
		page = 1
	}

	// Build server-side paginated request
	var appNameFilter string
	if len(args) == 1 {
		appNameFilter = strings.TrimSpace(args[0])
	}
	if appVersionFilter != "" && appNameFilter == "" {
		return fmt.Errorf("--app-version requires app_name")
	}

	params := kernel.DeploymentListParams{}
	if appNameFilter != "" {
		params.AppName = kernel.Opt(appNameFilter)
	}
	if appVersionFilter != "" {
		params.AppVersion = kernel.Opt(appVersionFilter)
	}
	if queryFilter != "" {
		params.Query = kernel.Opt(queryFilter)
	}
	// Request one extra item to detect hasMore
	params.Limit = kernel.Opt(int64(perPage + 1))
	params.Offset = kernel.Opt(int64((page - 1) * perPage))

	if output != "json" {
		pterm.Debug.Println("Fetching deployments...")
	}
	deployments, err := client.Deployments.List(cmd.Context(), params)
	if err != nil {
		pterm.Error.Printf("Failed to list deployments: %v\n", err)
		return nil
	}

	if output == "json" {
		if deployments == nil || len(deployments.Items) == 0 {
			fmt.Println("[]")
			return nil
		}
		return util.PrintPrettyJSONSlice(deployments.Items)
	}

	if deployments == nil || len(deployments.Items) == 0 {
		pterm.Info.Println("No deployments found")
		return nil
	}

	items := deployments.Items
	hasMore := false
	if len(items) > perPage {
		hasMore = true
		items = items[:perPage]
	}
	itemsThisPage := len(items)

	table := pterm.TableData{{"Deployment ID", "Created At", "Region", "Status", "Entrypoint", "Reason"}}
	for _, dep := range items {
		created := util.FormatLocal(dep.CreatedAt)
		status := string(dep.Status)
		table = append(table, []string{
			dep.ID,
			created,
			string(dep.Region),
			status,
			dep.EntrypointRelPath,
			dep.StatusReason,
		})
	}
	pterm.DefaultTable.WithHasHeader().WithData(table).Render()

	pterm.Printf("\nPage: %d  Per-page: %d  Items this page: %d  Has more: %s\n", page, perPage, itemsThisPage, lo.Ternary(hasMore, "yes", "no"))
	if hasMore {
		nextPage := page + 1
		nextCmd := fmt.Sprintf("kernel deploy history --page %d --per-page %d", nextPage, perPage)
		if appNameFilter != "" {
			nextCmd = fmt.Sprintf("kernel deploy history %s --page %d --per-page %d", quoteIfNeeded(appNameFilter), nextPage, perPage)
		}
		if appVersionFilter != "" {
			nextCmd += fmt.Sprintf(" --app-version %s", quoteIfNeeded(appVersionFilter))
		}
		if queryFilter != "" {
			nextCmd += fmt.Sprintf(" --query %s", quoteIfNeeded(queryFilter))
		}
		pterm.Printf("Next: %s\n", nextCmd)
	}
	// Concise notes when user-specified per-page/limit/page are outside API-allowed range
	if cmd.Flags().Changed("per-page") {
		if v, _ := cmd.Flags().GetInt("per-page"); v > 100 {
			pterm.Warning.Printfln("Requested --per-page %d; capped to 100.", v)
		} else if v < 1 {
			if cmd.Flags().Changed("page") {
				if p, _ := cmd.Flags().GetInt("page"); p < 1 {
					pterm.Warning.Println("Requested --per-page <1 and --page <1; using per-page=20, page=1.")
				} else {
					pterm.Warning.Println("Requested --per-page <1; using per-page=20.")
				}
			} else {
				pterm.Warning.Println("Requested --per-page <1; using per-page=20.")
			}
		}
	} else if !usePager && cmd.Flags().Changed("limit") {
		if lim > 100 {
			pterm.Warning.Printfln("Requested --limit %d; capped to 100.", lim)
		} else if lim < 1 {
			if cmd.Flags().Changed("page") {
				if p, _ := cmd.Flags().GetInt("page"); p < 1 {
					pterm.Warning.Println("Requested --limit <1 and --page <1; using per-page=20, page=1.")
				} else {
					pterm.Warning.Println("Requested --limit <1; using per-page=20.")
				}
			} else {
				pterm.Warning.Println("Requested --limit <1; using per-page=20.")
			}
		}
	} else if cmd.Flags().Changed("page") {
		if p, _ := cmd.Flags().GetInt("page"); p < 1 {
			pterm.Warning.Println("Requested --page <1; using page=1.")
		}
	}
	return nil
}

func followDeployment(ctx context.Context, client kernel.Client, deploymentID string, startTime time.Time, output string, opts ...option.RequestOption) error {
	stream := client.Deployments.FollowStreaming(ctx, deploymentID, kernel.DeploymentFollowParams{}, opts...)
	jsonOutput := output == "json"

	for stream.Next() {
		data := stream.Current()

		if jsonOutput {
			// Output each event as a JSON line
			bs, err := json.Marshal(data)
			if err == nil {
				fmt.Println(string(bs))
			}
			// Check for terminal states
			if data.Event == "deployment_state" {
				deploymentState := data.AsDeploymentState()
				status := deploymentState.Deployment.Status
				if status == string(kernel.DeploymentGetResponseStatusFailed) ||
					status == string(kernel.DeploymentGetResponseStatusStopped) {
					return fmt.Errorf("deployment %s: %s", status, deploymentState.Deployment.StatusReason)
				}
				if status == string(kernel.DeploymentGetResponseStatusRunning) {
					return nil
				}
			}
			if data.Event == "error" {
				errorEv := data.AsErrorEvent()
				return fmt.Errorf("%s: %s", errorEv.Error.Code, errorEv.Error.Message)
			}
			continue
		}

		switch data.Event {
		case "log":
			logEv := data.AsLog()
			msg := strings.TrimSuffix(logEv.Message, "\n")
			pterm.Info.Println(pterm.Gray(msg))
		case "deployment_state":
			deploymentState := data.AsDeploymentState()
			status := deploymentState.Deployment.Status
			if status == string(kernel.DeploymentGetResponseStatusFailed) ||
				status == string(kernel.DeploymentGetResponseStatusStopped) {
				pterm.Error.Println("✖ Deployment failed")
				pterm.Error.Printf("Deployment ID: %s\n", deploymentID)
				pterm.Info.Printf("View logs: kernel deploy logs %s --since 1h\n", deploymentID)
				return fmt.Errorf("deployment %s: %s", status, deploymentState.Deployment.StatusReason)
			}
			if status == string(kernel.DeploymentGetResponseStatusRunning) {
				duration := time.Since(startTime)
				pterm.Success.Printfln("✔ Deployment complete in %s", duration.Round(time.Millisecond))
				return nil
			}
		case "app_version_summary":
			appVersionSummary := data.AsDeploymentFollowResponseAppVersionSummaryEvent()
			pterm.Info.Printf("App \"%s\" deployed (version: %s)\n", appVersionSummary.AppName, appVersionSummary.Version)
			if len(appVersionSummary.Actions) > 0 {
				action0Name := appVersionSummary.Actions[0].Name
				pterm.Info.Printf("Invoke with: kernel invoke %s %s --payload '{...}'\n", quoteIfNeeded(appVersionSummary.AppName), quoteIfNeeded(action0Name))
			}
		case "error":
			errorEv := data.AsErrorEvent()
			pterm.Error.Printf("Deployment ID: %s\n", deploymentID)
			pterm.Info.Printf("View logs: kernel deploy logs %s --since 1h\n", deploymentID)
			return fmt.Errorf("%s: %s", errorEv.Error.Code, errorEv.Error.Message)
		}
	}

	if serr := stream.Err(); serr != nil {
		if !jsonOutput {
			pterm.Error.Println("✖ Stream error")
			pterm.Error.Printf("Deployment ID: %s\n", deploymentID)
			pterm.Info.Printf("View logs: kernel deploy logs %s --since 1h\n", deploymentID)
		}
		return fmt.Errorf("stream error: %w", serr)
	}
	return nil
}
