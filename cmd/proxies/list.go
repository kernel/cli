package proxies

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/kernel/cli/pkg/table"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/pterm/pterm"
	"github.com/samber/lo"
	"github.com/spf13/cobra"
)

func (p ProxyCmd) List(ctx context.Context, in ProxyListInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	if in.Output != "json" {
		pterm.Info.Println("Fetching proxy configurations...")
	}

	params := kernel.ProxyListParams{}
	if in.Name != "" {
		params.Name = kernel.String(in.Name)
	}
	if in.Query != "" {
		params.Query = kernel.String(in.Query)
	}
	if in.IPAddress != "" {
		params.IPAddress = kernel.String(in.IPAddress)
	}
	if in.Limit > 0 {
		params.Limit = kernel.Int(int64(in.Limit))
	}
	if in.PageToken != "" {
		params.PageToken = kernel.String(in.PageToken)
	} else if in.Offset > 0 {
		params.Offset = kernel.Int(int64(in.Offset))
	}

	var response *http.Response
	page, err := p.proxies.List(ctx, params, option.WithResponseInto(&response))
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	var items []kernel.ProxyListResponse
	if page != nil {
		items = page.Items
	}

	if in.Output == "json" {
		return util.PrintPrettyJSONSlice(items)
	}

	// A cursor can continue even if the current page has no matching items.
	var nextToken string
	if response != nil {
		nextToken = response.Header.Get("X-Next-Page-Token")
	}
	if len(items) > 0 {
		printProxyListTable(items)
	} else if nextToken != "" {
		pterm.Info.Println("No proxy configurations on this page")
	} else {
		pterm.Info.Println("No proxy configurations found")
	}
	pterm.Printf("Items this page: %d Has more: %s\n", len(items), lo.Ternary(nextToken != "", "yes", "no"))
	if nextToken != "" {
		pterm.Printf("Next: %s\n", nextProxyListCommand(in, nextToken))
	}
	return nil
}

func nextProxyListCommand(in ProxyListInput, token string) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	next := "kernel proxies list --page-token " + quote(token)
	if in.Limit > 0 {
		next += fmt.Sprintf(" --limit %d", in.Limit)
	}
	for _, flag := range []struct{ name, value string }{
		{"--name", in.Name},
		{"--query", in.Query},
		{"--ip-address", in.IPAddress},
		{"--project", in.Project},
	} {
		if flag.value != "" {
			next += " " + flag.name + " " + quote(flag.value)
		}
	}
	return next
}

func printProxyListTable(items []kernel.ProxyListResponse) {
	tableData := pterm.TableData{
		{"ID", "Name", "Type", "IP Address", "Protocol", "Bypass Hosts", "Config", "Status", "Last Checked"},
	}

	for _, proxy := range items {
		name := proxy.Name
		if name == "" {
			name = "-"
		}

		// Get protocol (default to https if not set, since that's the default)
		protocol := string(proxy.Protocol)
		if protocol == "" {
			protocol = "https"
		}

		// Format config based on type
		configStr := formatProxyConfig(&proxy)

		// Format status with color
		status := string(proxy.Status)
		if status == "" {
			status = "-"
		} else if status == "available" {
			status = pterm.Green(status)
		} else if status == "unavailable" {
			status = pterm.Red(status)
		}

		// Format last checked timestamp
		lastChecked := util.FormatLocal(proxy.LastChecked)

		tableData = append(tableData, []string{
			proxy.ID,
			name,
			string(proxy.Type),
			util.OrDash(proxy.IPAddress),
			protocol,
			formatBypassHosts(proxy.BypassHosts),
			configStr,
			status,
			lastChecked,
		})
	}

	table.PrintTableNoPad(tableData, true)
}

func formatProxyConfig(proxy *kernel.ProxyListResponse) string {
	config := &proxy.Config
	switch proxy.Type {
	case kernel.ProxyListResponseTypeIsp:
		parts := []string{}
		if config.Country != "" {
			parts = append(parts, fmt.Sprintf("Country: %s", config.Country))
		}
		if config.IPAddress != "" {
			parts = append(parts, fmt.Sprintf("Reserved IP: %s", config.IPAddress))
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	case kernel.ProxyListResponseTypeResidential:
		parts := []string{}
		if config.Country != "" {
			parts = append(parts, fmt.Sprintf("Country: %s", config.Country))
		}
		if config.City != "" {
			parts = append(parts, fmt.Sprintf("City: %s", config.City))
		}
		if config.State != "" {
			parts = append(parts, fmt.Sprintf("State: %s", config.State))
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	case kernel.ProxyListResponseTypeMobile:
		parts := []string{}
		if config.Country != "" {
			parts = append(parts, fmt.Sprintf("Country: %s", config.Country))
		}
		if config.City != "" {
			parts = append(parts, fmt.Sprintf("City: %s", config.City))
		}
		if config.State != "" {
			parts = append(parts, fmt.Sprintf("State: %s", config.State))
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	case kernel.ProxyListResponseTypeCustom:
		if config.Host != "" {
			auth := ""
			if config.Username != "" {
				auth = fmt.Sprintf(", Auth: %s", config.Username)
			}
			caBundle := ""
			if config.HasCaBundle {
				caBundle = ", CA bundle"
			}
			return fmt.Sprintf("%s:%d%s%s", config.Host, config.Port, auth, caBundle)
		}
	}
	return "-"
}

func runProxiesList(cmd *cobra.Command, args []string) error {
	client := util.GetKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")
	name, _ := cmd.Flags().GetString("name")
	query, _ := cmd.Flags().GetString("query")
	ipAddress, _ := cmd.Flags().GetString("ip-address")
	limit, _ := cmd.Flags().GetInt("limit")
	offset, _ := cmd.Flags().GetInt("offset")
	pageToken, _ := cmd.Flags().GetString("page-token")
	project, _ := cmd.Flags().GetString("project")
	p := ProxyCmd{proxies: &client.Proxies}
	return p.List(cmd.Context(), ProxyListInput{
		Name: name, Query: query, IPAddress: ipAddress, Limit: limit, Offset: offset,
		PageToken: pageToken, Project: project, Output: output,
	})
}
