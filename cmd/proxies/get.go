package proxies

import (
	"context"
	"fmt"

	"github.com/kernel/cli/pkg/table"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

func (p ProxyCmd) Get(ctx context.Context, in ProxyGetInput) error {
	if err := validateJSONOutput(in.Output); err != nil {
		return err
	}

	item, err := p.proxies.Get(ctx, in.ID)
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}

	if in.Output == "json" {
		return util.PrintPrettyJSON(item)
	}

	// Display proxy details
	rows := pterm.TableData{{"Property", "Value"}}

	rows = append(rows, []string{"ID", item.ID})

	name := item.Name
	if name == "" {
		name = "-"
	}
	rows = append(rows, []string{"Name", name})
	rows = append(rows, []string{"Type", string(item.Type)})
	rows = append(rows, []string{"IP Address", util.OrDash(item.IPAddress)})
	rows = append(rows, []string{"Bypass Hosts", formatBypassHosts(item.BypassHosts)})

	// Display protocol (default to https if not set)
	protocol := string(item.Protocol)
	if protocol == "" {
		protocol = "https"
	}
	rows = append(rows, []string{"Protocol", protocol})

	// Display type-specific config details
	rows = append(rows, getProxyConfigRows(item)...)

	// Display status with color
	status := string(item.Status)
	if status == "" {
		status = "-"
	} else if status == "available" {
		status = pterm.Green(status)
	} else if status == "unavailable" {
		status = pterm.Red(status)
	}
	rows = append(rows, []string{"Status", status})

	// Display last checked timestamp
	lastChecked := util.FormatLocal(item.LastChecked)
	rows = append(rows, []string{"Last Checked", lastChecked})

	table.PrintTableNoPad(rows, true)
	return nil
}

func getProxyConfigRows(proxy *kernel.ProxyGetResponse) [][]string {
	var rows [][]string
	config := &proxy.Config

	switch proxy.Type {
	case kernel.ProxyGetResponseTypeIsp:
		if config.Country != "" {
			rows = append(rows, []string{"Country", config.Country})
		}
		if config.IPAddress != "" {
			rows = append(rows, []string{"Reserved IP", config.IPAddress})
		}
	case kernel.ProxyGetResponseTypeResidential:
		if config.Country != "" {
			rows = append(rows, []string{"Country", config.Country})
		}
		if config.City != "" {
			rows = append(rows, []string{"City", config.City})
		}
		if config.State != "" {
			rows = append(rows, []string{"State", config.State})
		}
		if config.Zip != "" {
			rows = append(rows, []string{"ZIP", config.Zip})
		}
		if config.Asn != "" {
			rows = append(rows, []string{"ASN", config.Asn})
		}
		if config.Os != "" {
			rows = append(rows, []string{"OS", config.Os})
		}
	case kernel.ProxyGetResponseTypeMobile:
		if config.Country != "" {
			rows = append(rows, []string{"Country", config.Country})
		}
		if config.City != "" {
			rows = append(rows, []string{"City", config.City})
		}
		if config.State != "" {
			rows = append(rows, []string{"State", config.State})
		}
		if config.Zip != "" {
			rows = append(rows, []string{"ZIP", config.Zip})
		}
		if config.Asn != "" {
			rows = append(rows, []string{"ASN", config.Asn})
		}
	case kernel.ProxyGetResponseTypeCustom:
		if config.Host != "" {
			rows = append(rows, []string{"Host", config.Host})
		}
		if config.Port != 0 {
			rows = append(rows, []string{"Port", fmt.Sprintf("%d", config.Port)})
		}
		if config.Username != "" {
			rows = append(rows, []string{"Username", config.Username})
		}
		hasPassword := "No"
		if config.HasPassword {
			hasPassword = "Yes"
		}
		rows = append(rows, []string{"Has Password", hasPassword})
		hasCaBundle := "No"
		if config.HasCaBundle {
			hasCaBundle = "Yes"
		}
		rows = append(rows, []string{"Has CA Bundle", hasCaBundle})
	}

	return rows
}

func runProxiesGet(cmd *cobra.Command, args []string) error {
	client := util.GetKernelClient(cmd)
	output, _ := cmd.Flags().GetString("output")
	svc := client.Proxies
	p := ProxyCmd{proxies: sdkProxyService{&svc}}
	return p.Get(cmd.Context(), ProxyGetInput{ID: args[0], Output: output})
}
