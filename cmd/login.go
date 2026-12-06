package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/kernel/cli/pkg/auth"
	"github.com/kernel/cli/pkg/util"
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
		if tokens, err := auth.LoadTokens(); err == nil && !tokens.IsExpired() {
			pterm.Info.Println("Already authenticated with Kernel")
			pterm.Info.Println("Use --force to re-authenticate")
			return nil
		}
	}

	pterm.Info.Println("Starting Kernel authentication...")

	// Create cancellable context for graceful shutdown
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	opts := loginFlowOptions(cmd)
	// The auth URL is shown only once it is known to hold no credentials.
	if err := auth.ValidateAuthBaseURL(opts.AuthBaseURL, opts.AllowLoopbackHTTP); err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}
	pterm.Info.Printf("API URL: %s\n", util.GetBaseURL())
	pterm.Info.Printf("Auth URL: %s\n", opts.AuthBaseURL)

	return deviceLogin(ctx, opts, startLoginSpinner, auth.StartDeviceFlow, auth.SaveTokens)
}

func loginFlowOptions(cmd *cobra.Command) auth.DeviceFlowOptions {
	noBrowser, _ := cmd.Flags().GetBool("no-browser")
	// Plain HTTP is only for an authorization server running on this machine.
	allowLoopbackHTTP, _ := strconv.ParseBool(os.Getenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP"))
	return auth.DeviceFlowOptions{
		AuthBaseURL:       auth.CurrentAuthBaseURL(),
		ClientID:          auth.CurrentOAuthClientID(),
		NoBrowser:         noBrowser,
		AllowLoopbackHTTP: allowLoopbackHTTP,
	}
}

// deviceLogin runs the device flow and saves the credentials it returns. The
// spinner starts only when the flow begins waiting, after the code and URLs
// are printed.
func deviceLogin(
	ctx context.Context,
	opts auth.DeviceFlowOptions,
	startSpinner func() spinnerStopper,
	startFlow func(context.Context, auth.DeviceFlowOptions) (*auth.TokenStorage, error),
	saveTokens func(*auth.TokenStorage) error,
) error {
	spinner := &waitingSpinner{start: startSpinner}
	opts.OnWaiting = spinner.Start
	return completeLogin(ctx, spinner, func(ctx context.Context) (*auth.TokenStorage, error) {
		return startFlow(ctx, opts)
	}, saveTokens)
}

// waitingSpinner is a spinner that may never start: a login can fail before
// there is anything to wait for.
type waitingSpinner struct {
	start   func() spinnerStopper
	running spinnerStopper
}

func (s *waitingSpinner) Start() {
	s.running = s.start()
}

func (s *waitingSpinner) Stop() error {
	if s.running == nil {
		return nil
	}
	return s.running.Stop()
}

func startLoginSpinner() spinnerStopper {
	spinner, _ := newLoginSpinner().Start("Waiting for authentication...")
	return spinner
}

func newLoginSpinner() *pterm.SpinnerPrinter {
	return pterm.DefaultSpinner.WithRemoveWhenDone()
}

type spinnerStopper interface {
	Stop() error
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
		if errors.Is(err, auth.ErrAuthorizationDenied) {
			return err
		}
		if errors.Is(err, context.Canceled) {
			return errors.New("authentication cancelled by user")
		}
		return fmt.Errorf("authentication failed: %w", err)
	}

	if err := saveTokens(tokens); err != nil {
		return fmt.Errorf("OAuth authorization completed, but credentials could not be saved: %w; fix credential storage and run 'kernel login' again", err)
	}

	pterm.Success.Println("Successfully authenticated with Kernel!")
	pterm.Info.Println("You can now use other Kernel CLI commands without setting KERNEL_API_KEY")
	return nil
}
