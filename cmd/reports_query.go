package cmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

func newReportsQueryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query",
		Short: "Aggregate reports by data fields",
		Long: `Aggregate reports of one type, grouped by fields in their data. Fields are
checked against the selected schema version. Groups are shown largest value first.

Results use analytics data that lags by about 75 minutes, so recently submitted
reports may not be included. Tasks with no matching report are excluded. With
--aggregate=count_distinct, a task can count toward more than one group.
Queries that run longer than 10 seconds fail with query_timeout. You need
project-wide tasks:read permission.

When combined, all task filters must match the report's task.

Example:
  kernel reports query --type bot_detection.observation \
    --group-by data.symptom --aggregate count \
    --occurred-after 2026-09-01T00:00:00Z \
    --occurred-before 2026-09-02T00:00:00Z`,
		Args: cobra.NoArgs,
		RunE: runReportsQuery,
	}
	flags := cmd.Flags()
	flags.String("type", "", "Report type to query (required; at most 128 characters)")
	flags.StringSlice("group-by", nil, "Report data fields to group by (1–3, repeatable or comma-separated). Accepts enums, numbers, booleans, and strings of up to 255 characters; missing values group under null")
	flags.String("aggregate", "", "Calculation for each group: count (reports), count_distinct (unique tasks), sum, or avg (required)")
	flags.String("aggregate-field", "", "Omit for count or use id. Use task_id for count_distinct or a numeric report data field for sum and avg (reports missing that field are skipped)")
	flags.String("occurred-after", "", "Include reports that occurred at or after this RFC3339 date-time (required)")
	flags.String("occurred-before", "", "Include reports that occurred before this RFC3339 date-time (required; at most 30 days after --occurred-after)")
	flags.Int64("schema-version", 0, "Only include reports submitted with this schema version (at least 1; defaults to the report type's latest version)")
	flags.Int64("limit", 100, "Maximum number of groups to return, largest value first (1–1000)")
	flags.String("filters", "", `Exact matches on report data fields as a JSON object with string, number, or boolean values, e.g. {"data.symptom":"captcha"} (up to 10 fields; reports missing a filter field do not match)`)
	flags.String("task-started-after", "", "Only include reports from tasks started at or after this RFC3339 date-time")
	flags.String("task-started-before", "", "Only include reports from tasks started before this RFC3339 date-time")
	flags.StringSlice("task-browser-id", nil, "Only include reports from tasks linked to at least one of these browser IDs (repeatable; up to 100)")
	flags.StringArray("task-metadata", nil, "Require exact task metadata matches as KEY=VALUE (repeatable; up to 20 keys)")
	for _, name := range []string{"type", "group-by", "aggregate", "occurred-after", "occurred-before"} {
		_ = cmd.MarkFlagRequired(name)
	}
	addJSONOutputFlag(cmd)
	return cmd
}

