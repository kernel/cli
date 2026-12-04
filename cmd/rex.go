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
		Long:  "Install and manage the Kernel Lua module and agent skill for Superlogical Rex (command palette actions, profiles/proxies/vaults pickers, live Kitty-graphics browser panes, and OSC 7501/7577 integration).",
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

	skillCmd := &cobra.Command{
		Use:   "skill",
		Short: "Print the Kernel x Rex agent skill instructions to stdout",
		Long:  "Print the Markdown agent skill teaching coding agents inside Rex how to open, split, float, drive, and clean up Kernel browsers. Use `kernel rex skill install` to install it into your agents' skill directories.",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), rex.SkillMarkdown)
			return err
		},
	}

	skillInstallCmd := &cobra.Command{
		Use:   "install",
		Short: "Install the kernel-rex skill for coding agents (Claude Code, Codex, OpenCode, Pi)",
		RunE:  runRexSkillInstall,
	}
	skillInstallCmd.Flags().StringArray("agent", nil, "Target specific agent(s): claude, codex, opencode, pi, agents (repeatable; auto-detects when omitted)")
	skillInstallCmd.Flags().Bool("project", false, "Install into the current repository (.agents/skills/kernel-rex) instead of user home")
	skillInstallCmd.Flags().String("dir", "", "Install under an explicit skills root directory")
	skillInstallCmd.Flags().Bool("force", false, "Overwrite an existing modified SKILL.md")
	addJSONOutputFlag(skillInstallCmd)
	skillCmd.AddCommand(skillInstallCmd)

	setupPromptCmd := &cobra.Command{
		Use:   "setup-prompt",
		Short: "Print a copy-pasteable prompt for a coding agent to set up Kernel x Rex",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), rex.SetupPrompt)
			return err
		},
	}

	rexCmd.AddCommand(installCmd)
	rexCmd.AddCommand(luaCmd)
	rexCmd.AddCommand(skillCmd)
	rexCmd.AddCommand(setupPromptCmd)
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

func runRexSkillInstall(cmd *cobra.Command, args []string) error {
	agents, _ := cmd.Flags().GetStringArray("agent")
	project, _ := cmd.Flags().GetBool("project")
	dir, _ := cmd.Flags().GetString("dir")
	force, _ := cmd.Flags().GetBool("force")
	output, _ := cmd.Flags().GetString("output")
	if err := validateJSONOutput(output); err != nil {
		return err
	}

	res, err := rex.InstallSkill(rex.SkillInstallOptions{
		Agents:  agents,
		Project: project,
		Dir:     dir,
		Force:   force,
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

	for _, item := range res.Installed {
		pterm.Success.Printf("[%s] %s (%s)\n", item.Agent, item.Path, item.Status)
	}
	return nil
}
