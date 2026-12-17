package cmd

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/kernel/kernel-go-sdk/packages/pagination"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

type AuditLogsService interface {
	ListAutoPaging(ctx context.Context, query kernel.AuditLogListParams, opts ...option.RequestOption) *pagination.PageTokenPaginationAutoPager[kernel.AuditLogEntry]
	ExportChunk(ctx context.Context, query kernel.AuditLogExportChunkParams, opts ...option.RequestOption) (*http.Response, error)
}

type AuditLogsCmd struct {
	auditLogs AuditLogsService
}

type AuditLogsSearchInput struct {
	Start          string
	End            string
	Search         string
	Method         string
	ExcludeMethods []string
	IncludeGet     bool
	Service        string
	AuthStrategy   string
	UserIDs        []string
	Limit          int
	Output         string
}

const auditLogsMaxPageSize = 100

func (c AuditLogsCmd) Search(ctx context.Context, in AuditLogsSearchInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}
	if in.Limit < 1 {
		return fmt.Errorf("--limit must be positive")
	}
	var err error
	start := time.Now().UTC().Add(-24 * time.Hour)
	if in.Start != "" {
		start, err = parseAuditLogTime(in.Start)
		if err != nil {
			return fmt.Errorf("--start: %w", err)
		}
	}
	end := time.Now().UTC()
	if in.End != "" {
		end, err = parseAuditLogTime(in.End)
		if err != nil {
			return fmt.Errorf("--end: %w", err)
		}
	}
	if !start.Before(end) {
		return fmt.Errorf("--start must be before --end")
	}

	params := kernel.AuditLogListParams{Start: start, End: end}
	if in.Search != "" {
		params.Search = kernel.String(in.Search)
	}
	if in.Method != "" {
		params.Method = kernel.String(in.Method)
	}
	params.ExcludeMethod, err = auditLogExcludeMethods(in.Method, in.ExcludeMethods, in.IncludeGet)
	if err != nil {
		return err
	}
	if in.Service != "" {
		params.Service = kernel.String(in.Service)
	}
	if in.AuthStrategy != "" {
		params.AuthStrategy = kernel.String(in.AuthStrategy)
	}
	if len(in.UserIDs) > 0 {
		params.SearchUserID = in.UserIDs
	}
	params.Limit = kernel.Int(int64(min(in.Limit, auditLogsMaxPageSize)))

	entries := make([]kernel.AuditLogEntry, 0)
	hasMore := false
	pager := c.auditLogs.ListAutoPaging(ctx, params)
	for pager.Next() {
		entries = append(entries, pager.Current())
		if len(entries) >= in.Limit {
			hasMore = pager.Next()
			break
		}
	}
	if err := pager.Err(); err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSONSlice(entries)
	}

	if len(entries) == 0 {
		pterm.Info.Println("No audit log entries found")
		return nil
	}

	header := []string{"Timestamp", "Method", "Status", "Path", "User", "User ID", "Duration (ms)", "Client IP"}
	showChanges := slices.ContainsFunc(entries, func(entry kernel.AuditLogEntry) bool { return entry.Change.Action != "" })
	if showChanges {
		header = append(header, "Change")
	}
	table := pterm.TableData{header}
	for _, entry := range entries {
		row := []string{
			util.FormatLocal(entry.Timestamp),
			entry.Method,
			strconv.FormatInt(entry.Status, 10),
			entry.Path,
			formatAuditLogUser(entry),
			entry.UserID,
			strconv.FormatInt(entry.DurationMs, 10),
			entry.ClientIP,
		}
		if showChanges {
			change := "-"
			if entry.Change.Action != "" {
				change = fmt.Sprintf("%s %s %s", entry.Change.Action, entry.Change.ResourceType, entry.Change.ResourceID)
			}
			row = append(row, change)
		}
		table = append(table, row)
	}
	PrintTableNoPad(table, true)

	if hasMore {
		pterm.Info.Printf("Showing first %d results; increase --limit or narrow the search window\n", in.Limit)
	}
	return nil
}

const auditLogExcludeMethodHelp = "Exclude HTTP methods (repeatable or comma-separated; maximum 10 including the default GET exclusion)"

