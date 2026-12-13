# Kernel × Rex Architecture

This document explains what [Superlogical Rex](https://www.superlogical.com/rex/docs) is, how its plugin and terminal-protocol system works, how Kernel plugs cloud browsers into Rex today, and how we keep the integration low-maintenance without inventing a parallel API.

---

## 1. What Rex Is

Rex is a native, GPU-accelerated terminal emulator and persistent multiplexer built by Superlogical around **`libghostty`** (the MIT-licensed terminal engine extracted from Ghostty).

Unlike `tmux` or `screen`, which run inside a host terminal and re-encode VT streams through a second emulator, Rex splits into two native halves:

- **Rex Server** (Go): owns persistent sessions, windows, split/floating layouts, PTYs, Lua configuration, and the Control API. Sessions survive client restarts, network drops, and switching devices (e.g. macOS ↔ iOS).
- **Rex Clients** (Swift on macOS/iOS, Odin/DirectX on Windows): connect to one or more local or remote Rex servers over Unix sockets, SSH, or Tailscale and render terminal grids natively on the GPU via `libghostty`.

Every pane in Rex is modeled as a namespaced **block** (`session → window → layout of blocks`). Today the built-in block flavor is `com.superlogical.terminal.shell`, while the server protocol already supports arbitrary external block creators via `--block-dir`.

---

## 2. How Rex's Plugin & Extensibility System Works

Rex exposes four distinct extension surfaces. Kernel uses the first three today and is structured to adopt the fourth when it stabilizes.

### A. Lua 5.1 Configuration & Modules (`init.lua`)

The Rex server executes `~/.config/rex/init.lua` (or `$XDG_CONFIG_HOME/rex/init.lua`, `%AppData%\rex\init.lua` on Windows) in an embedded Lua 5.1 runtime. Modules placed beside `init.lua` load via standard `require("name")`.

Key `rex.*` APIs and runtime invariants:

| Surface | Behavior & Constraints |
| --- | --- |
| `rex.action{ name, title, args, run }` | Registers a named action in the Command Palette, keybindings, and CLI (`rex do`). Custom action names **cannot contain dots** (dotted names belong to clients/blocks). `args` accepts shorthand types (`"string?"`, `"integer?"`, `"boolean?"`, `"any?"`) or a **full JSON Schema** Lua table. |
| `rex.ui.pick` / `rex.ui.input` | Pauses `run(ctx, args)` and displays a native filterable picker (up to 2,000 items, unique `id` required) or text prompt on all connected Mac/iOS clients. **Must be called directly inside `run`** — never inside `pcall`, `rex.invoke`, `rex.on`, or key-bound closures. Wait time does not count against the 30s action timeout. |
| `rex.session.*` / `rex.layout.*` | Creates and focuses tabs (`new_window`), splits (`new_split`), and floating overlays (`new_layer`), lists blocks (`list_blocks`), and labels them (`set_block_label`). |
| `rex.exec(argv, opts)` | Runs subprocesses without a shell (no quoting/injection risk). `io.popen` and `os.execute` are disabled in Rex's Lua sandbox and raise errors. |
| `rex.set(key, val)` / `rex.match.*` | Sets server configuration at **load time only** (errors if called inside an action). Used for Program Resume trust rules (`resume.trust.<name>`). Newer than some preview builds, so plugins should feature-detect `if rex.set and rex.match then`. |
| `rex.on` / `rex.wait` / timers | Available only in standalone scripts run with `rex do <script.lua>`, **not** in `init.lua`. |

### B. Terminal Protocols (Rendered Natively by `libghostty` + Rex)

Because Rex's terminal engine is `libghostty` (Ghostty 1.4+ core), any program running inside a Rex terminal block has access to modern graphics, input, and lifecycle protocols:

- **Kitty Graphics Protocol (`ESC _ G ... ESC \`)**: 100% conformance with SIMD parsing and atomic in-place texture replacement (`i=1,p=1` overwrites an existing GPU texture without leaking memory). Rex also intercepts Kitty graphics on **remote servers** and streams them in-band to Mac/iOS clients. *(Rex does not support Sixel or iTerm2 inline images.)*
- **Synchronized Output (`CSI ? 2026 h` / `l`)**: brackets frame + status-bar redraws to eliminate tearing.
- **SGR-Pixels Mouse (`CSI ? 1003;1016 h`)**: reports mouse press, release, motion, and wheel events with exact **pixel** `(px, py)` coordinates rather than coarse cell coordinates (with `1006` cell fallback for non-Kitty terminals).
- **Kitty Keyboard Protocol (`CSI > 7 u`)** + **Bracketed Paste (`CSI ? 2004 h`)**: disambiguates Escape, Enter, Ctrl/Alt/Shift/Meta chords, and key press/repeat/release events.
- **OSC 7501 (Program Status Protocol)**: lets a program report structured state (`idle`, `working`, `done`, `blocked` with `kind=auth|permission|question`, `error`, `clear`). Rex shows spinners/badges on unfocused tabs and in the session picker. Every report replaces its record completely, so `app=kernel` is repeated on each report.
- **OSC 7577 (Program Resume Protocol)**: lets a program report a signed resume command (`pid`, `time`, base64 `argv`, `sha256(body .. ":" .. token)` using `OSC7577_TOKEN` from env). When matched by a `resume.trust.*` rule in `init.lua`, Rex re-runs the command automatically after a server restart.
- **OSC 2 / OSC 8 / OSC 52**: live tab titles (`OSC 2`), clickable hyperlinks (`OSC 8`), and client-side clipboard writes (`OSC 52`) that work across remote Rex servers and iOS.

### C. Agent & CLI Discoverability

Rex ships a built-in agent skill (`rex skill setup`) and session hook that injects `REX_BLOCK` into agent shells. Any coding agent inside a Rex tab discovers custom `init.lua` actions automatically:

- `rex actions --json` lists every registered `rex.action` with its `name`, `title`, `description`, and typed `args` schema.
- `rex do <action> key=value --json` runs the action in the agent's session and prints its Lua return table as JSON. When arguments are supplied, actions skip `rex.ui.*` prompts and run headlessly.

### D. Future Native Block Plugins (`--block-dir`)

Rex's Server API already defines `block_creator.list`, `options_schema`, `block.method`, `block.event` (`mouse`, `wheel`, `key`, `paste`, `focus`), and `data.connect` (typed subprotocol streams). Once Superlogical publishes the `--block-dir` plugin wire spec and adds a non-terminal video/webview client renderer, a Go plugin can register a native `sh.kernel.browser` block directly. Until then, Kitty Graphics inside a dedicated `shell = "none"` terminal block delivers a live interactive browser with zero upstream changes.

---

## 3. Emerging Rex Plugin Patterns & Best Practices

Community Rex plugins (`rex-worktrunk`, `rex-opener`, `rexamine`, `sesh`, `smart-splits-backend-rex`, `amber`, `rex_plugins`) have converged on several practical conventions that `kernel.lua` follows:

1. **Single `require("<name>").setup(opts)` entry point returning `M`** — composes cleanly with hand-edited `init.lua` files and emerging Rex plugin managers (e.g. Amber).
2. **Never bind keys by default** — register named actions only; accept an explicit opt-in prefix (`bind_prefix`) so plugins never clobber user keymaps.
3. **Feature-detect evolving Rex APIs** — guard newer globals (`if rex.set and rex.match and rex.match.name then ...`) so the same module loads cleanly on both Preview and Snapshot builds.
4. **Dual human + agent ergonomics** — prompt via `rex.ui.pick` / `rex.ui.input` only when arguments are omitted, and return structured tables so `rex do <action> ... --json` works headlessly for coding agents.
5. **Do not assume interactive shell `PATH` or env vars** — on macOS, the Rex server runs outside the user's interactive shell. Support an explicit `kernel_bin` override and rely on saved `kernel login` OAuth credentials rather than shell-only `KERNEL_API_KEY` exports.
6. **Clean up created external resources on failure** — if spawning a Rex block/layer fails after a cloud browser was created, delete the browser immediately so failed actions do not leak billed sessions.
7. **Deduplicate paginated picker items** — `rex.ui.pick` rejects lists containing duplicate `id` values, so offset-paginated list helpers deduplicate by ID across pages.

---

## 4. How Kernel Plugs In

The integration lives entirely inside `kernel/cli` as two collaborating layers: an embedded Lua module (`pkg/rex/`) and a CDP-to-Kitty terminal viewer (`pkg/browserview/`).

```mermaid
sequenceDiagram
  participant Client as Rex Client (Mac / iOS)
  participant Server as Rex Server (kernel.lua)
  participant Attach as kernel browsers attach (PTY)
  participant Cloud as Kernel Cloud Browser (CDP + API)

  Client->>Server: Command Palette or `rex do kernel_split ... --json`
  Server->>Cloud: `rex.exec("kernel browsers create -o json ...")`
  Server->>Attach: spawn terminal block (`shell = "none"`)
  Attach->>Server: OSC 7577 (signed resume) + OSC 7501 (working -> idle)
  Attach->>Cloud: Dial cdp_ws_url -> parallel visibility probe -> Page.startScreencast(jpeg)
  loop on compositor change
    Cloud-->>Attach: Page.screencastFrame (JPEG)
    Attach->>Cloud: Page.screencastFrameAck
    Attach->>Server: CSI ?2026h + chrome bar + Kitty APC (f=24,o=z,i=1,p=1) + CSI ?2026l
    Server-->>Client: GPU-rendered frame (local or remote in-band)
  end
  Client->>Server: SGR-1016 pixel click / Kitty key / bracketed paste
  Server->>Attach: PTY stdin (timestamped at read)
  Attach->>Cloud: Input.dispatchMouseEvent / Input.dispatchKeyEvent / Input.insertText
```

### Component 1: `pkg/rex/` & `cmd/rex.go`

- **`kernel rex install`** (`--dir`, `--force`, `--append-init`, `-o json`): writes the embedded `pkg/rex/kernel.lua` into Rex's config directory and optionally appends `require("kernel").setup()` to `init.lua`.
- **`kernel rex lua`**: prints the embedded `kernel.lua` source to stdout.
- **`kernel rex skill`** & **`kernel rex skill install`**: prints or installs `pkg/rex/SKILL.md` (`kernel-rex`) into detected coding-agent skill directories (`~/.claude/skills/kernel-rex`, `~/.agents/skills/kernel-rex`, or `--agent`/`--project`/`--dir`).
- **`kernel rex setup-prompt`**: prints a copy-pasteable onboarding prompt (`pkg/rex/SETUP_PROMPT.md`) for an agent running inside Rex.
- **9 registered Lua actions** (`category = "Kernel"`, dot-free names):
  - Session lifecycle & layout: `kernel_pick`, `kernel_new`, `kernel_split`, `kernel_float`, `kernel_attach`, `kernel_delete`.
  - Attachable resources: `kernel_profiles`, `kernel_proxies`, `kernel_vaults` (`list_only=true` returns JSON for agents; interactive selection launches a browser with the chosen resource attached; `kernel_vaults` uses `multiple = true`).
  - Block tracking: viewer blocks are labeled `<display> [kernel:<session_id>]` and use Rex's default close-on-exit behavior so `kernel_pick`/`kernel_attach` focus live panes without ever focusing a dead terminal.

### Component 2: `pkg/browserview/` & `cmd/browsers_attach.go`

`kernel browsers attach <id-or-name>` turns a terminal pane into a live browser viewport:

- **Target discovery & safe tab switching (`cdp.go`)**:
  - Kernel's `cdp_ws_url` is browser-level. On connect, `probePageTargets` attaches to candidate user pages concurrently and evaluates `document.visibilityState === "visible"` to select the foreground tab in one round trip.
  - `Ctrl+] t` uses a two-phase handoff (`PrepareNextPage` → `StartScreencastOn` → `CommitPreparedPage` / `AbortPreparedPage` + `Target.activateTarget`) so attach, enable, screencast-start, or mid-handoff target-close failures leave the previous tab and stream intact.
  - `Target.detachedFromTarget` and `Target.targetDestroyed` are classified atomically under the same `sessionMu` lock as commit; session IDs take precedence over reused target IDs, and stale page events from prior sessions are discarded.
  - `RedactCDPError` strips full WebSocket URLs, query tokens, and redirected `*url.Error.URL` fields so session bearer JWTs never persist in Rex scrollback.
- **Frame rendering & zero-copy transport (`transport.go`, `probe.go`, `tmux.go`, `tiles.go`, `kitty.go`, `coords.go`, `viewer.go`)**:
  - On TTY startup, `ProbeTerminal` queries `CSI > 0 q` (`XTVERSION`), `CSI ? 1016 $ p` (`DECRQM` SGR-Pixels), `CSI ? 2048 $ p` (in-band resize), and Kitty transmission media (`a=q,t=s` POSIX shared memory → `a=q,t=t` auto-deleted temp file → `t=d` inline fallback), preserving any typeahead unread bytes.
  - `PayloadWriter` hands raw RGB24 directly to local terminals via `/dev/shm` (`t=s` on Linux) or `tty-graphics-protocol-kernel-*` temp files (`t=t` on macOS/Linux) to skip base64 + zlib, falling back to reusable-writer zlib+base64 inline chunks (`t=d`), and wraps APC/OSC sequences in `\x1bPtmux;...\x1b\\` when running under tmux.
  - `TileGrid` diffs decoded frames on a non-overlapping 256×256 tile grid (scaled for >3024×1964 Rex windows, with a per-channel JPEG tolerance and 500 MB/s Rex throughput pacing), skipping identical frames (0 bytes), emitting only changed tiles, and falling back to a single full frame when >70% of the viewport changes. Non-Kitty terminals fall back to 24-bit Unicode half-blocks (`▀`).
  - `--fit-viewport` resizes the browser's **real display** via the Kernel API (`svc.Update` viewport) with a 400ms resize debounce and automatic Chrome-chrome-height measurement — deliberately avoiding CDP `Emulation.setDeviceMetricsOverride`, which creates a detectable window/page size mismatch.
- **Native feel: cursors, element grab, zero-Lua splits, Rex zoom avoidance & macOS trackpad (`cursor.go`, `grab.go`, `pkg/termctl/`, `native_scroll_*.go`)**:
  - **Real OS mouse cursors (`OSC 22`)**: installs a passive rAF-throttled CDP cursor watcher (`Runtime.addBinding`) that emits `ESC ] 22 ; <shape> ST` on hover changes (with macOS Ghostty fallback mapping) and restores `text` on exit.
  - **Send element to adjacent agent (`Ctrl+] g`)**: injects a private isolated-world shadow-DOM element highlight overlay via CDP (clicks are intercepted in Go so zero real clicks reach the page), captures a scroll-aware cropped PNG screenshot (`Page.captureScreenshot` clip, stored in a private per-user cache directory `os.UserCacheDir()/kernel/grabs` pruned to the last 10 files), verifies an adjacent same-tab coding agent (`claude`, `codex`, `pi`, `opencode`, `gemini`, `cursor`, etc.) via `pkg/termctl`, and pastes a single-line redacted prompt (selector, URL, text or shallow allowlisted HTML snippet, screenshot path) directly into that pane (or falls back to `OSC 52` clipboard).
  - **Zero-Lua `--split right|left|down|up` (`pkg/termctl/`, `cmd/browsers_split.go`)**: both `kernel browsers create --split` and `kernel browsers attach --split` detect Rex (`REX_BIN_DIR`/`REX_BLOCK`), tmux, Kitty, WezTerm, or Ghostty and open a side-by-side live browser pane without requiring `kernel.lua`.
  - **Rex zoom-bar avoidance (`termctl.WatchRexZoom`)**: watches `rex events -s $REX_SESSION --json` so row-1 chrome reserves 6 columns on the right whenever the pane is zoomed (`Cmd+E`), avoiding Rex's floating zoom controls.
  - **macOS native trackpad smooth scroll & pinch (`native_scroll_darwin.go`, `native_scroll_helper.swift`)**: opt-in via `KERNEL_BROWSER_NATIVE_SCROLL=1` (standard pane-scoped SGR wheel events are used by default because macOS global `NSEvent` monitors cannot distinguish sibling split-pane bounds inside a shared terminal window). When opted in on a local macOS terminal, lazily compiles an embedded AppKit helper via `swiftc` into `~/.cache/kernel/` (preserving `CGO_ENABLED=0` cross-compilation; auto-disabled over SSH or without Command Line Tools) to forward pixel-smooth trackpad scroll and pinch zoom while focused, deduplicating matching SGR wheel ticks.
- **Resilience (`viewer.go`)**:
  - Vault fills (such as 1Password) can briefly sever CDP control surfaces. When `Reconnect` is wired (default in `cmd/browsers_attach.go`), stream loss enters non-blocking exponential-backoff redialing while keeping `Ctrl+] q/x/o` responsive, exiting cleanly if the session returns 404 (`ErrSessionGone`).
  - Stdin is read via `github.com/muesli/cancelreader` and canceled before exit so the viewer never steals terminal replies meant for subsequent shell output.
- **Input & local commands (`input.go`, `viewer.go`)**:
  - Raw stdin chunks are timestamped at `Read()` time before synchronous RPCs so double/triple-click detection survives >200ms CDP RTT, and buffered pre-paint input (including fragmented escape sequences and split bracketed pastes) is gated against the new tab's first-frame paint timestamp.
  - High-volume `mouseMoved` bursts are coalesced and `mouseMoved`/`mouseWheel` use fire-and-forget CDP `send()` so pointer motion never stalls on round trips. Out-of-bounds releases after an in-image press clamp to the viewport edge so drags never stick.
  - `Ctrl+]` local commands: `l` inline URL bar (select-all on open), `r` reload, `[`/`]` history, `t` next tab, `p` pause/resume, `o` live view (inside Rex or remote/headless sessions, always emits OSC 52 clipboard + clickable OSC 8 link on a reserved row 1 rather than invoking a server-local OS opener), `q` detach, `x` delete session and exit.
- **Rex lifecycle protocols (`osc.go`)**:
  - Emits `OSC 2` tab titles, `OSC 7501` status (`working` on connect/main-frame navigation, `idle` once settled, `blocked:kind=question` on JS dialogs, `error` on disconnect, `clear` on clean exit), and signed `OSC 7577` resume commands (`OSC7577_TOKEN` is read once and unset from env; `argv[0]` preserves the launch executable and effective `KERNEL_PROJECT`).

---

## 5. Minimizing Specialized Rex API Maintenance

We should **not** maintain a parallel Kernel API inside Rex. Two rules keep maintenance near zero:

### 1. Strict Responsibility Boundary

- **Belongs in Rex (`rex.action`)**: only operations that touch Rex multiplexer state or native client UI — creating/focusing/splitting/floating/closing browser panes, presenting `rex.ui.pick` pickers for sessions/profiles/proxies/vaults, and registering `resume.trust`.
- **Stays in `kernel` CLI / MCP**: all browser automation (`playwright`, `repl`, `webmcp`, `fs`, `logs`, `replays`, `computer`, `vaults items`). Coding agents inside Rex already have `kernel` in their shell and use the `session_id` returned by `rex do`.

### 2. Automatically Mapping `kernel browsers create` / `attach` Flags to Rex

Today, `CREATE_ARGS`, `build_create_argv`, `build_attach_argv`, and `resume.trust.kernel.flags` in `pkg/rex/kernel.lua` mirror Cobra flags already defined in `cmd/browsers.go` and `cmd/browsers_attach.go` (which themselves track the Stainless-generated `kernel-go-sdk` from Kernel's OpenAPI spec).

Because Rex's `rex.action{ args = ... }` natively accepts a **JSON Schema Lua table**, that duplication can be eliminated without inventing a new API:

1. **Generate a flag manifest directly from Cobra** (via `//go:generate` into an embedded JSON file, with a unit test asserting zero drift against `browsersCreateCmd.Flags()` and `newBrowsersAttachCommand().Flags()`): each entry records `{ lua_key, flag, schema_type, repeatable, description }`.
2. **Drive `kernel.lua` from that manifest**:
   - Build the `args` JSON Schema table for `kernel_new` / `kernel_split` / `kernel_float` directly from the manifest (plus a small ~5-key ergonomic alias table: `url → --start-url`, `profile → --profile-name`, `proxy → --proxy-name`, `vaults → --vault`).
   - Build `build_create_argv`, `build_attach_argv`, and `resume.trust.kernel.flags` with a single generic loop over the manifest instead of hand-written `if opts.<flag>` branches.
