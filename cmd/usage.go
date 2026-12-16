package cmd

import (
	"fmt"
	"time"

	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/packages/respjson"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

const usageCapHelp = `Spending-cap settings and whether the cap has been reached are read live. A
reached cap blocks billable writes until the cap is raised or the next UTC month
begins.`

func newOrgUsageCommand() *cobra.Command {
	group := &cobra.Command{Use: "usage", Short: "View organization usage and spend"}
	get := &cobra.Command{
		Use:   "get",
		Short: "Get organization usage and spending-cap status",
		Long: `Show the organization's month-to-date usage by meter, gross and net spend,
and active credits. Gross usage spend excludes fixed subscription fees, taxes,
and invoice adjustments. Net spend subtracts credits applied to this period's
invoices; active credit usage can also include draws from earlier periods.

Usage and credit figures are cached for up to five minutes. Project-scoped
credentials can't read organization usage.

` + usageCapHelp,
		Args: cobra.NoArgs,
		RunE: runOrgUsageGet,
	}
	addJSONOutputFlag(get)
	group.AddCommand(get)
	return group
}

func newProjectsUsageCommand() *cobra.Command {
	group := &cobra.Command{Use: "usage", Short: "View project usage and spend"}
	get := &cobra.Command{
		Use:   "get <id-or-name>",
		Short: "Get project usage and spending-cap status by ID or name",
		Long: `Show a project's month-to-date usage by meter and gross usage spend before
organization credits. Usage figures are cached for up to five minutes.

` + usageCapHelp + ` An organization-wide cap can block billable writes even when the
project's own cap has not been reached.`,
		Args: cobra.ExactArgs(1),
		RunE: runProjectsUsageGet,
	}
	addJSONOutputFlag(get)
	group.AddCommand(get)
	return group
}

func init() {
	orgCmd.AddCommand(newOrgUsageCommand())
	projectsCmd.AddCommand(newProjectsUsageCommand())
}

func runOrgUsageGet(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	usage, err := client.Organization.Usage.Get(cmd.Context())
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if usage == nil {
		return fmt.Errorf("no organization usage was returned")
	}
	if output == "json" {
		return util.PrintPrettyJSON(usage)
	}

	rows := usagePeriodRows(usage.Period, usage.AsOf)
	rows = append(rows,
		[]string{"Gross Usage Spend (USD)", usage.GrossSpendUsd},
		[]string{"Net Usage Spend (USD)", usage.NetSpendUsd},
		[]string{"Active Credit Allowance (USD)", usage.Credits.AllowanceUsd},
		[]string{"Credits Used Across Active Grants (USD)", usage.Credits.UsedUsd},
		[]string{"Active Credits Remaining (USD)", usage.Credits.RemainingUsd},
	)
	PrintTableNoPad(appendSpendingCapRows(rows, usage.SpendingCap, usage.JSON.SpendingCap), true)
	printUsageMeters(usage.Meters)
	return nil
}

func runProjectsUsageGet(cmd *cobra.Command, args []string) error {
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}
	client := getKernelClient(cmd)
	usage, err := client.Projects.Usage.Get(cmd.Context(), args[0])
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if usage == nil {
		return fmt.Errorf("no project usage was returned")
	}
	if output == "json" {
		return util.PrintPrettyJSON(usage)
	}

	rows := append(usagePeriodRows(usage.Period, usage.AsOf),
		[]string{"Project ID", usage.ProjectID},
		[]string{"Gross Usage Spend (USD)", usage.GrossSpendUsd},
		[]string{"Organization Spending Cap Reached", fmt.Sprint(usage.OrgSpendingCapReached)},
	)
	PrintTableNoPad(appendSpendingCapRows(rows, usage.SpendingCap, usage.JSON.SpendingCap), true)
	printUsageMeters(usage.Meters)
	return nil
}

func usagePeriodRows(period kernel.UsagePeriod, asOf time.Time) pterm.TableData {
	return pterm.TableData{
		{"Field", "Value"},
		{"Period Start", period.Start.UTC().Format(time.RFC3339)},
		{"Period End (exclusive)", period.End.UTC().Format(time.RFC3339)},
		{"Usage As Of", asOf.UTC().Format(time.RFC3339)},
	}
}

func appendSpendingCapRows(rows pterm.TableData, status kernel.SpendingCapStatus, field respjson.Field) pterm.TableData {
	if field.Raw() == respjson.Null {
		return append(rows, []string{"Spending Cap", "Not configured"})
	}
	if !field.Valid() {
		return rows
	}
	rows = append(rows,
		[]string{"Spending Cap (USD)", status.LimitUsd},
		[]string{"Spend Counted Towards Cap (USD)", status.UsedUsd},
		[]string{"Spending Cap Used", fmt.Sprintf("%g%%", status.PercentUsed)},
		[]string{"Spending Cap Reached", fmt.Sprint(status.Reached)},
	)
	if !status.ReachedAt.IsZero() {
		rows = append(rows, []string{"Spending Cap Reached At", status.ReachedAt.UTC().Format(time.RFC3339)})
	}
	return rows
}

func printUsageMeters(meters []kernel.UsageMeter) {
	if len(meters) == 0 {
		return
	}
	rows := pterm.TableData{{"Meter", "Quantity", "Unit", "Gross Spend (USD)"}}
	for _, meter := range meters {
		rows = append(rows, []string{string(meter.Meter), fmt.Sprint(meter.Quantity), string(meter.Unit), meter.SpendUsd})
	}
	pterm.Println()
	PrintTableNoPad(rows, true)
}