func runReportsQuery(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	output, _ := flags.GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	typeName, _ := flags.GetString("type")
	if strings.TrimSpace(typeName) == "" || utf8.RuneCountInString(typeName) > 128 {
		return fmt.Errorf("--type must contain 1–128 characters and not be blank")
	}
	groupBy, _ := flags.GetStringSlice("group-by")
	if len(groupBy) < 1 || len(groupBy) > 3 {
		return fmt.Errorf("--group-by requires 1–3 report data fields")
	}
	aggregate, _ := flags.GetString("aggregate")
	switch aggregate {
	case "count", "count_distinct", "sum", "avg":
	default:
		return fmt.Errorf("--aggregate must be count, count_distinct, sum, or avg")
	}
	after, _ := flags.GetString("occurred-after")
	occurredAfter, err := parseRFC3339Flag("--occurred-after", after)
	if err != nil {
		return err
	}
	before, _ := flags.GetString("occurred-before")
	occurredBefore, err := parseRFC3339Flag("--occurred-before", before)
	if err != nil {
		return err
	}
	params := kernel.ReportQueryParams{
		Type:           typeName,
		GroupBy:        groupBy,
		Aggregate:      kernel.ReportQueryParamsAggregate{Operation: aggregate},
		OccurredAfter:  occurredAfter,
		OccurredBefore: occurredBefore,
	}
	if flags.Changed("aggregate-field") {
		field, _ := flags.GetString("aggregate-field")
		params.Aggregate.Field = kernel.Opt(field)
	}
	if limit := readInt64Flag(flags, "limit"); limit.Set {
		if limit.Value < 1 || limit.Value > 1000 {
			return fmt.Errorf("--limit must be between 1 and 1000")
		}
		params.Limit = kernel.Opt(limit.Value)
	}
	if version := readInt64Flag(flags, "schema-version"); version.Set {
		if version.Value < 1 {
			return fmt.Errorf("--schema-version must be at least 1")
		}
		params.SchemaVersion = kernel.Opt(version.Value)
	}
	if flags.Changed("filters") {
		raw, _ := flags.GetString("filters")
		params.Filters, err = parseReportQueryFilters(raw)
		if err != nil {
			return err
		}
	}
	if flags.Changed("task-started-after") {
		value, _ := flags.GetString("task-started-after")
		startedAfter, err := parseRFC3339Flag("--task-started-after", value)
		if err != nil {
			return err
		}
		params.TaskFilter.StartedAfter = kernel.Opt(startedAfter)
	}
	if flags.Changed("task-started-before") {
		value, _ := flags.GetString("task-started-before")
		startedBefore, err := parseRFC3339Flag("--task-started-before", value)
		if err != nil {
			return err
		}
		params.TaskFilter.StartedBefore = kernel.Opt(startedBefore)
	}
	if browserIDs, _ := flags.GetStringSlice("task-browser-id"); len(browserIDs) > 0 {
		if len(browserIDs) > 100 {
			return fmt.Errorf("--task-browser-id accepts at most 100 browser IDs")
		}
		params.TaskFilter.BrowserIDs = browserIDs
	}
	metadata, _ := flags.GetStringArray("task-metadata")
	params.TaskFilter.Metadata, err = parseStringMapFlag(metadata, "--task-metadata")
	if err != nil {
		return err
	}
	if len(params.TaskFilter.Metadata) > 20 {
		return fmt.Errorf("--task-metadata accepts at most 20 keys")
	}

	client := getKernelClient(cmd)
	result, err := client.Reports.Query(cmd.Context(), params)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if output == "json" {
		return util.PrintPrettyJSON(result)
	}
	if len(result.Groups) == 0 {
		pterm.Info.Println("No matching reports found")
		return nil
	}
	rows := pterm.TableData{append(slices.Clone(groupBy), "Value")}
	for _, group := range result.Groups {
		row := make([]string, 0, len(groupBy)+1)
		for _, field := range groupBy {
			value, err := json.Marshal(group.Key[field])
			if err != nil {
				return err
			}
			row = append(row, string(value))
		}
		rows = append(rows, append(row, strconv.FormatFloat(group.Value, 'f', -1, 64)))
	}
	PrintTableNoPad(rows, true)
	return nil
}

func parseReportQueryFilters(raw string) (map[string]kernel.ReportQueryParamsFilterUnion, error) {
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil || values == nil {
		return nil, fmt.Errorf("--filters must be a JSON object with string, number, or boolean values")
	}
	if len(values) > 10 {
		return nil, fmt.Errorf("--filters accepts at most 10 fields")
	}
	filters := make(map[string]kernel.ReportQueryParamsFilterUnion, len(values))
	for key, value := range values {
		switch v := value.(type) {
		case string:
			filters[key] = kernel.ReportQueryParamsFilterUnion{OfString: kernel.Opt(v)}
		case float64:
			filters[key] = kernel.ReportQueryParamsFilterUnion{OfFloat: kernel.Opt(v)}
		case bool:
			filters[key] = kernel.ReportQueryParamsFilterUnion{OfBool: kernel.Opt(v)}
		default:
			return nil, fmt.Errorf("--filters value for %q must be a string, number, or boolean", key)
		}
	}
	return filters, nil
}
