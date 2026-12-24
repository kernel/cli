<p align="center">
  <img src="https://raw.githubusercontent.com/kernel/kernel-images/main/static/images/logo-kernel-light.svg" alt="Kernel Logo" width="55%">
</p>

<p align="center">
  <img alt="GitHub License" src="https://img.shields.io/github/license/kernel/cli">
  <a href="https://discord.gg/FBrveQRcud"><img src="https://img.shields.io/discord/1342243238748225556?logo=discord&logoColor=white&color=7289DA" alt="Discord"></a>
  <a href="https://x.com/juecd__"><img src="https://img.shields.io/twitter/follow/juecd__" alt="Follow @juecd__"></a>
  <a href="https://x.com/rfgarcia"><img src="https://img.shields.io/twitter/follow/rfgarcia" alt="Follow @rfgarcia"></a>
</p>

# Kernel CLI

The Kernel CLI is a fast, friendly command‑line interface for Kernel — the platform that provides sandboxed, ready‑to‑use Chrome browsers for browser automations and web agents.

Sign up at [kernel.sh](https://www.kernel.sh/) and read the [docs](https://www.kernel.sh/docs/introduction).

## What's Kernel?

Kernel provides sandboxed, ready-to-use Chrome browsers for browser automations and web agents. This CLI helps you deploy apps, run actions, manage browsers, and access live views.

### What you can do with the CLI

- Create new Kernel applications from templates
- Deploy and version apps to Kernel
- Invoke app actions (sync or async) and stream logs
- Create, list, view, and delete managed browser sessions
- Get a live view URL for visual monitoring and remote control
- Search the web across providers and retrieve page content for results

## Installation

Install the Kernel CLI using your favorite package manager:

```bash
# Using brew (recommended)
brew install onkernel/tap/kernel

# Using pnpm
pnpm install -g @onkernel/cli

# Using npm
npm install -g @onkernel/cli
```

Verify the installation:

```bash
which kernel
kernel --version
```

## Quick Start

1. **Create a new Kernel app:**

   ```bash
   kernel create
   ```

2. **Authenticate with Kernel:**

   ```bash
   kernel login
   ```

3. **Deploy your app:**

   ```bash
   kernel deploy index.ts
   ```

4. **Invoke your app:**
   ```bash
   kernel invoke my-app action-name --payload '{"key": "value"}'
   ```

## Authentication

### OAuth 2.0 (Recommended)

The easiest way to authenticate is using OAuth:

```bash
kernel login
```

This prints a one-time code and a URL, and opens the URL in your browser when it can. Sign in there, confirm the code matches the one in your terminal, and approve the login. On a remote or headless machine, or with `--no-browser`, open the URL on any device instead. Choose organization-wide access or restrict the login to one project. Your credentials are securely stored, automatically refreshed, and retain the selected scope until you log in again.

When the issuer advertises ES256 DPoP, a new login binds the tokens to a signing key on this machine. Existing Bearer logins stay Bearer until you run `kernel login --force`. The CLI saves the signing key separately in the OS keychain, falling back to an owner-only file in `~/.config/kernel` if the keychain is unavailable. Protect the entire directory. If you lose the key, sign in again. `kernel logout` removes the saved login and its key.

### API Key

You can also authenticate using an API key:

```bash
export KERNEL_API_KEY=<YOUR_API_KEY>
```

Create an API key from the [Kernel dashboard](https://dashboard.onkernel.com).

### Workload identity federation

A CI job or other workload can authenticate without a stored API key. Set `KERNEL_FEDERATION_RULE_ID` to a federation rule (see `kernel workload-identity federation-rules`), and the CLI exchanges the workload's own identity token for a short-lived Kernel access token:

```yaml
# GitHub Actions
permissions:
  id-token: write
steps:
  - run: kernel browsers list
    env:
      KERNEL_FEDERATION_RULE_ID: wifr_...
```

| Variable | Purpose |
| --- | --- |
| `KERNEL_FEDERATION_RULE_ID` | The federation rule to authenticate with. Turns federation on. |
| `KERNEL_IDENTITY_TOKEN_SOURCE` | Where the identity token comes from: `github_actions`, `gcp_metadata`, `aws_sts`, `file` or `env`. When unset: `KERNEL_IDENTITY_TOKEN_FILE` if set, then `KERNEL_IDENTITY_TOKEN`, then GitHub Actions when the job exposes an OIDC token. |
| `KERNEL_IDENTITY_TOKEN_FILE` | Path of a file holding the identity token, read again for every exchange. |
| `KERNEL_IDENTITY_TOKEN` | A literal identity token. |
| `KERNEL_IDENTITY_TOKEN_AUDIENCE` | Audience the built-in sources request. Defaults to the authorization server URL. |
| `KERNEL_FEDERATION_TOKEN_CACHE` | Set to `off` (or `false`, `0`, `no`) to exchange a new access token in every command instead of caching it. |

The CLI authenticates with the first of these that is configured: `KERNEL_API_KEY`, then `KERNEL_FEDERATION_RULE_ID`, then the login saved by `kernel login`. When `KERNEL_FEDERATION_RULE_ID` is set and the exchange fails, the command fails. It does not fall back to a saved login. `kernel auth` shows which one is in use.

Each command is a new process, so the access token is cached between commands until 60 seconds before it expires. If the API rejects a cached token, the command fails, the CLI drops the token, and the next command exchanges a new one. A request is never sent twice. A token is cached only where it can be tied to the workload that obtained it:

| Identity token source | Cached | Where | Reused only by |
| --- | --- | --- | --- |
| `github_actions` | Yes, when `RUNNER_TEMP` is set | A file under `RUNNER_TEMP`, which the runner empties for every job | The same job: same repository, run, attempt, job name and OIDC request credentials |
| `file` | Yes | Next to the saved login: the OS keychain, or a file in `~/.config/kernel` that only you can read. Under `RUNNER_TEMP` in a GitHub Actions job. | A process whose token file has the same path and holds the same identity token |
| `env` | Yes | As for `file` | A process with the same `KERNEL_IDENTITY_TOKEN` |
| `aws_sts`, `gcp_metadata` | No | | |

The cache entry is also specific to the federation rule, the authorization server, the API URL and `KERNEL_IDENTITY_TOKEN_AUDIENCE`. It never replaces the saved login.

## Commands Reference

### Global Flags

- `--version`, `-v` - Print the CLI version
- `--no-color` - Disable color output
- `--log-level <level>` - Set log level (trace, debug, info, warn, error, fatal, print)
- `--project <id-or-name>` - Scope requests to a project by ID or exact name (or set `KERNEL_PROJECT`). A non-empty flag overrides the environment variable. The selector is sent to the API as `X-Kernel-Project`, without a client-side project lookup. Project-scoped API keys and OAuth tokens cannot switch projects.

## JSON Output

Many commands support JSON output for scripting and automation. Use `--output json` or `-o json` to get machine-readable output:

```bash
# Get browser session details as JSON
kernel browsers create -o json

# List apps as JSON
kernel app list -o json

# Deploy with JSONL streaming output (one JSON object per line)
kernel deploy index.ts -o json
```

Commands with JSON output support:
- **Browsers**: `create`, `list`, `get`, `view`
- **Browser Pools**: `create`, `list`, `get`, `update`, `acquire`
- **Profiles**: `create`, `list`, `get`, `update`
- **Extensions**: `upload`, `list`
- **Proxies**: `create`, `list`, `get`, `update`, `check`
- **API Keys**: `create`, `list`, `get`, `update`, `rotate`
- **Auth Connections**: `timeline`
- **Vaults**: `create`, `list`, `get`, `credentials create/update`, `items list/get/events/invoke` (including `collect`, `fill`, `webmcp_invoke`, and `prepare_checkout`), `wallets create/payment-methods`, `cards create/update` (display-safe public fields only)
- **Projects**: `update`
- **Org**: `limits get/set`
- **Apps**: `list`, `history`
- **Deploy**: `deploy` (JSONL streaming), `history`
- **Invoke**: `invoke` (JSONL streaming), `history`
- **Browser Sub-commands**: `replays list/start`, `process exec/spawn`, `fs file-info/list-files`, `webmcp list`, `webmcp custom-tools list/add` (`webmcp invoke` always prints JSON output)
- **Browser NDJSON streaming**: `telemetry stream`

### Search

Search commands always return the full API response as JSON, including results,
warnings, provider attempts, usage, and expiry. They use the normal API key or
OAuth authentication and global `--project` scope. Your organization must have
Search API access enabled.

```bash
# Discover currently configured providers and capabilities
kernel search providers

# Automatic routing
kernel search "Playwright browser automation" --max-results 5

# Retrieve a retained result without another provider call or search charge
kernel search get srch_01jsearchresult

# Use portable filters or other advanced request fields
kernel search --request '{"query":"browser automation","include_domains":["example.com"],"strict_params":true}'

# Fetch content for the top results of a retained search
kernel search contents srch_01jsearchresult --limit 3 --content-source browser
```

- `--max-results` accepts 1–100; the API may clamp it to the provider cap.
- `--request` accepts the complete Search API JSON object, including `max_results`,
  typed strategies (`auto`, `pinned`, or `fallback`), portable filters, `content`,
  `include_raw`, date/locale filters, and provider-specific options. It cannot be
  combined with a positional query, `--provider`, or `--max-results`. Provider-specific
  and advanced request validation is performed by the API.
- Create requests are not automatically retried, to avoid duplicate billable
  searches after an ambiguous failure. If a request fails ambiguously, use
  `search get` only when the API returned a retained search ID.
- Retained searches return 404 when missing, expired, or inaccessible.
- `search contents <id>` retrieves content for selected results of a retained
  search. Provide exactly one of `--result-ids` (in desired response order) or
  `--limit` (top N results, 1–100). `--timeout-ms` sets the overall deadline
  (1000–120000). Content options: `--content-source` (`auto`, `provider`, or
  `browser`; default `auto`), `--content-format` (`markdown` or `text`),
  `--content-max-chars`, `--content-max-age-hours`, `--content-timeout-ms`,
  `--content-browser-id` (reuse an existing browser session), and
  `--content-browser-mode` (`curl` or `render`). When no browser ID is given and a
  result needs browser retrieval, Kernel creates a temporary browser for the
  request; it is billed like any other browser. Requests are not automatically
  retried.
- To search for a literal query equal to a subcommand name (`get` or `providers`),
  use `--request '{"query":"providers"}'`.

### Authentication

- `kernel login [--force] [--no-browser]` - Login via OAuth 2.0 with a one-time code; `--no-browser` prints the login URL without opening a browser
- `kernel logout` - Clear stored credentials
- `kernel auth` - Check authentication status and which credential is in use (API key, workload identity or saved login)

### App Creation

- `--name <name>`, `-n` - Name of the application
- `--language <language>`, `-l` - Sepecify app language: `typescript`, or `python`
- `--template <template>`, `-t` - Template to use:
  - `sample-app` - Basic template with Playwright integration
  - `captcha-solver` - Template demonstrating Kernel's auto-CAPTCHA solver
  - `stagehand` - Template with Stagehand SDK (TypeScript only)
  - `ehr-system` - EHR system automation demo with Playwright/OpenAI (TypeScript only)
  - `browser-use` - Template with Browser Use SDK (Python only)
  - `lead-scraper` - Google Maps lead scraper using Browser Use (Python only)
  - `anthropic-computer-use` - Anthropic Computer Use prompt loop
  - `openai-computer-use` - OpenAI Computer Use Agent sample
  - `gemini-computer-use` - Implements a Gemini computer use agent (TypeScript only)
  - `openagi-computer-use` - OpenAGI Lux computer-use models (Python only)
  - `claude-agent-sdk` - Claude Agent SDK browser automation agent

### App Deployment

- `kernel deploy <file>` - Deploy an app to Kernel

  - `--version <version>` - Specify app version (default: latest)
  - `--force` - Allow overwriting existing version
  - `--env <KEY=VALUE>`, `-e` - Set environment variables (can be used multiple times)
  - `--env-file <file>` - Load environment variables from file (can be used multiple times)
  - `--output json`, `-o json` - Output JSONL (one JSON object per line for each event)

- `kernel deploy logs <deployment_id>` - Stream logs for a deployment

  - `--follow`, `-f` - Follow logs in real-time (stream continuously)
  - `--since`, `-s` - How far back to retrieve logs. Duration formats: ns, us, ms, s, m, h (e.g., 5m, 2h, 1h30m). Timestamps also supported: 2006-01-02, 2006-01-02T15:04, 2006-01-02T15:04:05, 2006-01-02T15:04:05.000
  - `--with-timestamps`, `-t` - Include timestamps in each log line

- `kernel deploy history [app_name]` - Show deployment history
  - `--limit <n>` - Max deployments to return (default: 100; 0 = all)
  - `--output json`, `-o json` - Output raw JSON array

### App Management

- `kernel invoke <app> <action>` - Run an app action

  - `--version <version>`, `-v` - Specify app version (default: latest)
  - `--payload <json>`, `-p` - JSON payload for the action
  - `--payload-file <path>`, `-f` - Read JSON payload from a file (use `-` for stdin)
  - `--sync`, `-s` - Invoke synchronously (timeout after 60s)
  - `--output json`, `-o json` - Output JSONL (one JSON object per line for each event)

- `kernel app list` - List deployed apps

  - `--name <app_name>` - Filter by app name
  - `--version <version>` - Filter by version
  - `--output json`, `-o json` - Output raw JSON array

- `kernel app history <app_name>` - Show deployment history for an app
  - `--limit <n>` - Max deployments to return (default: 100; 0 = all)
  - `--output json`, `-o json` - Output raw JSON array

### Logs

- `kernel logs <app_name>` - View app logs
  - `--version <version>` - Specify app version (default: latest)
  - `--follow`, `-f` - Follow logs in real-time
  - `--since <time>`, `-s` - How far back to retrieve logs (e.g., 5m, 1h)
  - `--with-timestamps` - Include timestamps in log output

### Browser Management

- `kernel browsers list` - List running browsers
  - `--query <q>` - Search by name, session ID, profile ID, proxy ID, or pool name
  - `--region us-east|us-west|eu-west|ap-southeast` - Filter by geographic region; omit to list sessions in all regions
  - `--tag <KEY=VALUE>` - Filter by tag, repeatable; a session must match every pair
  - `--output json`, `-o json` - Output raw JSON array
- `kernel browsers create` - Create a new browser session
  - `-s, --stealth` - Launch browser in stealth mode to avoid detection
  - `-H, --headless` - Launch browser without GUI access
  - `--kiosk` - Launch browser in kiosk mode
  - `--region us-east|us-west|eu-west|ap-southeast` - Geographic region for the session. Fixed once the session is created; requires a Start-Up or Enterprise plan and defaults to `us-east`.
  - `--private-host <host>` - Destination the browser reaches directly through the session's own network instead of Kernel-managed egress, for private hosts on a VPN or tunnel the session joins (repeatable or comma-separated, max 32). Accepts hostname patterns (`*.example.ts.net`), IPs (`10.1.30.63`, `[fd00::1]`), and private CIDRs (`100.64.0.0/10`). Replaces the default private ranges (RFC1918, `100.64.0.0/10`, `fc00::/7`); omit to keep them. Fixed once the session is created. Unrelated to a proxy's `--bypass-host`, which only chooses between upstream proxy and Kernel-managed direct egress.
  - `--allowed-host <host>` - Set an egress allowlist at creation: the only destinations the browser may reach through Kernel-managed egress (repeatable or comma-separated, max 100). Other destinations are refused with a 403 whose `X-Kernel-Proxy-Error` header is `network_policy_denied`. Filters Kernel-managed egress only, not all browser VM traffic. Accepts exact hostnames (`example.com`), a leading wildcard that matches subdomains but not the domain itself (`*.example.com`), public IPs (`8.8.8.8`, `[2001:4860:4860::8888]`), and public CIDRs (`8.8.4.0/24`); no ports, paths, or schemes. `--start-url` must be allowed. Omit for unfiltered egress; an empty list is invalid. Requires proxy v3; cannot be combined with `--pool-id` or `--pool-name`, even with `--yes` (set the allowlist on the pool with `kernel browser-pools create/update --allowed-host`). An existing list can be replaced or removed later with `browsers update --allowed-host` / `--clear-allowed-hosts`, but cannot be added later if omitted at creation or removed.
  - `--proxy-route '<host>[,<host>...]=<proxy>'` - Route matching browser requests through a selected proxy (repeatable, max 10 routes with 1–50 hosts each). Example: `--proxy-route 'api.ipify.org,*.ipify.org=name:my-dc-proxy'`. The proxy is an ID by default; use `id:<id>` or `name:<name>` explicitly. Exact hostnames beat wildcards; longer wildcard suffixes beat shorter ones. `*.example.com` matches subdomains, not `example.com`. Matching ignores case and ports. Unmatched hosts use `--proxy-*` or default egress. Routes apply from the start of the session, including to `--start-url`. Routes are create-only and cannot be combined with `--pool-id`/`--pool-name`; configure them on the pool instead.
  - `--start-url <url>` - Initial page to open on launch
  - `--timezone <iana>` - Session timezone, e.g. `Europe/Berlin`. Defaults to the browser region's timezone
  - `--locale <bcp47>` - Session locale used for languages and date and number formatting, e.g. `de-DE`. Defaults to the browser region's locale
  - `--proxy-id <id>` / `--proxy-name <name>` - Use that proxy for the session regardless of stealth (mutually exclusive with each other and with `--proxy-mode`)
  - `--proxy-mode direct|default` - Egress mode instead of a selected proxy: `direct` for no proxy regardless of stealth, `default` for the stealth-derived default (Kernel's stealth proxy with `--stealth`, direct egress otherwise). Omit all proxy flags to get the default.
  - `--name <name>` - Optional unique name for the session (used to find it later by name; can be changed with `browsers update --name`)
  - `--tag <KEY=VALUE>` - Set a tag on the session, repeatable; up to 50 pairs
  - `--vault <id-or-name>` - Attach a project-owned vault at creation (repeatable, max 20). Uses the API's effective project unless `--project` or `KERNEL_PROJECT` selects one. Cannot be combined with pool flags, even with `--yes`; vault bindings cannot be added to existing sessions.
  - `--pool-id <id>` - Acquire a browser from the specified pool (mutually exclusive with --pool-name; ignores other session flags). `--name`/`--tag` still apply to the acquired session.
  - `--pool-name <name>` - Acquire a browser from the pool name (mutually exclusive with --pool-id; ignores other session flags)
  - `--telemetry=all` - Enable telemetry for all categories
  - `--telemetry=off` - Disable telemetry
  - `--telemetry=<list>` - Per-category config, e.g. `--telemetry=network=on,page=off`
  - `--telemetry-export-otlp <id-or-name>` - Export captured telemetry over OTLP to one of the org's configured destinations. Implies `--telemetry=all` when `--telemetry` is not set, since export requires capture. Use `--telemetry-export-otlp=off` to disable export.
  - `--telemetry-storage on|off` - Whether to persist captured telemetry to Kernel storage (default on). `off` requires `--telemetry-export-otlp <id-or-name>` in the same command, so events are only available on the live stream and through the export. Cannot be changed after the browser is created.
  - `--chrome-policy <json>` - Custom Chrome enterprise policy as a JSON object. Kernel-managed policies (extensions, proxy, automation) are rejected server-side.
  - `--chrome-policy-file <path>` - Read the Chrome enterprise policy from a file (use `-` for stdin). Mutually exclusive with `--chrome-policy`.
  - `--start-replay` - Start replay recording when the browser is created. With `--pool-id` or `--pool-name`, overrides the pool's default for this acquisition; use `--start-replay=false` to disable it
  - `--output json`, `-o json` - Output raw JSON object
  - _Note: When a pool is specified, omit other session configuration flags—pool settings determine profile, proxy, viewport, etc._
- `kernel browsers delete <id-or-name>` - Delete a browser by ID or name
- `kernel browsers view <id-or-name>` - Get live view URL for a browser by ID or name
  - `--output json`, `-o json` - Output JSON with liveViewUrl
- `kernel browsers live-view create <id-or-name>` - Create a live view URL with read-only or control access to a headful browser. The URL opens only the live view (not CDP, WebDriver, or other browser endpoints) and cannot be revoked before it expires, so treat it as a credential
  - `--scope read|control` - `read` shows the browser without accepting input; `control` also lets the viewer drive it (default: `read`)
  - `--ttl-seconds <n>` - Seconds until the URL expires (1-31536000). Omit to keep it valid until the browser is deleted or, for a pooled browser, released
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers get <id-or-name>` - Get detailed browser session info by ID or name
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers update <id-or-name>` - Update a running browser session by ID or name
  - `--name <name>` - Set a new unique name for the session (mutually exclusive with `--clear-name`)
  - `--clear-name` - Clear the session name
  - `--tag <KEY=VALUE>` - Set a tag, repeatable; up to 50 pairs. Replaces the entire tag set (not merged); mutually exclusive with `--clear-tags`
  - `--clear-tags` - Remove all tags from the session
  - `--timezone <iana>` - Set the session timezone, e.g. `America/Los_Angeles`. Applies without restarting the browser; mutually exclusive with `--clear-timezone`
  - `--clear-timezone` - Clear the timezone override and use the browser region's default
  - `--locale <bcp47>` - Set the session locale, e.g. `de-DE`. Applies without restarting the browser; mutually exclusive with `--clear-locale`
  - `--clear-locale` - Clear the locale override and use the browser region's default
  - `--telemetry=all` - Enable telemetry for all categories
  - `--telemetry=off` - Disable telemetry
  - `--telemetry=<list>` - Per-category config, e.g. `--telemetry=network=on,page=off`
  - `--proxy-id <id>` / `--proxy-name <name>` - Switch the session to that proxy regardless of stealth (mutually exclusive with each other and with `--proxy-mode`)
  - `--proxy-mode direct|default` - Change egress mode: `direct` for no proxy regardless of stealth, `default` to restore the browser default after using a selected proxy. Changing the proxy does not change stealth or CAPTCHA solver behavior.
  - `--clear-proxy` - Drop the selected proxy and restore the browser default (same as `--proxy-mode=default`)
  - `--disable-default-proxy` - Connect directly instead of through the default stealth proxy (same as `--proxy-mode=direct`); use `--disable-default-proxy=false` to restore the default
  - `--allowed-host <host>` - Replace an existing egress allowlist only (repeatable or comma-separated, max 100), using the same entry rules as `browsers create --allowed-host`. PATCH cannot add an allowlist to a browser created without one or after removal. Omission leaves the existing list unchanged; an empty list is invalid. Applies without restarting the browser: new requests to destinations no longer allowed are normally refused within a few seconds and open connections to them are closed within about 30 seconds, but propagation can take up to 10 minutes during a deployment. Filters Kernel-managed egress only, not all browser VM traffic. `--start-url` in the same update must be allowed by the new list. Requires a browser created with proxy v3. Supported on leased pooled browsers: the pool's allowlist is restored before reuse, or the browser is destroyed if it cannot be safely restored. Mutually exclusive with `--clear-allowed-hosts`
  - `--clear-allowed-hosts` - Remove the egress allowlist and return to unfiltered egress. Once removed, an allowlist cannot be added back to that browser
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers curl <id> <url>` - Make HTTP requests through a browser session's Chrome network stack
  - `-X, --request <method>` - HTTP method (default: GET; defaults to POST when `--data` is set)
  - `-H, --header <header>` - HTTP header, repeatable (`"Key: Value"` format)
  - `-d, --data <body>` - Request body
  - `--data-file <path>` - Read request body from file
  - `--max-time <seconds>` - Maximum time allowed for the request (default: 30)
  - `-o, --output <path>` - Write response body to file
  - `-I, --head` - Fetch headers only
  - `-i, --include` - Include response headers in output
  - `-D, --dump-header <path>` - Write received headers to file (use `-` for stdout)
  - `-w, --write-out <format>` - Output text after completion; supports `%{http_code}`, `%{response_code}`, `%{time_total}`, and `%{size_download}`
  - `-f, --fail` - Fail with no body output on HTTP errors
  - `-s, --silent` - Suppress progress output
  - _Note: redirects are followed automatically by Chromium._

### Vaults

Vault commands **collect user credentials and manage payment credentials; fill does not submit website forms**.

#### User credentials

Create a vault for the end user, attach it when creating a browser, then navigate to the
sensitive form. Define the observed fields in the website's natural top-to-bottom order;
the collection form renders this array order unchanged. Add optional non-secret labels for
human-readable form text; stable names remain the state, update, and fill keys. Omit values
for user collection:

```sh
kernel vaults create --name user-vault
kernel browsers create --vault user-vault
kernel vaults credentials create user-vault login --spec-file - <<'JSON'
{"description":"Hacker News","fields":[{"name":"username","label":"Username","type":"text","required":true,"sensitive":false},{"name":"password","label":"Password","type":"password","required":true,"sensitive":true}]}
JSON
kernel vaults items get user-vault login --wait 60 -o json
kernel vaults items invoke user-vault login fill --spec-file - <<'JSON'
{"browser_id":"<browser-id>","fields":[{"field":"username","selector":"#username"},{"field":"password","selector":"#password"}]}
JSON
```

Present the returned collection URL to the user before waiting for `ready`. It is a
bearer credential: share it only with that user. Readiness means required values are
populated, not that login succeeded. `fill` requires an already-open page and never
navigates or submits it. Optional `page_url` selects the exact page; cards require it.
Fill is safe to retry after a failed/unknown outcome; do not fall back to aliases.
Once ready, use `fill` for ordinary web forms. When the item advertises `webmcp_invoke`, use
`items webmcp invoke` instead to bind credential fields to existing `null` inputs of a live
WebMCP tool; the tool may submit or have other side effects (see
[Invoke WebMCP tools with vault fields](#invoke-webmcp-tools-with-vault-fields)).
1Password credentials use their own advertised `1pw_*` operations instead.

Create specs list `fields` as an ordered array. Each entry carries a stable `name`
(letters, digits, and underscores, starting with a letter) that keys values, updates,
and fills. Order is preserved: list fields in the same top-to-bottom order as the
website, because the collection form renders that order unchanged. An optional `label`
supplies non-secret display text for that field on the collection form; it never
affects value keys, updates, or fills. Use a single trimmed line of at most 128 UTF-8
bytes, and it is returned as metadata in `get`/`list` output.

Use `credentials update <vault> <key> --version <version> --spec-file changes.json`
with a spec such as `{"fields":{"password":{"value":"replacement"}}}`; update specs key
`fields` by name rather than using the ordered array. Keep actual
secrets in protected files or stdin, never shell arguments. Omission preserves values;
null or an empty string clears supported fields, including required text/email/password fields (returning them to pending collection). The form still requires nonempty required inputs. Field definitions cannot change. Stale versions fail,
without retries. `items invoke <vault> <key> collect` reopens the full form without
clearing values; compare versions to observe edits to already-ready items. When an update
is bound to an earlier read, also pass `--expected-item-id <id>` to reject a replacement
item at the same key. Neither precondition is refreshed automatically.

Do not use credential items to store, collect, or fill credit card data, including card numbers (PANs), security codes (CVV/CVC), or expiration dates. Use wallet and card item types for credit cards and payment checkout instead.

Set `description` to the recognizable site name only, such as `Hacker News`, not `Hacker News sign-in credentials`. Set `sensitive: false` explicitly for ordinary usernames and email addresses. Reserve `sensitive: true` for passwords, API tokens, and TOTP seeds; the omitted default remains true for safety.

Types are `text`, `email`, `password`, and `totp`. TOTP seeds must be provided through
create/update, never the form; only generated codes enter the browser. Unrestricted
browser access can read filled values. CLI JSON output retains explicitly non-sensitive
text/email values, definitions, version, and `has_value`. Sensitive values and TOTP
seeds are omitted.
Credential spec input is capped at 128 KiB; write errors are redacted.

To reuse a managed auth connection's saved credential, create a credential with
provider `managed_auth` and the connection ID from `kernel auth connections list`.
The item stores no values and reads the connection's credential at fill time; it is
created `ready`, `state.fields` lists fill binding names, and `update` returns 409:

```sh
kernel vaults credentials create user-vault amazon --spec-file - <<'JSON'
{"provider":"managed_auth","connection_id":"<connection-id>","description":"Amazon"}
JSON
```

Vault names, item keys, and project ownership are immutable. Optionally select a project with
`--project <id-or-name>` or `KERNEL_PROJECT`; otherwise, the API resolves the project from your
credentials and its defaults (the default project for org-wide credentials, not all projects).
Ownership is assigned from that scope, not a `project_id` body field. Project-scoped credentials
cannot switch projects.

#### Command reference

| Command | Purpose / flags |
| --- | --- |
| `kernel vaults create --name <name>` | Create or retrieve the vault with that immutable name |
| `kernel vaults list` | `--limit 1..100` (default 20), `--offset`, `--query` (name substring or exact ID); JSON includes `vaults` and optional `next_offset` |
| `kernel vaults get <vault>` | Get by ID or name |
| `kernel vaults get-encryption-key <vault>` | Get the public key custom collection apps use to send `encrypted_value` |
| `kernel vaults delete <vault>` | Invalidate the vault and all its items; `--yes` skips confirmation |
| `kernel vaults wallets create <vault> <key> --provider link\|agentcard\|kernel --spec '<json>'` | Connect/enroll a wallet using its provider's spec; `--open` opens a returned HTTPS action URL |
| `kernel vaults wallets get <vault> <key>` | Observe wallet state and its hosted action; `--wait 0..60`, `--open` |
| `kernel vaults wallets payment-methods <vault> <key>` | Fetch advertised live payment methods; JSON is the item with `expanded.payment_methods` |
| `kernel vaults cards create <vault> <key> --provider link\|agentcard\|kernel --spec '<json>'` | Create a card request without authorizing it |
| `kernel vaults cards update <vault> <key> --provider link\|agentcard --spec '<json>'` | Update a card spec before it is authorized at a checkout; pending issuance preserves omitted optional fields, and the API enforces state/provider constraints |
| `kernel vaults items list <vault>` | List item keys, types, providers, status, and required actions |
| `kernel vaults items get <vault> <key>` | Inspect state/actions/returned AgentCard aliases and copyable operation commands; `--wait 0..60`, `--expand payment_methods`, `--open` |
| `kernel vaults items invoke <vault> <key> <operation>` | GET the item, then POST an advertised operation; `authorize --browser-id <id>` authorizes a Kernel or VGS card; `authorize --browser-id <id> --page-url <url>` authorizes a Link or Shop Pay card at checkout; `authorize --open` opens a returned HTTPS action; `prepare_checkout --params '<json>'` prepares an unused AgentCard card for Square Pay; `fill --params '<json>'` fills checkout or login fields; `collect --open` opens a credential item's hosted form |
| `kernel vaults items webmcp invoke <vault> <key>` | Invoke a live WebMCP tool with item fields bound to null input slots; `--browser-id`, `--tool-ref`, `--page-url`, `--input`/`--input-file`, repeatable `--bind <field>=<json-pointer>`, `--timeout-sec 1..120`. Same as `items invoke <vault> <key> webmcp_invoke --params '<json>'` |
| `kernel vaults items events <vault> <key>` | Read ordered audit events; `--after <event-id>`, `--wait 0..60` |
| `kernel vaults items delete <vault> <key>` | Invalidate an item; `--yes` skips confirmation |

`<vault>` accepts an ID or name. `<key>` is the immutable item key within that vault, not
its generated item ID. Names and keys use letters, digits, dots, underscores, and hyphens
(1–255 characters; not `.` or `..`). All commands except delete support `-o json`.
JSON preserves field presence and API-returned AgentCard aliases, while omitting unknown fields,
opaque metadata, and unrecognized event data. Human output labels aliases as non-secret
checkout values and distinguishes card readiness from checkout authorization/payment outcomes.
Link and Kernel cards do not expose aliases or support egress substitution; browser checkout
uses only advertised `fill`.
Action and approval URLs print in full on separate lines, without table truncation.
Most API failures use the CLI's standard error formatter. Wallet creation and provider config
commands withhold response/transport details to prevent credential echoes; HTTP status remains visible.
`vaults delete` and `vaults items delete` treat HTTP 404 as success and print
`Deleted or not found`, whether the missing object is the project, vault, or item.
Other API errors still return a nonzero exit status.

**Provider specifications:** wallet creation and card creation/update require `--provider`
and `--spec '<json>'`. Supply only the spec object, not a `{type, spec}` envelope. The command
sets the item type and injects `provider`; if JSON also contains `provider`, it must match.
Other non-secret values are forwarded unchanged, including optional fields, without defaults
or normalization. The API validates the provider-specific schema. Each command's `--help` includes its raw
TypeScript-style types, which must stay in sync with the [API spec](https://api.onkernel.com/spec.yaml).

- **Kernel wallet:** use `{}`; no provider configuration or token file is accepted. The hosted
  `card_enrollment` action collects card details from the cardholder, never from the CLI.
- **Link wallet:** supply `authorization: {method: "oauth", client: {type: "kernel_managed"}}`.
- **AgentCard wallet:** use `{}` to enroll, or supply `user_id` for a user enrolled in the same organization and provider configuration.
- **Kernel card:** supply `wallet`, `amount` (minor units, at most 1000000), `currency`,
  `merchant_name`, and HTTPS `merchant_url`. Supply two-letter `merchant_country` for Visa.
  Kernel card updates are unsupported.
- **Link card:** include the required fields shown in help. Optional `line_items`, `totals`,
  `metadata`, and `expires_at` are supported through JSON. `amount` is at most 500000 minor
  units; a virtual card allows at most 50000.
- **AgentCard card:** uses `merchant`, not Link's `merchant_name`. Its optional `card_id` selects
  a vaulted card; otherwise the cardholder selects one at approval.

`cards update` replaces the spec for supported providers' requested cards; Kernel cards
cannot be updated. Pending issuance updates preserve omitted optional fields; explicit empty lists clear them. Wallet/provider bindings and unsupported fields
cannot change after authorization starts. Checkout cards can be edited between authorizations,
but a Link card authorized at a checkout cannot be updated (the API returns 409): delete it and
create a new one. An uncertain update enters `recovery_required` and must not be retried.
Identical card creation returns its existing state without polling, reauthorizing, or resetting
recovery. Link fill is limited to the origin of the checkout the card was authorized at;
AgentCard checkout domains remain provider-assigned; Kernel fill is locked to the exact origin
of `merchant_url`. Neither command submits a merchant payment.

#### Provider configurations and imported grants

Provider configurations are organization-owned and shared across projects. Creating, updating,
or deleting one requires organization-scoped authentication; selecting `--project` does not
elevate a project-scoped API key. Existing Kernel-managed wallet commands remain unchanged.

| Command | Purpose |
| --- | --- |
| `kernel vault-provider-configs create --name <name> --provider link\|agentcard --credentials-file <path\|->` | Register client credentials; file JSON contains `client_id` and `client_secret` strings. Link: `--publishable-key` sets the Stripe publishable key Kernel needs to refresh and revoke imported wallet grants |
| `kernel vault-provider-configs list` | `--limit 1..100`, `--offset`; JSON includes `vault_provider_configs` and optional `next_offset` |
| `kernel vault-provider-configs get <id-or-name>` | Show public metadata (`show` is an alias); AgentCard `test_mode` is introspected, not selectable |
| `kernel vault-provider-configs update <id-or-name>` | `--name` renames; `--credentials-file` rotates using a JSON object containing only `client_secret`; `--publishable-key` sets the Link publishable key |
| `kernel vault-provider-configs delete <id-or-name>` | Delete only when no non-deleted items reference it; `--yes` skips confirmation |

Config commands support `-o json` except delete. Secrets never appear in list/get/write output.
Omitted update fields stay unchanged. Provider and client ID are immutable; rotation must preserve
identity and mode and affects every bound wallet. Renaming preserves the config ID and wallet
bindings. Duplicate config creation returns a conflict, not credential replacement. Deletion does
not delete the external client or revoke unrelated grants.

Use protected credential files or pipe directly from your secret manager with `--credentials-file -`.
Never put secrets in shell arguments, `--spec`, or command examples. For an existing protected file:

```bash
kernel vault-provider-configs create --name checkout-client --provider agentcard \
  --credentials-file /secure/provider-client.json
kernel vaults wallets create checkout wallet-1 --provider agentcard --spec '{}' \
  --provider-config-name checkout-client --open
```

Wallet creation accepts either `--provider-config-id` or `--provider-config-name`, not both.
Alternatively, AgentCard accepts `provider_config: {id: ...}` or `{name: ...}` in its spec.
Do not combine a spec reference with selection flags. Bindings are immutable and responses return
the resolved ID. Omitting selection preserves Kernel-managed credentials.

**Link config credentials and wallet grants are different inputs.** The config stores the OAuth
client credentials. Your backend must complete Link OAuth and obtain a currently valid access
and refresh token pair from the same grant before importing a wallet. After successful import,
stop refreshing that grant in your backend: Kernel owns subsequent refresh-token rotation.

```bash
kernel vault-provider-configs create --name link-client --provider link \
  --credentials-file /secure/link-client.json --publishable-key pk_live_...
kernel vaults wallets create checkout imported-wallet --provider link --spec '{}' \
  --provider-config-name link-client --tokens-file /secure/link-grant.json
```

The protected grant file must contain only `access_token` and `refresh_token` JSON string fields;
`--tokens-file -` reads the same object from stdin. With Link selection flags, omit
`spec.authorization`. Alternatively, set `authorization.method` to `oauth` and its `client` to
`{type: "customer_managed", provider_config: {id: ...}}` in `--spec`, still using `--tokens-file`.
Tokens are never accepted in `--spec` or returned in display output.

Repeating wallet creation never replaces an imported grant. If it becomes degraded, complete
fresh OAuth in your backend and import a **new wallet key for new work only**. This does not
rebind existing cards or resolve old payments. Retain old items while reconciling uncertain
payments; do not repeat an uncertain payment through the new wallet. There is no in-place
imported-wallet reauthorization.

**`recovery_required` means unresolved, not declined or expired.** It stops server-side waiting.
If `restart_verification` is advertised in `available_operations`, invoke with explicit
user approval each time to get a fresh `spend_approval` link. The cardholder must verify
and approve spending again; restart grants no spend consent. If the response is unclear,
re-get and share any new action; invoke once more only if still advertised with renewed
user approval. Otherwise do not retry payment, delete or replace the item. Contact
support@kernel.sh privately with project, vault, key, status_reason and relevant event
timestamps (never card data, API keys or capability URLs) to reconcile the original
operation and establish whether a new purchase is safe; never assume a new card is safe.
Unresolved child cards can block wallet and vault deletion.
Time passing or deletion is not evidence of non-execution.

#### Kernel-managed card checkout

```bash
kernel vaults create --name checkout
kernel vaults wallets create checkout cardholder --provider kernel --spec '{}' --open
kernel vaults wallets get checkout cardholder --wait 60
kernel vaults wallets payment-methods checkout cardholder
```

Share the returned `card_enrollment` URL with the cardholder. A connected wallet may still
report `single_use_card.eligible: false` with a `network_token_*` reason while network token
enrollment is pending or unsupported. Re-check `network_token_pending` later at most once
in this attempt; `network_token_unsupported`, `network_token_failed`, or persistent
ineligibility requires a different card, enrolled under a new wallet key after user
confirmation. Missing eligibility is unknown. Never poll indefinitely.
For `reconnect_required`, share the new enrollment action. For `degraded`, obtain user
confirmation and delete only if the API permits it before a new wallet/enrollment;
reconcile unresolved child cards first. This wallet uses its enrolled card, not a
`payment_method_id` in the card spec.

```bash
kernel browsers create --vault checkout
kernel vaults cards create checkout order-1 --provider kernel --spec '{
  "wallet":"cardholder", "amount":1200, "currency":"USD",
  "merchant_name":"Example Shop", "merchant_url":"https://shop.example/checkout",
  "merchant_country":"US"
}'
kernel vaults items get checkout order-1
kernel vaults items invoke checkout order-1 authorize --browser-id <returned-browser-session-id> --open
kernel vaults items get checkout order-1 --wait 60
```

Only invoke `authorize` when advertised. Initial authorization for a Kernel card or
`payment_request` requires `--browser-id` (naming a browser with the vault attached)
without `--page-url`; omit `--browser-id` when re-checking an already-dispatched
`pending_authorization` item. VGS cards always require `--browser-id` without `--page-url`
whenever `authorize` is advertised. Visa returns a `spend_approval` URL for the
cardholder to verify and approve; Mastercard may become ready without one. In
`recovery_required`, invoke `restart_verification` **only if advertised**, with explicit
user approval each time:

```bash
kernel vaults items invoke checkout order-1 restart_verification --open
```

This rotates the approval link locally without a provider call, only after a classified
initial attestation failure with proof no intent was dispatched. Otherwise do not retry,
delete, or replace the item. Always check `available_operations` rather than assuming
the API supports this operation. Human output, JSON output and execution expose only
advertised restart_verification during recovery; other operations and stale action URLs
are suppressed.

`--open` on enrollment or spend-approval URLs is only for a human cardholder using their
own machine. Agents must omit it and share the capability URL privately; never open it
for the cardholder. The examples with `--open` are for human use.
Optional `merchant_category` and `merchant_category_code` (actual four-digit MCC other
than `0000`) are accepted; omit rather than invent them. Kernel cards cannot be updated:
with user confirmation, delete only if permitted and create a new item under a new key;
reconcile unresolved outcomes first.

When ready, navigate to checkout in that browser (or another browser with the vault attached), then fill:

```bash
kernel vaults items invoke checkout order-1 fill --params '{
  "browser_id":"<returned-browser-session-id>",
  "page_url":"https://shop.example/checkout",
  "fields":[
    {"field":"number","selector":"#cardNumber"},
    {"field":"expiration","format":"MM/YY","selector":"#cardExpiry"},
    {"field":"cvc","selector":"#cardCvc"}
  ]
}' -o json
```

Use the **exact current HTTPS top-level URL** on `merchant_url`'s origin and selectors
matching that page. Supported fields are `number`, `expiration` (format `MM/YY` or
`MM/YYYY`), `cvc`, `exp_month` and `exp_year`. Kernel cards have **no stored billing
fields**: requesting `billing_*` returns 400 `field_unavailable` before any write. Enter billing details (such as name and
ZIP) directly on the merchant page. Fill types the one-time network token and code but
never submits checkout. Submit before `expires_at`; neither ready nor fill proves payment.

After the user submits checkout, report the **observed merchant outcome exactly once**,
only when `confirm_transaction` is advertised. For example, after observing approval:

```bash
kernel vaults items invoke checkout order-1 confirm_transaction --params '{
  "status":"APPROVED", "transaction_type":"PURCHASE", "amount":1200,
  "currency":"USD", "occurred_at":"2026-09-01T12:00:00Z"
}'
```

`--spec-file <path|->` accepts the same JSON. All five fields are required; do not include
`type` or any extra properties. `status` must be `APPROVED`, `DECLINED`, `PENDING`, `ERROR`,
or `CANCELLED`. `transaction_type` must be `PURCHASE`, `AUTHORIZATION`, `CAPTURE`, `REFUND`,
`REVERSAL`, `VERIFICATION`, `CHARGEBACK`, or `FRAUD`. `amount` is an integer in minor units,
0..1000000 and no greater than the approved amount; `currency` is three uppercase letters
matching the approved purchase currency;
`occurred_at` is the observed outcome's RFC3339 timestamp. The operation is no longer
advertised after reporting. Never infer success from fill. `PENDING` means explicit
merchant evidence of an accepted pending transaction; `ERROR` means an explicit merchant
transaction error, not transport loss or an ambiguous processing page. These are final
reports, not polling states. Unknown outcomes need the user to check merchant orders,
email or statements, then report the confirmed outcome even after card expiry.
If a report response is lost, re-get and send the identical observed report once more
only if freshly advertised; otherwise observe state/events (recorded, in flight or recovery).
Never repeat checkout. After a confirmed merchant decline, report DECLINED when advertised;
if the user wants another purchase, ask for a different card or merchant, delete only if
permitted and create one new card under a new key. Expired approval/code before checkout:
do not submit; with user confirmation delete only if permitted and create one new card.
If checkout was submitted, reconcile and report the observed outcome first.

Kernel request errors retain actionable API messages while scrubbing HTTP(S) URLs.
After create transport/5xx failure, retry once with the identical key and spec, never a
new key to recover a lost response. After authorize/report failures re-get and invoke once more only if freshly advertised.
Authorize `409 browser_unavailable` and `404 browser_not_found` fail before any provider
request — fix `--browser-id` to name an active attached browser and authorize again; other
authorize 409 conflicts require state inspection, not input changes. For 429 wait for
Retry-After before re-checking availability. No automatic retries.
Never put PAN, CVC, expiry, or enrollment credentials in CLI arguments or logs.

#### Link card checkout

Each item's `available_operations` descriptions and the Link wallet's `description` are
authoritative; `items get` prints them. The flow:

1. Connect the wallet once, in the provider's UI:

   ```bash
   kernel vaults create --name checkout
   kernel vaults wallets create checkout wallet-1 --provider link \
     --spec '{"authorization":{"method":"oauth","client":{"type":"kernel_managed"}}}' --open
   kernel vaults items get checkout wallet-1 --wait 60
   ```

2. Reach the final checkout page in a browser created with the vault attached. Note the amount,
   currency, merchant name and URL, and choose a funding method:

   ```bash
   kernel browsers create --vault checkout
   kernel vaults wallets payment-methods checkout wallet-1
   ```

3. Create the card. This does not contact Link; the card is `requested` and advertises
   `authorize`. To change the amount or merchant before authorizing, use `cards update`.

   ```bash
   kernel vaults cards create checkout order-1 --provider link --spec '{
     "wallet": "wallet-1",
     "payment_method_id": "<returned-id>",
     "amount": 1234,
     "currency": "usd",
     "merchant_name": "Example Shop",
     "merchant_url": "https://shop.example",
     "context": "Purchase the selected office supplies from Example Shop for the approved order, with a total spending limit of 1234 minor currency units."
   }'
   ```

4. Once the user has approved this purchase, and only when the item advertises `authorize`,
   authorize at the checkout with the browser session ID and the exact current top-level
   checkout URL. Pass both flags or neither. KERNEL inspects the checkout, chooses how the
   credential is delivered (a Link Pay Token or a virtual card), limits fill to that checkout's
   origin, and sends the user an approval request. Do not inspect or invoke WebMCP yourself.

   ```bash
   kernel vaults items invoke checkout order-1 authorize \
     --browser-id <browser-session-id> --page-url https://shop.example/checkout
   ```

5. Share the approval URL from the item's action with the user, then wait until `fill` is
   advertised. To re-check sooner, invoke `authorize` again; checkout context is not needed,
   and re-checking never creates another payment request.

   ```bash
   kernel vaults items get checkout order-1 --wait 60
   ```

6. Fill as the item's `fill` description says, in any browser with the vault attached. A Link
   Pay Token takes `browser_id` and `page_url` and omits `fields`; a virtual card also takes
   field/selector bindings (see [Fill browser fields](#fill-browser-fields)).

   ```bash
   kernel vaults items invoke checkout order-1 fill \
     --params '{"browser_id":"<browser-session-id>","page_url":"https://shop.example/checkout"}' -o json
   ```

7. Submit the checkout yourself; fill never submits payment. Failed or unknown fills are safe
   to retry, but only after checking the page and not in an automatic loop.

Recovery:

- Authorize errors `page_not_found`, `ambiguous_page`, `browser_not_found`, `browser_unavailable`,
  `destination_denied`, `timeout`, and `browser_error` happen before any payment request. The CLI
  prints the code and message. Make sure the checkout is open in exactly one tab at `page_url`,
  then authorize again. If checkout inspection keeps failing, authorize without `--browser-id`
  and `--page-url` to issue a virtual card that fills any page on the `merchant_url` origin.
- Once a card is authorized at a checkout, `cards update` returns 409: delete the card and
  create a new one.
- If authorization is declined or expires, read `status_reason`, then delete the card and
  create a new one.
- If the amount exceeds the 50000 minor-unit virtual card limit on a checkout without Link Pay
  Token support, delete the card and tell the user.
- If the result of submitting payment is unclear, check the merchant's order confirmation or
  order history before paying again. `items events` shows the card's recorded events.

#### AgentCard checkout preparation

For a separate AgentCard flow, create a vault and complete the wallet enrollment action:

```bash
kernel vaults create --name agentcard-checkout
kernel vaults wallets create agentcard-checkout wallet-1 --provider agentcard --spec '{}' --open
kernel vaults items get agentcard-checkout wallet-1 --wait 60
```

Once the wallet is connected, create the card request:

```bash
kernel vaults cards create agentcard-checkout order-1 --provider agentcard --spec '{
  "wallet": "wallet-1",
  "merchant": "Example Shop",
  "amount": 1234,
  "currency": "usd",
  "checkout_origin": "https://shop.example.com"
}'
kernel browsers create --vault agentcard-checkout
```

AgentCard authorizes at checkout and does not currently advertise `authorize`. For non-prepared
authorization, optional `checkout_origin` declares the merchant origin for eligible AgentCard
autopilot rule matching. Use a canonical HTTPS origin with a lowercase host, no default port,
and no path, such as `https://shop.example.com`; HTTP localhost is allowed for test pages.
Kernel forwards the declaration but does not validate it against the page open in the browser.
Omitting it retains the current approval flow. Supplying it does not enable autopilot by itself:
if autopilot does not apply, user approval may still be required, and it does not guarantee
payment success. Prepared checkout uses `preparation.merchant_origin` instead.

