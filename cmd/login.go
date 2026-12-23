package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/kernel/cli/pkg/auth"
	"github.com/kernel/cli/pkg/util"
	"github.com/kernel/kernel-go-sdk/lib/credentials"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
)

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Authenticate with Kernel using OAuth",
	Long: `Authenticate with Kernel from any terminal. The command prints a one-time code
and a URL, opens the URL in your default browser when it can, and waits while
you sign in and approve the login there. Your credentials are stored securely.

On a remote or headless machine, or with --no-browser, open the URL on any
device to complete the login.`,
	RunE: runLogin,
}

func init() {
	loginCmd.Flags().Bool("force", false, "Force re-authentication even if already logged in")
	loginCmd.Flags().Bool("no-browser", false, "Print the login URL without opening a browser")
	rootCmd.AddCommand(loginCmd)
}

func runLogin(cmd *cobra.Command, args []string) error {
	force, _ := cmd.Flags().GetBool("force")

	// Check if already logged in (unless force flag is used)
	if !force {
		if tokens, err := auth.LoadTokens(); err == nil && !tokens.IsExpired() && tokens.KeyAvailable() {
			pterm.Info.Println("Already authenticated with Kernel")
			pterm.Info.Println("Use --force to re-authenticate")
			warnIfEnvCredentialOverridesLogin()
			return nil
		}
	}

	pterm.Info.Println("Starting Kernel authentication...")

	// Create cancellable context for graceful shutdown
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	client, err := auth.NewDeviceAuthClient(loginFlowOptions(cmd))
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}
	pterm.Info.Printf("API URL: %s\n", util.GetBaseURL())
	pterm.Info.Printf("Auth URL: %s\n", client.AuthBaseURL())

	session, err := client.Start(ctx)
	if err != nil {
		return formatLoginError(err)
	}
	session.PrintInstructions()
	session.OpenBrowser(ctx)

	spinner, _ := newLoginSpinner().Start("Waiting for authentication...")
	return completeLogin(ctx, spinner, session.Wait, auth.SaveTokens)
}

func loginFlowOptions(cmd *cobra.Command) auth.DeviceFlowOptions {
	noBrowser, _ := cmd.Flags().GetBool("no-browser")
	return auth.DeviceFlowOptions{
		AuthBaseURL:       auth.CurrentAuthBaseURL(),
		ClientID:          auth.CurrentOAuthClientID(),
		NoBrowser:         noBrowser,
		AllowLoopbackHTTP: auth.AllowLoopbackHTTPFromEnv(),
	}
}

func newLoginSpinner() *pterm.SpinnerPrinter {
	return pterm.DefaultSpinner.WithRemoveWhenDone()
}

type spinnerStopper interface {
	Stop() error
}

func formatLoginError(err error) error {
	if errors.Is(err, auth.ErrAuthorizationDenied) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return errors.New("authentication cancelled by user")
	}
	return fmt.Errorf("authentication failed: %w", err)
}

func completeLogin(
	ctx context.Context,
	spinner spinnerStopper,
	authenticate func(context.Context) (*auth.TokenStorage, error),
	saveTokens func(*auth.TokenStorage) error,
) error {
	tokens, err := authenticate(ctx)
	_ = spinner.Stop()
	if err != nil {
		return formatLoginError(err)
	}

	if err := saveTokens(tokens); err != nil {
		return fmt.Errorf("OAuth authorization completed, but credentials could not be saved: %w; fix credential storage and run 'kernel login' again", err)
	}

	pterm.Success.Println("Successfully authenticated with Kernel!")
	if !warnIfEnvCredentialOverridesLogin() {
		pterm.Info.Println("You can now use other Kernel CLI commands without setting KERNEL_API_KEY")
	}
	return nil
}

func warnIfEnvCredentialOverridesLogin() bool {
	switch auth.ActiveCredential() {
	case auth.CredentialAPIKey:
		pterm.Warning.Println("KERNEL_API_KEY is set in your environment and takes precedence over this login. Run 'unset KERNEL_API_KEY' to use your saved login.")
		return true
	case auth.CredentialFederation:
		pterm.Warning.Printf("%s is set in your environment and takes precedence over this login. Run 'unset %s' to use your saved login.\n", credentials.EnvFederationRuleID, credentials.EnvFederationRuleID)
		return true
	default:
		return false
	}
}
