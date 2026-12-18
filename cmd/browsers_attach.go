package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/kernel/cli/pkg/browserview"
	"github.com/kernel/cli/pkg/util"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/shared"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
)

func newBrowsersAttachCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "attach <id-or-name>",
		Short: "Attach an interactive terminal live view to a running browser",
		Long: `Stream a running Kernel browser into the current terminal using the Kitty Graphics Protocol
(with automatic 24-bit half-block fallback) and forward mouse, wheel, keyboard, and paste events over CDP.

Emits Rex-compatible OSC 2 (tab title), OSC 7501 (Program Status Protocol), and OSC 7577 (Program Resume Protocol).

Local command prefix: Ctrl+]
  l  navigate to URL        g  grab element -> agent
  r  reload page            t  next tab
  [  back                   ]  forward
  p  pause/resume stream    o  open native live view
  q  detach (keep browser)  x  delete browser and exit`,
		Args: cobra.ExactArgs(1),
		RunE: runBrowsersAttach,
	}

	cmd.Flags().Int("fps", 0, "Maximum frames per second (default: 15 local, 8 over SSH)")
	cmd.Flags().Int("quality", 75, "JPEG screencast quality (1-100)")
	cmd.Flags().Bool("fit-viewport", false, "Resize the browser's display to match the terminal pane instead of letterboxing (changes the session viewport for all viewers)")
	cmd.Flags().String("renderer", "auto", "Terminal renderer: 'auto', 'kitty', or 'halfblock'")
	cmd.Flags().Bool("no-chrome", false, "Hide the top status and URL bar")
	addSplitFlags(cmd)

	return cmd
}

type browsersAttachInput struct {
	Identifier  string
	FPS         int
	FPSSet      bool
	Quality     int
	QualitySet  bool
	FitViewport bool
	Renderer    browserview.RendererMode
	RendererSet bool
	NoChrome    bool
	Project     string
}

func parseRendererMode(raw string) (browserview.RendererMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return browserview.RendererAuto, nil
	case "kitty":
		return browserview.RendererKitty, nil
	case "halfblock":
		return browserview.RendererHalfblock, nil
	default:
		return "", fmt.Errorf("invalid --renderer %q (must be 'auto', 'kitty', or 'halfblock')", raw)
	}
}

func resolveResumeExecutable(argv0 string) string {
	argv0 = strings.TrimSpace(argv0)
	if argv0 == "" {
		return "kernel"
	}
	if filepath.IsAbs(argv0) {
		return argv0
	}
	// Bare command name (no path separators) is valid per OSC 7577 and matches PATH lookup.
	if !strings.ContainsRune(argv0, filepath.Separator) && !strings.ContainsRune(argv0, '/') {
		return argv0
	}
	if abs, err := filepath.Abs(argv0); err == nil {
		return abs
	}
	return "kernel"
}

func buildAttachResumeArgv(argv0, sessionID string, in browsersAttachInput) []string {
	argv := []string{resolveResumeExecutable(argv0), "browsers", "attach", sessionID}
	if in.FPSSet && in.FPS > 0 {
		argv = append(argv, "--fps", strconv.Itoa(in.FPS))
	}
	if in.QualitySet && in.Quality > 0 {
		argv = append(argv, "--quality", strconv.Itoa(in.Quality))
	}
	if in.FitViewport {
		argv = append(argv, "--fit-viewport")
	}
	if in.RendererSet && in.Renderer != "" && in.Renderer != browserview.RendererAuto {
		argv = append(argv, "--renderer", string(in.Renderer))
	}
	if in.NoChrome {
		argv = append(argv, "--no-chrome")
	}
	if in.Project != "" {
		argv = append(argv, "--project", in.Project)
	}
	return argv
}