To select a vaulted card in advance, inspect `wallets payment-methods` and include its ID as
`card_id` in the card spec. Otherwise, the cardholder selects a card at approval. AgentCard-only
`state.aliases` support egress substitution with checkout hold, approval, and replay
in a browser with the vault attached. This is not a fallback after Link fill.
A reusable card being `ready` does not mean the last payment succeeded.

#### Invoking item operations

`items get` displays every `available_operations` entry's type and description, plus
an `items invoke` command retaining the selected project (replace `<json>` for operations with parameters).
Read the description and follow its approval requirements before invoking. Required user actions
(OAuth, enrollment, MFA, spend approval) appear separately; they are not operations to invoke
through this endpoint.

`items invoke` fetches the item again and calls
`POST /vaults/{id_or_name}/items/{key}/operations` only if the requested operation is still
advertised. In `recovery_required`, the CLI hides and refuses every operation except
an advertised `restart_verification`, invoked with explicit user approval each time and
new cardholder spend consent. Human and JSON output use the same recovery filtering.
Other operations remain blocked; otherwise contact support@kernel.sh with project,
vault, key, status_reason and event timestamps (no card data, API keys or capability URLs).
Do not delete or replace unresolved items.
Stale action URLs in recovery are not opened; a successful restart
returns a fresh approval action.