3. **Future `--block-dir` upgrade path**: when Superlogical ships the executable block-plugin protocol, the same Go Cobra/SDK metadata directly serves `options_schema` in `block_creator.list`, retiring the Lua flag glue entirely.

---

## 6. Package Layout & Testing

```text
cmd/
  browsers_attach.go      # `kernel browsers attach <id-or-name>` + Kernel API resize/reconnect wiring
  rex.go                  # `kernel rex install | lua | skill | skill install | setup-prompt`
  rex_test.go             # CLI auth-exemption, install/skill/setup-prompt, resume argv tests

pkg/rex/
  kernel.lua              # Zero-dependency Lua 5.1 module for Rex init.lua
  SKILL.md                # Agent skill installed by `kernel rex skill install`
  SETUP_PROMPT.md         # Agent setup prompt printed by `kernel rex setup-prompt`
  embed.go / embed_test.go
  skill.go / skill_test.go

pkg/browserview/
  cdp.go                  # Browser/page CDP WebSocket client, parallel tab probe, two-phase switch, redaction
  viewer.go               # PTY raw loop, Kitty/halfblock paint, real display fit, reconnect, input gating
  kitty.go                # Kitty Graphics (zlib RGB24, 4096B chunks, ?2026 sync) + halfblock fallback
  coords.go               # Letterbox geometry + SGR-1016 pixel & SGR-1006 cell coordinate mapping
  input.go                # Streaming SGR mouse, Kitty keyboard, legacy VT, bracketed paste, Ctrl+] prefix
  osc.go                  # OSC 2, OSC 8, OSC 52, OSC 7501, and signed OSC 7577 encoders
  term_unix.go / term_other.go
  *_test.go               # Unit + in-process mock CDP WebSocket tests (race-tested)
```

### Verification Commands

```sh
go vet ./...
go test -race ./pkg/browserview/... ./pkg/rex/...
go test -run 'TestRex|TestBrowsersAttach' ./cmd/...
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/kernel
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/kernel
make test
```
