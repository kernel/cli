Set up the Kernel x Rex integration on this machine so we can open and control live Kernel cloud browsers directly in Rex panes.

Follow these steps in order and verify each one:

1. Check prerequisites:
   - Run `which kernel && kernel --version` and `env -u KERNEL_API_KEY kernel auth status`. The Rex server runs in its own environment and does not inherit shell-only `KERNEL_API_KEY` exports, so it relies on saved `kernel login` credentials unless `KERNEL_API_KEY` is explicitly configured for the server. If saved OAuth credentials are missing or expired, ask me to run `kernel login` before proceeding to step 5.
   - Run `which rex && rex version`. Stop and tell me if `rex` is missing or its server is not running.
2. Install the Rex Lua module:
   - Run `kernel rex install --append-init --force`.
   - If `kernel` is not on the Rex server's default `PATH`, update the `require("kernel").setup({ ... })` call in `~/.config/rex/init.lua` to set `kernel_bin = "<absolute path to kernel>"`.
3. Install the `kernel-rex` agent skill so coding agents in Rex know how to drive Kernel browsers:
   - Run `kernel rex skill install --force`.
4. Validate and reload Rex:
   - Run `rex config check` (must exit 0 with no errors) and `rex config reload`.
   - Run `rex actions --json` and confirm all 9 `kernel_*` actions (`kernel_pick`, `kernel_new`, `kernel_split`, `kernel_float`, `kernel_attach`, `kernel_delete`, `kernel_profiles`, `kernel_proxies`, `kernel_vaults`) are registered.
5. Check attachable resources (non-interactive):
   - Run `rex do kernel_profiles list_only=true --json`, `rex do kernel_proxies list_only=true --json`, and `rex do kernel_vaults list_only=true --json`.
   - Summarize what profiles, proxies, and vaults exist and ask if I want any wired into `defaults` in `~/.config/rex/init.lua`.
6. Smoke test live browser split:
   - Run `rex do kernel_split url=https://example.com --json` so a live browser pane opens beside you.
   - Report the `session_id` and ask me to confirm clicks/rendering look good before deleting the test browser with `rex do kernel_delete session_id=<session_id> --json`.