`authorize` invokes payment authorization without `--params` and returns the updated item,
possibly with a required user action. For a Kernel card or `payment_request`, `--browser-id`
(without `--page-url`) is required on initial authorization; omit it when re-checking an
already-dispatched `pending_authorization` item. For a VGS card, `--browser-id` (without
`--page-url`) is required whenever `authorize` is advertised. For a Link or Shop Pay card at checkout, `--browser-id` and
`--page-url` (both or neither) add `browser_id` and `page_url`. `collect` is also parameterless and returns a credential
collection URL. `restart_verification` is parameterless and sends `{"type":"restart_verification"}`.
`--open` is supported for authorize, collect, prepare_checkout, 1pw_recover, and restart_verification.
`fill`, `prepare_checkout`, and `confirm_transaction` accept inputs in
`--params` or `--spec-file <path|->` (mutually exclusive, maximum 128 KiB). The positional
operation supplies `type`; including `type` in either input is rejected.
Parameters must be a JSON object without unknown or duplicate properties. There is no
operation `--spec` flag; wallet/card `--spec` flags remain unchanged. New parameterless
operations can still be invoked by name when advertised.

##### Prepare an AgentCard checkout

For an unused AgentCard card, invoke `prepare_checkout` only when advertised:

```bash
kernel vaults items invoke user-123 order-1 prepare_checkout --params '{"checkout":{"browser_id":"browser-session-id","merchant_origin":"https://shop.example","environment":"production"}}' --open
kernel vaults items get user-123 order-1 --wait 60 -o json
```

