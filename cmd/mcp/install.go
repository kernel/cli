package mcp

import (
	"fmt"
	"strings"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Install Kernel MCP server configuration for an AI tool",
	Long: `Install Kernel MCP server configuration for a supported AI development tool.

This command modifies the configuration file for the specified target to add
the Kernel MCP server, enabling browser automation capabilities in your AI tool.`,
	RunE: runInstall,
}

func init() {
	MCPCmd.AddCommand(installCmd)
	installCmd.Long += "\n\nSupported targets:\n"
	for _, spec := range targetSpecs {
		installCmd.Long += fmt.Sprintf("  %-12s - %s\n", spec.target, spec.description)
	}
	installCmd.Long += "\nExamples:\n  kernel mcp install --target cursor\n  kernel mcp install --target vscode"

	targets := AllTargets()
	targetStrs := make([]string, len(targets))
	for i, t := range targets {
		targetStrs[i] = string(t)
	}

	installCmd.Flags().String("target", "", fmt.Sprintf("Target AI tool (%s)", strings.Join(targetStrs, ", ")))
	_ = installCmd.MarkFlagRequired("target")
}

func runInstall(cmd *cobra.Command, args []string) error {
	targetStr, _ := cmd.Flags().GetString("target")
	target := Target(strings.ToLower(targetStr))

	spec, ok := specFor(target)
	if !ok {
		targets := AllTargets()
		targetStrs := make([]string, len(targets))
		for i, t := range targets {
			targetStrs[i] = string(t)
		}
		return fmt.Errorf("invalid target '%s'. Supported targets: %s", targetStr, strings.Join(targetStrs, ", "))
	}

	// Get the config path for display
	configPath, err := GetConfigPath(target)
	if err != nil {
		return fmt.Errorf("failed to determine config path: %w", err)
	}

	// Install the MCP configuration
	if err := Install(target); err != nil {
		return fmt.Errorf("failed to install MCP configuration: %w", err)
	}

	// For Goose, the install function already printed instructions
	if spec.printOnly {
		return nil
	}

	pterm.Success.Printf("MCP server successfully configured for %s at %s\n", target, configPath)

	// Print post-install instructions based on target
	printPostInstallInstructions(target)

	return nil
}

func printPostInstallInstructions(target Target) {
	pterm.Println()

	switch target {
	case TargetCursor:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Restart Cursor or reload the window")
		pterm.Println("  2. The Kernel MCP server will appear in your tools")
		pterm.Println("  3. You'll be prompted to authenticate when first using Kernel tools")

	case TargetClaude:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Restart Claude Desktop")
		pterm.Println("  2. The Kernel tools will be available in your conversations")
		pterm.Println("  3. You'll be prompted to authenticate when first using Kernel tools")

	case TargetClaudeCode:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Run '/mcp' in the Claude Code REPL to authenticate")
		pterm.Println("  2. The Kernel tools will then be available")

	case TargetAntigravity:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Go to Settings -> Customizations, scroll to Installed MCP Servers, click the reload button")
		pterm.Println("  2. Complete the OAuth flow that opens in your browser")
		pterm.Println("  3. Verify that Kernel appears connected in Antigravity")

	case TargetWindsurf:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Open Windsurf settings and navigate to MCP servers")
		pterm.Println("  2. Click 'Refresh' to load the Kernel MCP server")
		pterm.Println("  3. You'll be prompted to authenticate when first using Kernel tools")

	case TargetVSCode:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Restart VS Code or reload the window")
		pterm.Println("  2. The Kernel MCP server will be available")
		pterm.Println("  3. You'll be prompted to authenticate when first using Kernel tools")

	case TargetZed:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Restart Zed")
		pterm.Println("  2. The Kernel context server will be available")
		pterm.Println("  3. You'll be prompted to authenticate when first using Kernel tools")

	case TargetFx:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Start fx, or run '/mcp reload' in an existing session")
		pterm.Println("  2. Run '/mcp auth kernel --open' to authenticate")
		pterm.Println("  3. Run '/mcp list' to verify that Kernel is connected")

	case TargetOpenCode:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Run 'opencode mcp auth kernel' to authenticate")
		pterm.Println("  2. Run 'opencode mcp list' to verify that Kernel is connected")

	case TargetKilo:
		pterm.Info.Println("Next steps:")
		pterm.Println("  1. Restart Kilo or reload the window")
		pterm.Println("  2. Run 'kilo mcp auth kernel' to authenticate")
		pterm.Println("  3. Run 'kilo mcp list' to verify that Kernel is connected")
	}
}