func runBrowsersAttach(cmd *cobra.Command, args []string) error {
	splitDir, splitRatio, splitRequested, err := splitRequest(cmd)
	if err != nil {
		return err
	}

	fps, _ := cmd.Flags().GetInt("fps")
	quality, _ := cmd.Flags().GetInt("quality")
	fitViewport, _ := cmd.Flags().GetBool("fit-viewport")
	rendererRaw, _ := cmd.Flags().GetString("renderer")
	noChrome, _ := cmd.Flags().GetBool("no-chrome")
	projectFlag, _ := cmd.Flags().GetString("project")
	project := resolveProjectSelection(projectFlag)

	if cmd.Flags().Changed("fps") && (fps < 1 || fps > 60) {
		return fmt.Errorf("--fps must be between 1 and 60")
	}
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be between 1 and 100")
	}
	renderer, err := parseRendererMode(rendererRaw)
	if err != nil {
		return err
	}

	in := browsersAttachInput{
		Identifier:  args[0],
		FPS:         fps,
		FPSSet:      cmd.Flags().Changed("fps"),
		Quality:     quality,
		QualitySet:  cmd.Flags().Changed("quality"),
		FitViewport: fitViewport,
		Renderer:    renderer,
		RendererSet: cmd.Flags().Changed("renderer"),
		NoChrome:    noChrome,
		Project:     project,
	}

	if splitRequested {
		if in.Renderer == browserview.RendererKitty && browserview.NewTmuxWrapper(os.Getenv).Enabled {
			return fmt.Errorf("--renderer=kitty is not supported inside tmux (use --renderer=halfblock or run outside tmux)")
		}
		exe, _ := os.Executable()
		if exe == "" {
			exe = os.Args[0]
		}
		// Resolve names to the session ID so the pane label matches what the Rex actions look for.
		client := getKernelClient(cmd)
		session, err := client.Browsers.Get(cmd.Context(), in.Identifier, kernel.BrowserGetParams{})
		if err != nil {
			return util.CleanedUpSdkError{Err: err}
		}
		label := kernelPaneLabel(session.SessionID, session.Name, session.StartURL)
		_, newPaneID, serr := LaunchInTerminalSplit(cmd.Context(), splitDir, splitRatio, label, buildAttachResumeArgv(exe, session.SessionID, in))
		if serr != nil && newPaneID != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: split pane %s opened, but sizing failed: %v\n", newPaneID, serr)
			return nil
		}
		return serr
	}

	client := getKernelClient(cmd)
	svc := client.Browsers
	session, err := svc.Get(cmd.Context(), in.Identifier, kernel.BrowserGetParams{})
	if err != nil {
		return util.CleanedUpSdkError{Err: err}
	}
	if session.CdpWsURL == "" {
		return fmt.Errorf("browser session %s did not return a CDP WebSocket URL", session.SessionID)
	}

	return browserview.Run(cmd.Context(), browserview.Options{
		SessionID:   session.SessionID,
		SessionName: session.Name,
		CDPURL:      session.CdpWsURL,
		LiveViewURL: session.BrowserLiveViewURL,
		ResumeArgv:  buildAttachResumeArgv(os.Args[0], session.SessionID, in),
		FPS:         in.FPS,
		Quality:     in.Quality,
		FitViewport: in.FitViewport,
		Renderer:    in.Renderer,
		NoChrome:    in.NoChrome,
		OnOpenLive: func(liveURL string) error {
			if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
				return fmt.Errorf("no local display available")
			}
			browser.Stdout = io.Discard
			browser.Stderr = io.Discard
			return browser.OpenURL(liveURL)
		},
		OnDelete: func(ctx context.Context) error {
			if err := svc.DeleteByID(ctx, session.SessionID); err != nil && !util.IsNotFound(err) {
				return util.CleanedUpSdkError{Err: err}
			}
			return nil
		},
		// Resize the real display (not a CDP emulation override) so screen, window, and page stay consistent.
		ResizeViewport: func(ctx context.Context, width, height int) error {
			_, err := svc.Update(ctx, session.SessionID, kernel.BrowserUpdateParams{
				Viewport: kernel.BrowserUpdateParamsViewport{
					BrowserViewportParam: shared.BrowserViewportParam{
						Width:  int64(width),
						Height: int64(height),
					},
				},
			})
			if err != nil {
				return util.CleanedUpSdkError{Err: err}
			}
			return nil
		},
		// Vault fills (e.g. 1Password) briefly cut off CDP control surfaces; redial while the session lives.
		Reconnect: func(ctx context.Context) (string, error) {
			cur, err := svc.Get(ctx, session.SessionID, kernel.BrowserGetParams{})
			if err != nil {
				if util.IsNotFound(err) {
					return "", browserview.ErrSessionGone
				}
				return "", util.CleanedUpSdkError{Err: err}
			}
			return cur.CdpWsURL, nil
		},
	})
}