`--spec-file <path|->` accepts the same JSON. `browser_id` is the active session with
this vault attached. `merchant_origin` is the canonical HTTPS origin of the top-level
merchant document, not a processor iframe; HTTP localhost is allowed for tests.

Optional `psp` selects the checkout processor: `square`, `braintree`, `worldpay`,
`bambora`, `mercado_pago`, or `adyen`. Omit it for Square; non-Square processors require
multi-processor preparation enablement. `environment` is `production`, `sandbox`, or
`shared`: use `production` or `sandbox` for Square, Braintree, Worldpay and Adyen, and
`shared` for Bambora and Mercado Pago. Shared endpoints do not establish test mode; merchant
credentials and configuration determine processor test mode, independently of the
AgentCard credential mode.

`adyen` supports fresh-card Sessions requests on Adyen hosts only. Fill the public dummy
card fields rather than vault aliases, and keep the approval page open through device
handoff, including Adyen encryption. The unique armed preparation is associated with the
next eligible request from the declared browser and merchant origin; competing preparations
are rejected. Adyen device approval and browser `Authorised` responses are not capture or
fulfillment evidence.

Keep the approval page open. Poll until the item's status is `ready_to_submit`, then
submit native Pay before `state.preparation.expires_at`. Readiness lasts at most 30
seconds, and polling does not extend it. The CLI displays the preparation ID, status,
browser, origin, environment, processor, approval URL, and submission deadline.

Each preparation is single-use, including after failure or expiry. A preparation
marked `consumed` has been claimed; it does not prove the payment settled or succeeded.
Do not automatically retry or switch checkout paths after an uncertain result.

##### Fill browser fields

Fill supports credential items and ready Link or Kernel cards when advertised by the API, not AgentCard.
All use the same execution and outcome handling. Credential bindings use declared field names,
including TOTP fields, and must omit `format`. Credentials may omit `page_url` only when the API
can resolve a unique page. Cards require an exact HTTPS `page_url`. Follow the item's advertised
`fill` description for the rest: a Link Pay Token omits `fields`; other cards use the card fields
listed below. The vault must already be attached to the browser for fill authorization.
Fill writes real stored values into the browser without returning them in the result;
unrestricted browser/CDP access can read those values. It does not explicitly submit forms
or click buttons, though input/change events may trigger site behavior:

```bash
kernel vaults items get checkout order-1
kernel vaults items invoke checkout order-1 fill --params '{"browser_id":"browser-session-id","page_url":"https://shop.example/checkout","fields":[{"field":"number","selector":"#card-number"},{"field":"expiration","format":"MM/YY","selector":"#expiry"},{"field":"cvc","selector":"#security-code"}],"timeout_ms":10000}' -o json
```

- `browser_id` is a browser **session ID**, not a reusable browser name. It is sent unchanged;
  the CLI does not resolve names.
- For cards, `page_url` is the exact current top-level HTTPS URL, including path, query, and fragment,
  without embedded credentials. It must match exactly one open page; no prefix/glob matching.
- `fields`, when the item's fill description asks for it, contains 1-32 bindings in write order. Each has `field` and a nonempty CSS
  `selector` targeting an editable input/select or its container. The API searches the selected
  page and descendants, including payment iframes. Do not supply frame IDs or literal values.
- Link virtual card fields: `number`, `cvc`, `exp_month` (MM), `exp_year` (YYYY), `billing_name`,
  `billing_line1`, `billing_line2`, `billing_city`, `billing_state`, `billing_postal_code`,
  `billing_country`. Billing fields use the stored address without reformatting; request only
  needed fields. Missing requested billing data fails validation before browser writes.
- Kernel cards support `number`, `expiration`, `cvc`, `exp_month`, and `exp_year`, with no
  stored billing fields. `billing_*` returns 400 `field_unavailable` before any write;
  enter billing details on the merchant page. Fill is restricted to `merchant_url`'s origin.
