package cmd

import (
	"encoding/json"
	"fmt"
	"os/exec"

	"github.com/kernel/cli/pkg/rex"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

func newRexCommand() *cobra.Command {
	rexCmd := &cobra.Command{
		Use:   "rex",
		Short: "Integrate Kernel browsers with Superlogical Rex",
		Long:  "Install and manage the Kernel Lua module for Superlogical Rex (command palette actions, profiles/proxies/vaults pickers, live Kitty-graphics browser panes, and OSC 7501/7577 integration).",
	}

	installCmd := &cobra.Command{
		Use:   "install",
		Short: "Install the Kernel Lua module into Rex's configuration directory",
		RunE:  runRexInstall,
	}
	installCmd.Flags().String("dir", "", "Target Rex config directory (default: $XDG_CONFIG_HOME/rex or ~/.config/rex)")
	installCmd.Flags().Bool("force", false, "Overwrite existing kernel.lua")
	installCmd.Flags().Bool("append-init", false, "Append require(\"kernel\").setup() to init.lua if not already present")
	addJSONOutputFlag(installCmd)

	luaCmd := &cobra.Command{
		Use:   "lua",
		Short: "Print the embedded kernel.lua Rex module to stdout",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), rex.KernelLua)
			return err
		},
	}

	rexCmd.AddCommand(installCmd)
	rexCmd.AddCommand(luaCmd)
	return rexCmd
}

func runRexInstall(cmd *cobra.Command, args []string) error {
	dir, _ := cmd.Flags().GetString("dir")
	force, _ := cmd.Flags().GetBool("force")
	appendInit, _ := cmd.Flags().GetBool("append-init")
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}

	res, err := rex.Install(rex.InstallOptions{
		Dir:        dir,
		Force:      force,
		AppendInit: appendInit,
	})
	if err != nil {
		return err
	}

	if output == "json" {
		b, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(b))
		return err
	}

	pterm.Success.Printf("Installed Rex module at %s\n", res.ModulePath)
	if res.InitModified {
		pterm.Success.Printf("Added %s to %s\n", rex.InitSnippet, res.InitPath)
	} else {
		pterm.Info.Printf("Add to %s:\n  %s\n", res.InitPath, rex.InitSnippet)
	}
	if _, err := exec.LookPath("rex"); err == nil {
		pterm.Info.Println("Reload Rex configuration with: rex config reload")
	} else {
		pterm.Info.Println("Run `rex config reload` on your Rex server after updating init.lua")
	}
	return nil
}
