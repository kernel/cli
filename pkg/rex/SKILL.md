---
name: kernel-rex
description: Control and display live Kernel cloud browsers inside Superlogical Rex panes using `rex do` actions and `kernel` CLI. Use when running inside a Rex terminal tab (`REX_BLOCK` is set) and you want to open, split, float, inspect, or tear down live interactive Kernel browsers alongside your work.
---

# Kernel Browsers in Rex

When `kernel.lua` is loaded in Rex's `init.lua`, Kernel exposes typed custom actions to Rex that open live Kitty-graphics browser panes (`kernel browsers attach`) right inside tabs, splits, or floating overlays.

## 1. Verify & Discover Actions

Confirm the Kernel Rex actions are loaded and inspect their live argument schemas:

```sh
rex actions --json
```

Look for actions starting with `kernel_`:
- `kernel_new` — create a browser and open it in a new tab (or `placement=split|layer`)
- `kernel_split` — create or attach a browser in a split beside the current pane
- `kernel_float` — create or attach a browser in a floating overlay (`bounds` `x,y,w,h`)
- `kernel_attach` — attach an existing `session_id` into a tab, split, or floating layer (focuses if already open)
- `kernel_pick` — interactive browser picker (for humans)
- `kernel_delete` — delete a browser session and close any Rex panes attached to it
- `kernel_profiles` — list profiles (`list_only=true`) or pick one to launch a browser
- `kernel_proxies` — list proxies (`list_only=true`) or pick one to launch a browser
- `kernel_vaults` — list vaults (`list_only=true`) or pick vaults to launch a browser

If no `kernel_*` actions appear, install and reload first:

```sh
kernel rex install --append-init --force
rex config check && rex config reload
```

## 2. Discover Attachable Resources Without Blocking

Always pass `list_only=true` when listing resources programmatically so Rex returns JSON instead of opening a UI prompt on the user's client:

```sh
rex do kernel_profiles list_only=true --json
rex do kernel_proxies  list_only=true --json
rex do kernel_vaults   list_only=true --json
```

## 3. Open a Live Browser Pane

Every action returns structured JSON (`session_id`, `block_id`, `window_id`, `cdp_ws_url`, `live_view_url`) when run with `--json`.

**Split a live browser directly from the CLI (works even without `kernel.lua`):**
```sh
kernel browsers create --start-url http://localhost:3000 --split right -o json
kernel browsers attach <session_id> --split right --split-ratio 0.45
```

**Split a live browser via Rex Lua actions (includes profile/proxy/vault defaults):**
```sh
rex do kernel_split url=http://localhost:3000 profile=my-profile proxy=my-proxy vaults=my-vault --json
```

**Float an already-created browser over the human's window (e.g. for 2FA, login, or CAPTCHA):**
```sh
rex do kernel_attach session_id=<session_id> placement=layer --json
```

**Common `kernel_new` / `kernel_split` / `kernel_float` arguments:**
- `url` — initial URL (`--start-url`)
- `name` — unique session name
- `profile` / `profile_id`, `save_changes=true` — persist cookies/logins
- `proxy` / `proxy_id` / `proxy_mode` (`direct` | `default`)
- `vaults` — single vault name/ID or comma-separated list (`vaults=v1,v2`)
- `captcha_solver=true`, `stealth=true`, `headless=true`, `gpu=true`, `kiosk=true`
- `region` (`us-east` | `us-west` | `eu-west` | `ap-southeast`), `timeout` (seconds), `viewport` (`1280x800`), `memory`
- `fit_viewport=true` — resize the browser's real display (via the Kernel API, not CDP emulation) to fill the Rex pane instead of letterboxing; the new size applies to every viewer of the session and persists after detach
- `fps`, `quality`, `no_chrome=true`, `focus=false` (open without stealing focus)
- Split options: `direction=horizontal|vertical`, `side=after|before`, `ratio=0.5`
- Layer options: `x`, `y`, `w`, `h` (0..1 fractions of window)

## 4. Drive the Browser While the Human Watches Live

Use the `session_id` returned by `rex do` with `kernel` CLI commands (or MCP tools) to automate the page while the Rex pane streams frames live via CDP:

```sh
kernel browsers playwright execute <session_id> "await page.goto('https://example.com')"
kernel browsers repl <session_id> "await accessibilitySnapshot()"
kernel browsers webmcp list <session_id>
```

## 5. Clean Up

Delete the cloud browser and automatically close any Rex panes attached to it:

```sh
rex do kernel_delete session_id=<session_id> --json
```

If using the CLI without `kernel.lua`:

```sh
kernel browsers delete <session_id>
```

## Gotchas

- **Auth inside Rex actions:** `rex do` executes `kernel` inside the Rex server's environment, which does not inherit shell-only `KERNEL_API_KEY` exports. If `rex do kernel_*` fails with `Authentication required` even though `kernel` works in your shell, ask the user to run `kernel login` to refresh saved OAuth credentials.
- **Avoid accidental UI prompts:** `rex do` prompts connected Mac/iOS clients via `rex.ui.*` when interactive actions omit required inputs. Pass `list_only=true` on `kernel_profiles`/`kernel_proxies`/`kernel_vaults`, and pass `session_id` on `kernel_attach`/`kernel_delete`.
- **Viewer hotkeys (for the human):** `Ctrl+]` prefix inside a browser pane — `l` URL bar, `g` grab element and send selector/HTML/screenshot to the adjacent coding-agent pane, `r` reload, `[`/`]` back/forward, `t` next tab, `p` pause/resume, `o` copy/show native WebRTC live view link (OSC 52 + OSC 8), `q` detach (keeps cloud browser running), `x` delete browser and exit.
- **Latest guide:** run `kernel rex skill` at any time to print the current version of this skill.