- Combined card `expiration` requires `format: "MM/YY"` or `"MM/YYYY"`. Other fields reject `format`.
- Deprecated `timeout_ms` is accepted for compatibility as an integer from 1 to 30000,
  but the API ignores it. Fill sets no operation deadline and adapts typing pace to value length.

Fill returns an execution result, **not an updated item**. Normal output shows zero-based
field indices, statuses, and error codes. `-o json` preserves the display-safe result shape:

```json
{"type":"fill","status":"unknown","fields":[{"index":0,"status":"filled"},{"index":1,"status":"unknown","error_code":"timeout"},{"index":2,"status":"not_attempted"}]}
```

`completed` exits 0; `failed` and `unknown` exit nonzero **with the result still on stdout**,
without appended error text. API/transport errors exit nonzero with a sanitized diagnostic on
stderr, not a fabricated execution result. No values, selectors, DOM content, or raw browser
errors are printed in fill results. Pre-write API rejections (400/403/404/409) retain
HTTP status, recognized error codes, and corrective guidance, and confirm that the
request wrote no fields. Correct the cause and retry. Transport loss and other uncertain
failures note that fields may have been written and that fill is safe to retry.

Fill is non-atomic: execution stops at the first failed/unknown field and earlier writes are
not rolled back. `filled` does not mean the site retained or accepted the value; `completed`
does not mean logged in or paid. Transport errors do not prove no writes occurred. Fill never
submits, so it is safe to run again. The CLI does not retry automatically, explicitly submit website
forms, or fall back to aliases. Link and Kernel cards do not expose `state.aliases` or support egress substitution.
AgentCard-only checkout aliases are a separate integration, not a recovery path after a failed
or indeterminate fill.

##### Invoke WebMCP tools with vault fields

`webmcp_invoke` calls a live WebMCP tool with values from a credential item or ready Link card,
when the item advertises it. Discover the tool first, then pass its opaque `tool_ref` and exact
`source.page_url` (fragment omitted). The vault must already be attached to the browser. Put
`null` at each input slot a vault field fills; `--input` holds only public tool arguments, never
vault values:

```bash
kernel browsers webmcp list <browser-id> -o json
kernel vaults items webmcp invoke user-vault resy \
  --browser-id <browser-id> --tool-ref <tool-ref> --page-url https://resy.com/login \
  --input '{"email":null,"password":null}' \
  --bind email=/email --bind password=/password -o json
```

- Each `--bind <field>=<json-pointer>` maps one vault field to an RFC 6901 JSON Pointer to an existing
  `null` in input (no root or `-` append paths; array indices must be canonical and in range). Each
  field and path may be bound once; 1-32 bindings. Card expiration uses
  `--bind expiration:MM/YY=/card/expiry` (or `MM/YYYY`); other fields take no format. TOTP fields
  supply a fresh code, never the seed.
- `--timeout-sec` is 1-120 (API default 15). Input numbers are sent unchanged; input is capped at 64 KiB.
- The equivalent request body for `items invoke <vault> <key> webmcp_invoke --params`/`--spec-file` is
  `{"browser_id":"...","tool_ref":"...","page_url":"...","input":{...},"bindings":[{"field":"email","input_path":"/email"}],"timeout_sec":15}`.

The tool may submit forms or perform other side effects. The result returns `status`,
`invocation_id`, `output`, and `error_text` as the API returns them; `output` and `error_text`
are untrusted page-provided data and may contain the supplied vault values:

```json
{"type":"webmcp_invoke","status":"completed","invocation_id":"invoke-1","output":{"authenticated":true}}
```

`completed` and `awaiting_submission` exit 0; neither confirms the website accepted the action.
After `awaiting_submission`, submit the populated form through Playwright or computer interaction
instead of invoking the tool again. `canceled`, `error`, and `unknown` exit nonzero with the result
still on stdout in `-o json`. `unknown` means the tool may have run. API rejections
(400/403/404/409) mean the tool was not invoked by that request; other failures and transport
loss are uncertain, so inspect the browser to see whether the tool ran.

#### Expansions, updates, and lifecycle

`--expand` takes a value, such as `--expand payment_methods`; it is not a boolean switch.
Request only expansions advertised in `available_expansions`. Add `-o json` to read the
returned `expanded.payment_methods` directly. Unavailable expansions return an API error.

Use `cards update <vault> <key> --provider <provider> --spec '<json>'` to replace the entire
card spec when the API permits it. Include optional fields you want to retain; the CLI
does not merge the new JSON with the existing spec.

Waits are single bounded observations, not readiness guarantees or payment retries. Pending
state is returned as-is. Requests are not automatically retried by the vault commands.
**Never automatically retry failed, timed-out, rejected, or indeterminate payments.** Inspect
state/events and reconcile the outcome instead. If an AgentCard recovery state explicitly
permits user-confirmed abandonment, delete that card before creating a replacement; deletion
does not prove the original attempt failed. Do not pass card data, OAuth codes/tokens,
ciphertext, provider secrets, or sensitive provider responses to the CLI. Complete collection,
OAuth, and approval actions through the provider's returned URL/UI; no callback-code command
exists.

### Browser Pools

- `kernel browser-pools list` - List browser pools
  - `--region us-east|us-west|eu-west|ap-southeast` - Filter by geographic region; omit to list pools in all regions
  - `--output json`, `-o json` - Output raw JSON array
- `kernel browser-pools create` - Create a browser pool
  - `--name <name>` - Optional unique name for the pool
  - `--size <n>` - Number of browsers in the pool (required)
  - `--fill-rate <n>` - Percentage of the pool to fill per minute
  - `--timeout <seconds>` - Idle timeout for browsers acquired from the pool
  - `--stealth`, `--headless`, `--kiosk` - Default pool configuration
  - `--memory 8GiB|16GiB` - Memory for headful browsers in the pool (default 8GiB)
  - `--refresh-on-profile-update` - Flush idle browsers when the pool's profile is updated (requires a profile)
  - `--profile-id`, `--profile-name`, `--proxy-id`, `--region`, `--start-url`, `--extension`, `--viewport`, `--private-host`, `--proxy-route`, `--allowed-host` - Same semantics as `kernel browsers create` (proxy routes and the egress allowlist apply to every browser warmed into the pool). Leased browsers can replace or remove the allowlist with `kernel browsers update`; per-lease changes are reset to the pool's allowlist on release, or the browser is replaced
  - `--chrome-policy <json>` / `--chrome-policy-file <path>` - Custom Chrome enterprise policy applied to every browser in the pool, as a JSON object or from a file (`-` for stdin). Same semantics as `kernel browsers create`.
  - `--telemetry=all` / `--telemetry=off` / `--telemetry=<categories>` - Telemetry applied to browsers warmed into the pool. Same semantics as `kernel browsers create`.
  - `--start-replay` - Start replay recording automatically whenever a browser is acquired from the pool
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browser-pools get <id-or-name>` - Get pool details
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browser-pools update <id-or-name>` - Update pool configuration
  - Same flags as create (except `--region`, which is fixed at creation and cannot be updated) plus `--clear-profile`, `--clear-proxy`, `--clear-start-url`, `--clear-extensions`, `--clear-chrome-policy`, `--clear-private-hosts`, `--clear-proxy-routes`, and `--clear-allowed-hosts` for removing durable configuration. `--clear-private-hosts` removes the whole network configuration (restoring the default private IP ranges and dropping proxy routes and the allowlist). `--private-host`, `--proxy-route`, `--allowed-host`, `--clear-proxy-routes`, and `--clear-allowed-hosts` replace the pool's whole network configuration, so pass the other network flags to keep them; any network update without `--allowed-host` removes the pool's allowlist. Any change to the pool's allowlist, including removing it, automatically replaces idle browsers; leased browsers keep their allowlist until release, when it is reset to the new list or the browser is replaced. `--fill-rate 0` pauses automatic filling. `--discard-all-idle` discards all idle browsers and refills the pool. `--telemetry`, `--memory`, and other network updates only apply to browsers warmed after the update.
  - `--start-replay` - Set whether replay recording starts automatically for browsers acquired after the update; use `--start-replay=false` to disable
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browser-pools delete <id-or-name>` - Delete a pool
  - `--force` - Force delete even if browsers are leased
- `kernel browser-pools acquire <id-or-name>` - Acquire a browser from the pool
  - `--timeout <seconds>` - Acquire timeout before returning 204
  - `--name <name>` - Optional name for the acquired session (applies to this lease; cleared on release)
  - `--tag <KEY=VALUE>` - Set a tag on the acquired session, repeatable; applies to this lease
  - `--telemetry=all` / `--telemetry=off` / `--telemetry=<categories>` - Telemetry override for this lease only, merged onto the pool's config
  - `--start-replay` - Start replay recording for this lease. Omit to use the pool's default; use `--start-replay=false` to disable it for this lease
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browser-pools release <id-or-name>` - Release a browser back to the pool
  - `--session-id <id>` - Browser session ID to release (required)
  - `--reuse` - Reuse the browser instance (default: true)
- `kernel browser-pools flush <id-or-name>` - Destroy all idle browsers in the pool

### Browser Logs

- `kernel browsers logs stream <id>` - Stream browser logs
  - `--source <source>` - Log source: "path" or "supervisor" (required)
  - `--follow` - Follow the log stream (default: true)
  - `--path <path>` - File path when source=path
  - `--supervisor-process <name>` - Supervisor process name when source=supervisor. Most useful value is "chromium"

### Browser Replays

- `kernel browsers replays list <id>` - List replays for a browser
  - `--output json`, `-o json` - Output raw JSON array
- `kernel browsers replays start <id>` - Start a replay recording
  - `--framerate <fps>` - Recording framerate (fps)
  - `--max-duration <seconds>` - Maximum duration in seconds
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers replays stop <id> <replay-id>` - Stop a replay recording
- `kernel browsers replays download <id> <replay-id>` - Download a replay video
  - `-f, --output-file <path>` - Output file path for the replay video

### Browser Telemetry

Telemetry config is a sub-field of the browser session. Use `browsers create` or `browsers update` to enable, disable, or configure it, and `browsers get` to inspect the current state.

- Enable the default set: `kernel browsers update <id> --telemetry=all`
- Disable: `kernel browsers update <id> --telemetry=off`
- Capture specific categories: `kernel browsers update <id> --telemetry=console,network` (any of: `console`, `network`, `page`, `interaction`, `control`, `connection`, `system`, `screenshot`, `captcha`)

Per-category updates are partial — only categories you name are changed; others retain their current state. `--telemetry=all` and `--telemetry=off` reset the entire config.

#### Exporting telemetry

Captured telemetry can be exported over OTLP to one of the org's configured destinations with `--telemetry-export-otlp <id-or-name>`. A value that looks like an ID is sent as one; anything else is resolved as a destination name, which must match exactly one destination in the org.

- Capture and export: `kernel browsers create --telemetry-export-otlp my-collector`
- Capture without exporting: `kernel browsers create --telemetry=all`
- Stop exporting: `--telemetry-export-otlp=off`
- Export only, without persisting to Kernel storage: `kernel browsers create --telemetry-export-otlp my-collector --telemetry-storage off`

Export is bound at session creation, so it is available on `browsers create` and on the managed-auth commands that create a browser (`auth connections create`, `update`, and `login`). A browser session keeps the destination it was created with — `browsers update` cannot change it — and browser pools do not support export.

#### Telemetry destinations

Destinations are the OTLP/HTTP endpoints sessions export to. They belong to the organization, so sessions in any project can export to them. Creating, updating, or deleting one requires organization-scoped authentication; a project-scoped API key can list, get, and select destinations but not change them.

- `kernel telemetry destinations list` - List OTLP destinations
  - `--page <n>` / `--per-page <n>` - Page number (1-based) and items per page (default 20)
  - `--name <name>` - Filter by exact destination name
  - `--query <text>` - Substring match against name or endpoint; IDs match by exact value
- `kernel telemetry destinations get <id-or-name>` - Get an OTLP destination
- `kernel telemetry destinations create --name <name> --endpoint <url>` - Create an OTLP destination
  - `--endpoint <url>` - Base OTLP/HTTP endpoint without a signal path: pass `https://api.honeycomb.io`, not `https://api.honeycomb.io/v1/logs` (required)
  - `--name <name>` - Destination name, unique within the organization (required)
  - `--description <text>` - Optional description
  - `--header NAME=VALUE` - Header sent with each export request, typically an ingestion key (repeatable). Values are encrypted at rest and always returned redacted, so only header names are shown
- `kernel telemetry destinations update <id-or-name>` - Update an OTLP destination. Sessions already exporting pick up the new values without restarting, which makes this the way to rotate credentials without interrupting export
  - `--name <name>` / `--endpoint <url>` / `--description <text>` - Update those fields; pass `--description ""` to clear it
  - `--header NAME=VALUE` - Add or replace a header (repeatable). Headers you do not name are left as they are
  - `--remove-header NAME` - Delete a header (repeatable). Removals are applied before `--header` is merged, so a header given to both keeps its new value
- `kernel telemetry destinations delete <id-or-name>` - Delete an OTLP destination. Refused while sessions are still exporting to it, or while a managed auth connection still selects it
  - `-y, --yes` - Skip confirmation prompt

- `kernel browsers telemetry stream <id>` - Stream live telemetry events (NDJSON with `-o json`)
  - `--categories <list>` - Filter by event category (`console`, `network`, `page`, `interaction`, `control`, `connection`, `system`, `screenshot`, `captcha`, `monitor`)
  - `--types <list>` - Deliver only these event types, filtered server-side (e.g. `captcha_solve_started`, `captcha_challenge_result`)
  - `--seq <n>` - Resume after sequence number N (Last-Event-ID); replays events with `seq > N`. Omit to stream from now.
  - `--replay all` - Replay buffered events on connect, starting from the oldest retained event (mutually exclusive with `--seq`)
  - `-o, --output json` - Output newline-delimited JSON envelopes
  - Default output: tab-separated `<time>\t[<category>]\t<type>`, e.g. `15:04:05  [network]  network_response`