func auditLogExcludeMethods(method string, excluded []string, includeGet bool) ([]string, error) {
	var methods []string
	if method == "" && !includeGet {
		methods = []string{http.MethodGet}
	}
	for _, value := range excluded {
		value = strings.TrimSpace(value)
		if value != "" && !slices.ContainsFunc(methods, func(m string) bool { return strings.EqualFold(m, value) }) {
			methods = append(methods, value)
		}
	}
	if len(methods) > 10 {
		return nil, fmt.Errorf("--exclude-method accepts at most 10 methods including the default GET exclusion")
	}
	return methods, nil
}

func parseAuditLogTime(value string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid time %q (expected RFC3339 like 2026-07-01T15:04:05Z or a date like 2026-07-01)", value)
}

func formatAuditLogUser(entry kernel.AuditLogEntry) string {
	if entry.Email == "" {
		return "-"
	}
	return entry.Email
}

func getAuditLogsHandler(cmd *cobra.Command) AuditLogsCmd {
	client := getKernelClient(cmd)
	return AuditLogsCmd{auditLogs: &client.AuditLogs}
}

func runAuditLogsSearch(cmd *cobra.Command, args []string) error {
	c := getAuditLogsHandler(cmd)
	start, _ := cmd.Flags().GetString("start")
	end, _ := cmd.Flags().GetString("end")
	search, _ := cmd.Flags().GetString("search")
	method, _ := cmd.Flags().GetString("method")
	excludeMethods, _ := cmd.Flags().GetStringSlice("exclude-method")
	includeGet, _ := cmd.Flags().GetBool("include-get")
	service, _ := cmd.Flags().GetString("service")
	authStrategy, _ := cmd.Flags().GetString("auth-strategy")
	userIDs, _ := cmd.Flags().GetStringArray("user-id")
	limit, _ := cmd.Flags().GetInt("limit")
	output, _ := cmd.Flags().GetString("output")

	return c.Search(cmd.Context(), AuditLogsSearchInput{
		Start:          start,
		End:            end,
		Search:         search,
		Method:         method,
		ExcludeMethods: excludeMethods,
		IncludeGet:     includeGet,
		Service:        service,
		AuthStrategy:   authStrategy,
		UserIDs:        userIDs,
		Limit:          limit,
		Output:         output,
	})
}

var auditLogsCmd = &cobra.Command{
	Use:     "audit-logs",
	Aliases: []string{"audit-log", "auditlogs", "auditlog"},
	Short:   "Search audit logs",
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

var auditLogsSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search audit logs within a time window",
	Long: `Search audit logs within a bounded time window.

GET requests are excluded by default; pass --include-get to include them, or
--method GET to see only them.

Resource changes appear on the request that made the change. Changes by Kernel
support appear as separate records without request details; use
--auth-strategy kernel_staff to find them. Use --output json to see the old and
new values of changed fields. Creates have no old values; deletes have no new values.

The API limits searches to a 30-day window and returns up to 100 records per page.
Not recommended for bulk export.`,
	Args: cobra.NoArgs,
	RunE: runAuditLogsSearch,
}

func init() {
	addJSONOutputFlag(auditLogsSearchCmd)
	auditLogsSearchCmd.Flags().String("start", "", "Start of the search window, RFC3339 or YYYY-MM-DD (default: 24 hours ago)")
	auditLogsSearchCmd.Flags().String("end", "", "Exclusive end of the search window, RFC3339 or YYYY-MM-DD (default: now)")
	auditLogsSearchCmd.Flags().String("search", "", "Free-text search")
	auditLogsSearchCmd.Flags().String("method", "", "Filter by HTTP method (e.g. GET)")
	auditLogsSearchCmd.Flags().StringSlice("exclude-method", nil, auditLogExcludeMethodHelp)
	auditLogsSearchCmd.Flags().Bool("include-get", false, "Include GET requests, which are excluded by default")
	auditLogsSearchCmd.Flags().String("service", "", "Filter by service")
	auditLogsSearchCmd.Flags().String("auth-strategy", "", "Filter by authentication strategy; use kernel_staff for changes made by Kernel support")
	auditLogsSearchCmd.Flags().StringArray("user-id", nil, "Filter by user ID (repeatable)")
	auditLogsSearchCmd.Flags().Int("limit", 100, "Maximum number of results to return")

	auditLogsCmd.AddCommand(auditLogsSearchCmd)
	rootCmd.AddCommand(auditLogsCmd)
}