- `kernel browsers telemetry events <id>` - Read historical telemetry events (paged)
  - `--limit <n>` - Maximum number of events per page (1-100, default 20)
  - `--offset <cursor>` - Pagination cursor: pass the `X-Next-Offset` from a previous response
  - `--since <ts|dur>` / `--until <ts|dur>` - Time window (RFC-3339 timestamp or duration like `5m`). `--since` is ignored when `--offset` is set; `--until` still bounds the page
  - `--categories <list>` - Filter by event category (`console`, `network`, `page`, `interaction`, `control`, `connection`, `system`, `screenshot`, `captcha`, `monitor`); filtered server-side
  - `--types <list>` - Filter by event type (e.g. `network_response`, `console_error`); filtered client-side, so this walks every page in the window for complete results
  - `--all` - Walk every page in the window instead of just the first (ignores `--offset`; no `next_offset` is returned)
  - `-o, --output json` - Output `{ "events": [...], "next_offset": "..." }` (omit `next_offset` when there is no next page)

### Browser Process Control

- `kernel browsers process exec <id> [--] [command...]` - Execute a command synchronously
  - `--command <cmd>` - Command to execute (optional; if omitted, trailing args are executed via /bin/bash -c)
  - `--args <args>` - Command arguments
  - `--cwd <path>` - Working directory
  - `--timeout <seconds>` - Timeout in seconds
  - `--as-user <user>` - Run as user
  - `--as-root` - Run as root
  - `--env <KEY=VALUE>` - Environment variable to set for the process (repeatable)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers process spawn <id> [--] [command...]` - Execute a command asynchronously
  - `--command <cmd>` - Command to execute (optional; if omitted, trailing args are executed via /bin/bash -c)
  - `--args <args>` - Command arguments
  - `--cwd <path>` - Working directory
  - `--timeout <seconds>` - Timeout in seconds
  - `--as-user <user>` - Run as user
  - `--as-root` - Run as root
  - `--env <KEY=VALUE>` - Environment variable to set for the process (repeatable)
  - `--allocate-tty` - Allocate a pseudo-terminal (PTY) for interactive shells
  - `--cols <n>` - Initial terminal columns (requires `--allocate-tty`)
  - `--rows <n>` - Initial terminal rows (requires `--allocate-tty`)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers process kill <id> <process-id>` - Send a signal to a process
  - `--signal <signal>` - Signal to send: TERM, KILL, INT, HUP (default: TERM)
- `kernel browsers process status <id> <process-id>` - Get process status
- `kernel browsers process stdin <id> <process-id>` - Write to process stdin (base64)
  - `--data-b64 <data>` - Base64-encoded data to write to stdin (required)
- `kernel browsers process stdout-stream <id> <process-id>` - Stream process stdout/stderr

### Browser Filesystem

- `kernel browsers fs new-directory <id>` - Create a new directory
  - `--path <path>` - Absolute directory path to create (required)
  - `--mode <mode>` - Directory mode (octal string)
- `kernel browsers fs delete-directory <id>` - Delete a directory
  - `--path <path>` - Absolute directory path to delete (required)
- `kernel browsers fs delete-file <id>` - Delete a file
  - `--path <path>` - Absolute file path to delete (required)
- `kernel browsers fs download-dir-zip <id>` - Download a directory as zip
  - `--path <path>` - Absolute directory path to download (required)
  - `-o, --output <path>` - Output zip file path
- `kernel browsers fs file-info <id>` - Get file or directory info
  - `--path <path>` - Absolute file or directory path (required)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel browsers fs list-files <id>` - List files in a directory
  - `--path <path>` - Absolute directory path (required)
  - `--output json`, `-o json` - Output raw JSON array
- `kernel browsers fs move <id>` - Move or rename a file or directory
  - `--src <path>` - Absolute source path (required)
  - `--dest <path>` - Absolute destination path (required)
- `kernel browsers fs read-file <id>` - Read a file
  - `--path <path>` - Absolute file path (required)
  - `-o, --output <path>` - Output file path (optional)
- `kernel browsers fs set-permissions <id>` - Set file permissions or ownership
  - `--path <path>` - Absolute path (required)
  - `--mode <mode>` - File mode bits (octal string) (required)
  - `--owner <user>` - New owner username or UID
  - `--group <group>` - New group name or GID
- `kernel browsers fs upload <id>` - Upload one or more files
  - `--file <local:remote>` - Mapping local:remote (repeatable)
  - `--dest-dir <path>` - Destination directory for uploads
  - `--paths <paths>` - Local file paths to upload
- `kernel browsers fs upload-zip <id>` - Upload a zip and extract it
  - `--zip <path>` - Local zip file path (required)
  - `--dest-dir <path>` - Destination directory to extract to (required)
- `kernel browsers fs write-file <id>` - Write a file from local data
  - `--path <path>` - Destination absolute file path (required)
  - `--mode <mode>` - File mode (octal string)
  - `--source <path>` - Local source file path (required)

### Browser Extensions

- `kernel browsers extensions upload <id> <extension-path>...` - Ad-hoc upload of one or more unpacked extensions to a running browser instance.

### Browser Computer Controls

- `kernel browsers computer click-mouse <id>` - Click mouse at coordinates
  - `--x <coordinate>` - X coordinate (required)
  - `--y <coordinate>` - Y coordinate (required)
  - `--num-clicks <n>` - Number of clicks (default: 1)
  - `--button <button>` - Mouse button: left, right, middle, back, forward (default: left)
  - `--click-type <type>` - Click type: down, up, click (default: click)
  - `--hold-key <key>` - Modifier keys to hold (repeatable)
- `kernel browsers computer move-mouse <id>` - Move mouse to coordinates
  - `--x <coordinate>` - X coordinate (required)
  - `--y <coordinate>` - Y coordinate (required)
  - `--hold-key <key>` - Modifier keys to hold (repeatable)
- `kernel browsers computer screenshot <id>` - Capture a screenshot
  - `--to <path>` - Output file path for the PNG image (required)
  - `--x <coordinate>` - Top-left X for region capture (optional)
  - `--y <coordinate>` - Top-left Y for region capture (optional)
  - `--width <pixels>` - Region width (optional)
  - `--height <pixels>` - Region height (optional)
- `kernel browsers computer type <id>` - Type text on the browser instance

  - `--text <text>` - Text to type (required)
  - `--delay <ms>` - Delay in milliseconds between keystrokes (optional)

- `kernel browsers computer press-key <id>` - Press one or more keys

  - `--key <key>` - One X11 keysym or chord, such as `Return`, `Ctrl+t`, or `Ctrl+minus` (repeatable)
  - `--duration <ms>` - Duration to hold keys down in ms (0=tap)
  - `--hold-key <key>` - Modifier keys to hold (repeatable)

  Pass sequential or repeated key presses as separate `--key` values, for example `--key BackSpace --key BackSpace`. Use `computer type --text` to enter text instead of passing text to `press-key`.

- `kernel browsers computer scroll <id>` - Scroll the mouse wheel

  - `--x <coordinate>` - X coordinate (required)
  - `--y <coordinate>` - Y coordinate (required)
  - `--delta-x <pixels>` - Horizontal scroll amount (+right, -left)
  - `--delta-y <pixels>` - Vertical scroll amount (+down, -up)
  - `--hold-key <key>` - Modifier keys to hold (repeatable)

- `kernel browsers computer drag-mouse <id>` - Drag the mouse along a path
  - `--point <x,y>` - Add a point as x,y (repeatable)
  - `--delay <ms>` - Delay before dragging starts in ms
  - `--button <button>` - Mouse button: left, middle, right (default: left)
  - `--hold-key <key>` - Modifier keys to hold (repeatable)

### Browser Playwright

- `kernel browsers playwright execute <id> [code]` - Execute Playwright/TypeScript code against the browser
  - `--executor <name>` - Executor to run the call in. Calls on different executors run concurrently in separate tabs of the same browser; calls on one executor run one at a time. Omit to use the always-present `default` executor bound to the active tab. Any other name creates a named executor on first use that owns a background tab `page` is bound to. At most 8 named executors per browser (409 when exceeded)
  - `--timeout <seconds>` - Maximum execution time in seconds (defaults server-side)
  - If `[code]` is omitted, code is read from stdin
- `kernel browsers playwright executors list <id>` - List the browser's Playwright executors (default first) with busy state, timestamps, and the tab each named executor owns
- `kernel browsers playwright executors delete <id> <executor>` - Delete a Playwright executor. Deleting `default` restarts it instead of removing it
  - `--close-tab` - Close the tab owned by the executor (default: true)

### Browser REPL

- `kernel browsers repl <id> [code]` - Execute JavaScript in the browser's persistent REPL
  - `--reset` - Terminate the current REPL and start a fresh one before evaluating code
  - `--timeout-sec <seconds>` - Maximum execution time in seconds (default 60)
  - `--image-dir <path>` - Directory to save images emitted by `repl.emitImage(...)`
  - `--json`, `--output json`, `-o json` - Output the raw response
  - If `[code]` is omitted, code is read from stdin (`--reset` may be used with no code)
  - Top-level bindings persist across calls until the REPL is reset or terminated. Start with `repl.help()` to list the available methods
  - Expression values are ignored; emit output with `repl.write(...)`, console methods, or `repl.emitImage(...)`
  - A timeout, crash, or protocol failure terminates the REPL and changes its REPL ID, discarding top-level bindings. This is unrestricted code execution inside the browser VM and is not sandboxed

### Browser WebMCP

- `kernel browsers webmcp list <id-or-name>` - Discover native and custom tools across all browser tabs and embedded frames
  - Displays name, opaque tool reference, page URL, tab ID, and `readOnlyHint` annotation (`-` when absent)
  - `--exclude-custom` - Return only page-provided tools
  - `--json`, `--output json`, `-o json` - Output the raw response: each entry has `tool_ref`, nested `tool` metadata (`name`, optional `title`, `description`, `inputSchema`, optional `outputSchema`, and annotations), and `source` details. Custom registrations include `source.custom` (`id`, `namespace`) and `source.target_id`
  - Annotations use `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`, `consequentialHint`, `untrustedContentHint`, and `autosubmit`
- `kernel browsers webmcp invoke <id-or-name> --tool-ref <ref> --input '<json object>'` - Invoke the exact live tool registration
  - `--tool-ref <ref>` - Opaque reference from `webmcp list` (required; do not reconstruct it from the tool name)
  - `--input <json>` or `--input-file <path>` - Required JSON object; mutually exclusive. Use `--input-file -` to read stdin
  - `--timeout-sec <seconds>` - Maximum execution time, 1-120 seconds (defaults server-side)
  - Prints the tool's `output` as pretty JSON on completion; tool errors and cancellations exit non-zero
  - `awaiting_submission` is successful but warns that a non-autosubmit declarative form was filled, not submitted. Inspect the form, obtain any required confirmation, then submit through Playwright or computer interaction instead of invoking the tool again
  - Invocations are never retried automatically. A 504 `outcome_unknown` error prints the code, invocation ID, and message and exits non-zero. The tool may already have had side effects; check the page to see whether it ran
- `kernel browsers webmcp custom-tools list <id-or-name>` - List registered custom tools with their generated ID, namespace, kind, URL patterns, and metadata
  - `-o json` - Output the raw response
- `kernel browsers webmcp custom-tools add <id-or-name> --namespace <ns> --source '<js>'` - Atomically add a namespaced batch of page-backed or CDP-backed custom tools
  - `--source <js>` or `--source-file <path>` - JavaScript expression evaluating to a non-empty array of tool definitions (URL matchers, tool metadata, execute functions); mutually exclusive. Use `--source-file -` to read stdin
  - `--force-overwrite-namespace` - Atomically replace every existing tool in the namespace
  - `-o json` - Output the raw response
- `kernel browsers webmcp custom-tools remove <id-or-name> <tool-id>` - Remove one custom tool by generated ID (in-progress invocations are not canceled)

- `kernel browsers webmcp custom-tools list <id-or-name>` - List all registered custom tools, even when no page currently matches
  - Displays ID, namespace, kind (`page` or `cdp`), name, and URL patterns
  - `--json`, `--output json`, `-o json` - Output the raw response with each definition's `id`, `namespace`, `kind`, `match.url_patterns`, and nested `tool` metadata
- `kernel browsers webmcp custom-tools add <id-or-name> --namespace <namespace> --source-file <path>` - Register a batch of custom tools
  - `--source-file <path>` - JavaScript source file; use `-` to read stdin. Must evaluate to a non-empty array of definitions with URL matchers, tool metadata, and execute functions; limited to 8,000,000 UTF-8 bytes
  - `--namespace <namespace>` - Required; 1-128 letters, digits, underscores, dots, or hyphens
  - `--force-overwrite-namespace` - Atomically replace every existing tool in the namespace. By default, existing tools are retained. Active invocations continue
  - Displays registered tools in the same format as `custom-tools list`; supports `--json`, `--output json`, and `-o json`
  - Registration is never retried automatically; check `custom-tools list` before retrying a failed request that may have succeeded
- `kernel browsers webmcp custom-tools remove <id-or-name> <tool-id>` - Remove one registered tool using its generated `ct_...` ID, not its `tool_ref`. Active invocations are not canceled

Tool references expire when their document or browser process is replaced. Annotations are untrusted page-provided hints, not enforced guarantees; tool output is also untrusted page-provided data.

```bash
kernel browsers webmcp list my-browser --json
kernel browsers webmcp invoke my-browser --tool-ref '<tool_ref>' --input '{"query":"example"}' --timeout-sec 30
kernel browsers webmcp invoke my-browser --tool-ref '<tool_ref>' --input-file input.json
kernel browsers webmcp list my-browser --exclude-custom
kernel browsers webmcp custom-tools add my-browser --namespace helpers --source-file tools.js
cat tools.js | kernel browsers webmcp custom-tools add my-browser --namespace helpers --source-file - --force-overwrite-namespace
kernel browsers webmcp custom-tools list my-browser --json
kernel browsers webmcp custom-tools remove my-browser ct_abcdefghijklmnopqrstuvwx
```

### Profiles

- `kernel profiles update <id-or-name> --name <new-name>` - Rename a profile
  - `--name <name>` - New unique profile name (required)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel profiles download <id-or-name> --to <dir>` - Download a profile archive
  - `--to <dir>` - Directory to extract the profile into (required)
  - `--format <format>` - Archive format to request: `tar.zst` (compressed, default) or `tar` (decompressed server-side)

### Projects

- `kernel projects list` - List projects (up to 100 by default)
  - `--limit <n>` - Maximum number of projects to return (1-100, default 100)
  - `--offset <n>` - Number of projects to skip; table indexes match this offset
  - `--output json`, `-o json` - Output `{ "projects": [...], "next_offset": <n> }`; `next_offset` is omitted on the last page
  - When more projects are available, the CLI prints the exact command to fetch the next page
- `kernel projects get <id-or-name>` - Show a project's details
- `kernel projects update <id-or-name>` - Update a project's name or status
  - `--name <name>` - New project name (1-255 characters; cannot contain `/` or `%`)
  - `--status <status>` - New project status: `active` or `archived`
  - `--output json`, `-o json` - Output raw JSON object
- `kernel projects delete <id-or-name>` - Soft-delete a project (must have no active resources)
- `kernel projects limits get <id-or-name>` - Show a project's resource limit overrides
  - `--output json`, `-o json` - Output raw JSON object
- `kernel projects limits set <id-or-name>` - Update a project's resource limit overrides
  - `--max-concurrent-sessions <n>` - Cap on concurrent browser sessions (0 removes the cap)
  - `--max-concurrent-invocations <n>` - Cap on concurrent invocations (0 removes the cap)
  - `--max-pooled-sessions <n>` - Cap on pooled browser sessions (0 removes the cap)
  - `--output json`, `-o json` - Output raw JSON object

Every `<id-or-name>` above is resolved by the API, so a project name works
anywhere a project ID does.

### Extension Management

- `kernel extensions list` - List all uploaded extensions, including available checksums
  - `--output json`, `-o json` - Output raw JSON array
- `kernel extensions get <id-or-name>` - Show extension metadata (id, name, checksum, created, size, last used)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel extensions upload <directory>` - Upload an unpacked browser extension directory
  - `--name <name>` - Optional unique extension name
  - `--output json`, `-o json` - Output raw JSON object
  - Successful uploads show the stored archive checksum
- `kernel extensions download <id-or-name>` - Download an extension archive
  - `--to <directory>` - Output directory (required)
- `kernel extensions download-web-store <url>` - Download an extension from the Chrome Web Store
  - `--to <directory>` - Output directory (required)
  - `--os <os>` - Target OS: mac, win, or linux (default: linux)
- `kernel extensions delete <id-or-name>` - Delete an extension by ID or name
  - `-y, --yes` - Skip confirmation prompt

### Proxy Management

- `kernel proxies list` - List proxy configurations
  - `--output json`, `-o json` - Output raw JSON array
- `kernel proxies get <id>` - Get a proxy configuration by ID
  - `--output json`, `-o json` - Output raw JSON object
- `kernel proxies create` - Create a new proxy configuration
  - `--output json`, `-o json` - Output raw JSON object

  - `--name <name>` - Proxy configuration name (required)
  - `--type <type>` - Proxy type: isp, residential, mobile, custom (required)
  - `--protocol <http|https>` - Protocol to use (default: https)
  - `--country <code>` - ISO 3166 country code or "EU" (location-based types)
  - `--city <name>` - City name (no spaces, e.g. sanfrancisco) (residential, mobile; requires `--country`)
  - `--state <code>` - Two-letter state code (residential, mobile)
  - `--zip <zip>` - US ZIP code (residential)
  - `--asn <asn>` - Autonomous system number (e.g., AS15169) (residential)
  - `--os <os>` - Operating system: windows, macos, android (residential)
  - `--host <host>` - Proxy host (custom; required)
  - `--port <port>` - Proxy port (custom; required)
  - `--username <username>` - Username for proxy authentication (custom)
  - `--password <password>` - Password for proxy authentication (custom)
  - `--ca-bundle <path>` - Path to a PEM-encoded CA certificate bundle (custom TLS-terminating proxies)

- `kernel proxies update <id>` - Rename a proxy configuration (recreate the proxy to change its type or config)
  - `--name <name>` - New proxy name (required)
  - `--output json`, `-o json` - Output raw JSON object
- `kernel proxies check <id>` - Run a health check on a proxy to verify it's working and update its status
  - `--url <url>` - Optional public HTTP or HTTPS URL to test reachability against
  - `--output json`, `-o json` - Output raw JSON object
- `kernel proxies delete <id>` - Delete a proxy configuration
  - `-y, --yes` - Skip confirmation prompt

### Auth Context

- `kernel auth context` - Show the identity and authorization context resolved for the current credentials: the authenticated principal, organization, credential scope, and the effective scope for the request. Credential secrets are never returned. Pass `--project <id>` to see the effective scope a project-scoped request would get.
  - `--output json`, `-o json` - Output raw JSON object

### Auth Connections

Managed auth connections (`kernel auth connections`). The commands below are new or gained new flags; run `kernel auth connections --help` for the full command list.

- `kernel auth connections timeline <id>` - List the connection's login, reauth, and health-check events, most recent first
  - `--type <type>` - Filter to a single event type: `login`, `reauth`, or `health_check`
  - `--page <n>` - Page number (1-based, default: 1)
  - `--per-page <n>` - Items per page (default: 20)
  - `--output json`, `-o json` - Output raw JSON array
- `kernel auth connections create` - New flags:
  - `--region us-east|us-west|eu-west|ap-southeast` - Region for this connection's login, reauth, and health-check browser sessions. Defaults to `us-east`.
  - `--proxy-id <id>` / `--proxy-name <name>` / `--proxy-mode direct|default` - Proxy configuration for this connection's login, reauth, and health-check browser sessions (mutually exclusive). Omit to derive the default from stealth.
  - `--stealth` - Whether those browser sessions run in stealth mode (default: true); use `--stealth=false` to disable
  - `--telemetry=all` / `--telemetry=off` / `--telemetry=<categories>` - Default telemetry for this connection's browser sessions. Same semantics as `kernel browsers create`
  - `--telemetry-export-otlp <id-or-name>` - Export this connection's captured telemetry over OTLP to one of the org's configured destinations. Implies `--telemetry=all` when `--telemetry` is not set. Use `=off` to disable export.
  - `--telemetry-storage on|off` - Whether this connection's sessions persist captured telemetry to Kernel storage (default on). `off` requires `--telemetry-export-otlp <id-or-name>` in the same command.
  - `--locale <bcp47>` - Browser locale for this connection's login, reauth, and health-check browser sessions (canonical BCP 47, e.g. `sv-SE`). Omit to use the browser region's default
- `kernel auth connections update <id>` - New flags:
  - `--region us-east|us-west|eu-west|ap-southeast` - Update the region for browser sessions created after this command. Active sessions don't move.
  - `--proxy-id <id>` / `--proxy-name <name>` / `--proxy-mode direct|default` - Proxy configuration for future browser sessions (mutually exclusive). Use `--proxy-mode=default` to drop a selected proxy rather than passing an empty value.
  - `--stealth` - Set whether future browser sessions run in stealth mode; use `--stealth=false` to disable
  - `--telemetry=all` / `--telemetry=off` / `--telemetry=<categories>` - Update telemetry for future browser sessions
  - `--telemetry-export-otlp <id-or-name>` - Update where future sessions export captured telemetry. Naming a destination requires passing `--telemetry` in the same command, since the API validates capture and export together and enabling capture here would replace the connection's current category selection. Use `=off` to disable export.
  - `--telemetry-storage on|off` - Update whether future sessions persist captured telemetry to Kernel storage. Requires `--telemetry` in the same command; `off` also requires an export destination.
  - `--locale <bcp47>` - Set the browser locale for future browser sessions (canonical BCP 47, e.g. `sv-SE`). Mutually exclusive with `--clear-locale`
  - `--clear-locale` - Clear the locale override so future sessions use the browser region's default
- `kernel auth connections login <id>` - New flags:
  - `--region us-east|us-west|eu-west|ap-southeast` - Region override for this login only. Omit it to inherit the connection region.
  - `--proxy-id <id>` / `--proxy-name <name>` / `--proxy-mode direct|default` - Proxy override for this login's browser session (mutually exclusive); omitted properties inherit the connection defaults
  - `--stealth` - Stealth override for this login's browser session; use `--stealth=false` to disable
  - `--telemetry=all` / `--telemetry=off` / `--telemetry=<categories>` - Telemetry override for this login only, merged onto the connection's config
  - `--telemetry-export-otlp <id-or-name>` - Export override for this login only. Naming a destination requires passing `--telemetry` in the same command. Use `=off` to disable export.
  - `--telemetry-storage on|off` - Storage override for this login only. Requires `--telemetry` in the same command; `off` also requires an export destination.
- `kernel auth connections submit <id>` - New flags:
  - `--field-value <id=value>` - Canonical field-id=value pair from the connection's `fields` list (repeatable); preferred over the legacy `--field`
  - `--choice-id <id>` - Canonical choice ID from the connection's `choices` list
  - `--interaction-id <id>` - Canonical interaction the submitted values answer. Only valid with `--field-value` or `--choice-id`; omit it and the CLI reads the connection's current interaction ID for you. Pass it to pin the submission, so the API rejects it if the flow has already moved on.

`kernel auth connections get` and `follow` list those IDs alongside the metadata the API captured for them, so you can tell the options apart before submitting. Fields show their type, ref, and any hint (which names the masked destination a one-time code was sent to); choices show their type, semantic MFA method (`sms`, `totp`, `push`, …), and masked destination.

### Agent Auth

Automated authentication for web services. The `run` command orchestrates the full auth flow automatically.

- `kernel agents auth run` - Run a complete authentication flow
  - `--domain <domain>` - Target domain for authentication (required)
  - `--profile <name>` - Profile name to use/create (required)
  - `--value <key=value>` - Field name=value pair (repeatable, e.g., `--value username=foo --value password=bar`)
  - `--credential <name>` - Existing credential name to use
  - `--save-credential-as <name>` - Save provided credentials under this name
  - `--totp-secret <secret>` - Base32 TOTP secret for automatic 2FA
  - `--proxy-id <id>` - Proxy ID to use
  - `--login-url <url>` - Custom login page URL
  - `--allowed-domain <domain>` - Additional allowed domains (repeatable)
  - `--timeout <duration>` - Maximum time to wait for auth completion (default: 5m)
  - `--open` - Open live view URL in browser when human intervention needed
  - `--output json`, `-o json` - Output JSONL events

- `kernel agents auth create` - Create an auth agent
  - `--domain <domain>` - Target domain for authentication (required)
  - `--profile-name <name>` - Name of the profile to use (required)
  - `--credential-name <name>` - Optional credential name to link
  - `--login-url <url>` - Optional login page URL
  - `--allowed-domain <domain>` - Additional allowed domains (repeatable)
  - `--proxy-id <id>` - Optional proxy ID to use
  - `--output json`, `-o json` - Output raw JSON object

- `kernel agents auth list` - List auth agents
  - `--domain <domain>` - Filter by domain
  - `--profile-name <name>` - Filter by profile name
  - `--limit <n>` - Maximum number of results to return
  - `--offset <n>` - Number of results to skip
  - `--output json`, `-o json` - Output raw JSON array

- `kernel agents auth get <id>` - Get an auth agent by ID
  - `--output json`, `-o json` - Output raw JSON object

- `kernel agents auth delete <id>` - Delete an auth agent
  - `-y, --yes` - Skip confirmation prompt

### Credentials

- `kernel credentials create` - Create a new credential
  - `--name <name>` - Unique name for the credential (required)
  - `--domain <domain>` - Target domain (required)
  - `--value <key=value>` - Field name=value pair (repeatable)
  - `--sso-provider <provider>` - SSO provider (google, github, microsoft)
  - `--totp-secret <secret>` - Base32-encoded TOTP secret for 2FA
  - `--output json`, `-o json` - Output raw JSON object

- `kernel credentials list` - List credentials
  - `--domain <domain>` - Filter by domain
  - `--output json`, `-o json` - Output raw JSON array

- `kernel credentials get <id-or-name>` - Get a credential by ID or name
  - `--output json`, `-o json` - Output raw JSON object

- `kernel credentials update <id-or-name>` - Update a credential
  - `--name <name>` - New name
  - `--value <key=value>` - Field values to update (repeatable)
  - `--sso-provider <provider>` - SSO provider
  - `--totp-secret <secret>` - TOTP secret
  - `--output json`, `-o json` - Output raw JSON object

- `kernel credentials delete <id-or-name>` - Delete a credential
  - `-y, --yes` - Skip confirmation prompt

- `kernel credentials totp-code <id-or-name>` - Get current TOTP code
  - `--output json`, `-o json` - Output raw JSON object

### API Keys

- `kernel api-keys create` - Create a new API key
  - `--name <name>` - API key name (required)
  - `--days-to-expire <days>` - Number of days until expiry (1-3650); omit for never
  - `--project-id <project_id>` - Create a project-scoped API key for this project ID; omit for org-wide. This is different from global `--project`, which scopes the CLI request to a project ID.
  - `--output json`, `-o json` - Output raw JSON object, including the one-time plaintext key

- `kernel api-keys list` - List API keys
  - `--limit <n>` - Maximum number of results to return
  - `--offset <n>` - Number of results to skip
  - `--output json`, `-o json` - Output raw JSON array

- `kernel api-keys get <id>` - Get an API key
  - `--include-deleted` - Include soft-deleted API keys in the lookup
  - `--output json`, `-o json` - Output raw JSON object

- `kernel api-keys update <id>` - Update an API key
  - `--name <name>` - New API key name
  - `--output json`, `-o json` - Output raw JSON object

- `kernel api-keys rotate <id>` - Issue a replacement API key; the rotated key keeps working for a grace period (7 days by default) so callers can migrate
  - `--days-to-expire <days>` - Lifetime in days for the new key (1-3650); omit to reuse the rotated key's lifetime
  - `--expire-in-days <days>` - Grace period in days before the rotated key expires; `0` expires it immediately, omit for the default 7 days
  - `-y, --yes` - Skip confirmation prompt
  - `--output json`, `-o json` - Output raw JSON object, including the one-time plaintext key

- `kernel api-keys delete <id>` - Delete an API key
  - `-y, --yes` - Skip confirmation prompt

### Org

- `kernel org entitlements` - Show the organization's effective plan, feature access, and limits
  - `--output json`, `-o json` - Output the raw entitlement response
- `kernel org limits get` - Show the organization's concurrency limit and the default per-project cap applied to projects without an explicit override
  - `--output json`, `-o json` - Output raw JSON object
- `kernel org limits set` - Set the default per-project concurrency cap applied to projects without an explicit override
  - `--default-project-max-concurrent-sessions <n>` - Default maximum concurrent browsers for projects without an explicit override (`0` to remove the default)
  - `--output json`, `-o json` - Output raw JSON object

### Search

- `kernel search <query>` - Search the web through Kernel's search providers
  - `--country <code>` - ISO 3166-1 alpha-2 search locale preference
  - `--language <tag>` - BCP 47 search language preference
  - `--max-results <n>` - Requested result count, 1-100 (clamped to the serving provider's cap)
  - `--recency <window>` - Relative search window: `hour`, `day`, `week`, `month`, or `year`
  - `--safe-search <level>` - Safety preference: `off`, `moderate`, or `strict`
  - `--start-date <YYYY-MM-DD>` / `--end-date <YYYY-MM-DD>` - Inclusive publication-date bounds (`--recency` takes precedence)
  - `--include-domains <hosts>` / `--exclude-domains <hosts>` - Hostname preferences, matching a hostname and its subdomains
  - `--strict-params` - Require every supplied portable parameter to be honored exactly instead of approximated
  - `--include-raw` - Include untouched provider payloads in the response's raw fields
  - `--timeout-ms <ms>` - Overall deadline across search attempts and inline retrieval
  - `--content` - Retrieve page content for each result using portable defaults
  - `--show-content` - Print the extracted content text for each result (implies `--content`)
  - `--content-source <source>` - Retrieval source: `auto`, `provider`, or `browser`
  - `--content-format <format>` - Extracted content format: `markdown` or `text`
  - `--content-max-chars <n>` - Per-result Unicode character limit after extraction
  - `--content-max-age-hours <n>` - Maximum acceptable age of cached page content; `0` forces a live fetch
  - `--content-timeout-ms <ms>` - Per-result retrieval deadline
  - `--content-browser-id <id>` - Retrieve through an existing browser session (requires `--content-source browser`)
  - `--content-browser-mode <mode>` - Browser retrieval mode: `curl` or `render`
  - `--provider <slug>` - Pin a single provider (`brave`, `exa`, `perplexity`, `context`, `parallel`, `valyu`, `octen`, `you`, `tavily`, `serpapi`)
  - `--fallback-providers <slugs>` - Ordered provider chain to try in turn
  - `--fallback-on <outcomes>` - Outcomes that advance to the next provider: `error`, `timeout`, `empty`
  - `--provider-options <json>` - Provider-native options as a JSON object keyed by provider slug
  - `--output json`, `-o json` - Output raw JSON object
- `kernel search get <id>` - Re-read a retained search without calling a provider or incurring cost
  - `--show-content` - Print the extracted content text for each result
  - `--output json`, `-o json` - Output raw JSON object
- `kernel search providers` - List providers, result caps, and content capabilities
  - `--slug <slug>` - Filter to a single provider; also prints its portable-parameter support matrix and notes
  - `--output json`, `-o json` - Output raw JSON array
- `kernel search contents <id>` - Fetch content for selected results of a retained search
  - `--result-ids <ids>` - Result IDs from the retained search, in the desired response order
  - `--limit <n>` - Number of results to fetch starting from rank 1 (mutually exclusive with `--result-ids`)
  - `--timeout-ms <ms>` - Overall deadline across all selected results
  - `--content-source <source>` - `auto` (default), `provider`, or `browser`
  - `--content-format <format>` - `markdown` or `text`
  - `--content-max-chars <n>` - Per-result character limit after extraction, clamped to 100–100000 (default 10000)
  - `--content-max-age-hours <n>` - For `auto`, maximum age of retained provider content; `0` always uses a browser
  - `--content-timeout-ms <ms>` - Per-result deadline
  - `--content-browser-id <id>` - Retrieve through an existing browser session
  - `--content-browser-mode <mode>` - `curl` or `render`
  - `--request <json>` - Complete request body as a JSON object (`result_ids` or `limit`, plus optional `timeout_ms` and `content`); cannot be combined with the other contents flags
  - `--output json`, `-o json` - Output raw JSON object

Searches are retained for 24 hours. Omitting the strategy flags lets Kernel pick an
eligible provider; portable filters a provider cannot honor are approximated or
dropped and reported as warnings unless `--strict-params` is set.

## Examples

### Create a new app

```bash
# Interactive mode (prompts for all options)
kernel create

# Create a TypeScript app with sample template
kernel create --name my-app --language typescript --template sample-app

# Create a Python app with Browser Use
kernel create --name my-scraper --language python --template browser-use

# Create a TypeScript app with Stagehand
kernel create --name my-agent --language ts --template stagehand

# Create a Python Computer Use app
kernel create --name my-cu-app --language py --template anthropic-computer-use

# Create a Claude Agent SDK app (TypeScript or Python)
kernel create --name my-claude-agent --language ts --template claude-agent-sdk

# Create a Google Maps Lead Scraper (Python)
kernel create --name my-lead-scraper --language python --template lead-scraper

# Create an EHR System Automation (TypeScript)
kernel create --name my-ehr-bot --language ts --template ehr-system
```

### Deploy with environment variables

```bash
# Set individual variables
kernel deploy index.ts --env API_KEY=abc123 --env DEBUG=true

# Load from .env file
kernel deploy index.ts --env-file .env

# Combine both methods
kernel deploy index.ts --env-file .env --env OVERRIDE_VAR=value
```

### Invoke with payload

```bash
# Simple invoke
kernel invoke my-scraper scrape-page

# With JSON payload
kernel invoke my-scraper scrape-page --payload '{"url": "https://example.com"}'

# Read payload from a file
kernel invoke my-scraper scrape-page --payload-file payload.json

# Read payload from stdin
cat payload.json | kernel invoke my-scraper scrape-page --payload-file -

# Pipe from another command
echo '{"url": "https://example.com"}' | kernel invoke my-scraper scrape-page -f -

# Synchronous invoke (wait for completion)
kernel invoke my-scraper quick-task --sync
```

### Follow logs in real-time

```bash
# Follow logs
kernel logs my-app --follow

# Show recent logs with timestamps
kernel logs my-app --since 1h --with-timestamps
```

### Browser management

```bash
# List all browsers
kernel browsers list

# Create a new browser session
kernel browsers create

# Create a browser with a longer timeout (up to 72 hours)
kernel browsers create --timeout 3600

# Create a headless browser in stealth mode
kernel browsers create --headless --stealth

# Create a browser in kiosk mode
kernel browsers create --kiosk

# Create a browser with a profile for session state
kernel browsers create --profile-name my-profile

# Create a browser with a custom Chrome enterprise policy
kernel browsers create --chrome-policy '{"BookmarkBarEnabled": false}'
kernel browsers create --chrome-policy-file policy.json

# Delete a browser
kernel browsers delete browser123

# Get live view URL
kernel browsers view browser123

# Make an HTTP request through the browser session
kernel browsers curl browser123 https://example.com

# Include response headers and save the response to a file
kernel browsers curl browser123 -i -o page.html https://example.com

# Send JSON and print curl-style status metrics
kernel browsers curl browser123 https://api.example.com \
  -H "Content-Type: application/json" \
  -d '{"key":"value"}' \
  -w 'status=%{http_code} bytes=%{size_download}\n'

# Fail on HTTP errors without printing the response body
kernel browsers curl browser123 -f https://example.com/missing

# Stream browser logs
kernel browsers logs stream my-browser --source supervisor --follow --supervisor-process chromium

# Start a replay recording
kernel browsers replays start my-browser --framerate 30 --max-duration 300

# Execute a command in the browser VM
kernel browsers process exec my-browser -- ls -alh /tmp

# Upload files to the browser VM
kernel browsers fs upload my-browser --file "local.txt:remote.txt" --dest-dir "/tmp"

# List files in a directory
kernel browsers fs list-files my-browser --path "/tmp"

# Click the mouse at coordinates (100, 200)
kernel browsers computer click-mouse my-browser --x 100 --y 200

# Double-click the right mouse button
kernel browsers computer click-mouse my-browser --x 100 --y 200 --num-clicks 2 --button right

# Move the mouse to coordinates (500, 300)
kernel browsers computer move-mouse my-browser --x 500 --y 300

# Take a full screenshot
kernel browsers computer screenshot my-browser --to screenshot.png

# Take a screenshot of a specific region
kernel browsers computer screenshot my-browser --to region.png --x 0 --y 0 --width 800 --height 600

# Type text in the browser
kernel browsers computer type my-browser --text "Hello, World!"

# Type text with a 100ms delay between keystrokes
kernel browsers computer type my-browser --text "Slow typing..." --delay 100

```

### Playwright execution

```bash
# Execute inline Playwright (TypeScript) code
kernel browsers playwright execute my-browser 'await page.goto("https://example.com"); const title = await page.title(); return title;'

# Or pipe code from stdin
cat <<'TS' | kernel browsers playwright execute my-browser
await page.goto("https://example.com");
const title = await page.title();
return { title };
TS

# With a timeout in seconds
kernel browsers playwright execute my-browser --timeout 30 'await (await context.newPage()).goto("https://example.com")'

# Drive two tabs in parallel with named executors (each owns its own tab)
kernel browsers playwright execute my-browser --executor docs 'await page.goto("https://example.com/docs"); return await page.title();' &
kernel browsers playwright execute my-browser --executor pricing 'await page.goto("https://example.com/pricing"); return await page.title();' &
wait

# List executors and delete one (closes its tab unless --close-tab=false)
kernel browsers playwright executors list my-browser
kernel browsers playwright executors delete my-browser docs

# Mini CDP connection load test (10s)
cat <<'TS' | kernel browsers playwright execute my-browser
const start = Date.now();
let ops = 0;
while (Date.now() - start < 10_000) {
  await page.evaluate("new Date();");
  ops++;
}
const durationMs = Date.now() - start;
const opsPerSec = ops / (durationMs / 1000);
return { opsPerSec, ops, durationMs };
TS
```

### Persistent REPL

```bash
# List the methods the REPL exposes
kernel browsers repl my-browser 'repl.help()'

# Define state once, then reuse it in a later call
kernel browsers repl my-browser 'globalThis.visits = 0; await page.goto("https://example.com")'
kernel browsers repl my-browser 'visits++; repl.write(`visits: ${visits}`)'

# Or pipe code from stdin
cat <<'JS' | kernel browsers repl my-browser
const { chromium } = await import("patchright");
repl.write(await page.title());
JS

# Start a fresh REPL, discarding top-level bindings
kernel browsers repl my-browser --reset

# Raise the execution timeout and save emitted images
kernel browsers repl my-browser --timeout-sec 120 --image-dir ./repl-images 'await repl.emitImage(await page.screenshot())'
```

### Extension management

```bash
# List all uploaded extensions
kernel extensions list

# Upload an unpacked extension directory
kernel extensions upload ./my-extension --name my-custom-extension

# Download an extension from Chrome Web Store
kernel extensions download-web-store "https://chrome.google.com/webstore/detail/extension-id" --to ./downloaded-extension

# Download a previously uploaded extension
kernel extensions download my-extension-id --to ./my-extension

# Delete an extension
kernel extensions delete my-extension-name --yes

# Upload extensions to a running browser instance
kernel browsers extensions upload my-browser ./extension1 ./extension2
```

### Proxy management

```bash
# List proxy configurations
kernel proxies list

# Create an ISP proxy
kernel proxies create --type isp --country US --name "US ISP"

# Create an ISP proxy using HTTP protocol
kernel proxies create --type isp --country US --protocol http --name "US ISP (HTTP)"

# Create a custom proxy
kernel proxies create --type custom --host proxy.example.com --port 8080 --username myuser --password mypass --name "My Custom Proxy"

# Create a custom TLS-terminating proxy with a CA bundle
kernel proxies create --type custom --host proxy.example.com --port 8080 --ca-bundle ./proxy-ca.pem --name "My TLS Proxy"

# Create a residential proxy with location and OS
kernel proxies create --type residential --country US --city sanfrancisco --state CA --zip 94107 --asn AS15169 --os windows --name "SF Residential"

# Create a mobile proxy
kernel proxies create --type mobile --country US --city sanfrancisco --name "US Mobile"

# Get proxy details
kernel proxies get prx_123

# Delete a proxy (skip confirmation)
kernel proxies delete prx_123 --yes
```

### Agent auth

```bash
# Run a complete auth flow with inline credentials
kernel agents auth run --domain github.com --profile my-github \
  --value username=myuser --value password=mypass

# Auth with TOTP for automatic 2FA handling
kernel agents auth run --domain github.com --profile my-github \
  --value username=myuser --value password=mypass \
  --totp-secret JBSWY3DPEHPK3PXP

# Save credentials for future re-auth
kernel agents auth run --domain github.com --profile my-github \
  --value username=myuser --value password=mypass \
  --save-credential-as github-creds

# Re-use existing saved credential
kernel agents auth run --domain github.com --profile my-github \
  --credential github-creds

# Auto-open browser when human intervention is needed
kernel agents auth run --domain github.com --profile my-github \
  --credential github-creds --open

# Use the authenticated profile with a browser
kernel browsers create --profile-name my-github
```

## Getting Help

- `kernel --help` - Show all available commands
- `kernel <command> --help` - Get help for a specific command

## Documentation

For complete documentation, visit:

- [📖 Documentation](https://www.kernel.sh/docs)
- [🚀 Quickstart Guide](https://www.kernel.sh/docs/quickstart)
- [📋 CLI Reference](https://www.kernel.sh/docs/reference/cli)

## Support

- [Discord Community](https://discord.gg/kernel)
- [GitHub Issues](https://github.com/onkernel/kernel/issues)
- [Documentation](https://www.kernel.sh/docs)

---

For development and contribution information, see [DEVELOPMENT.md](./DEVELOPMENT.md).
