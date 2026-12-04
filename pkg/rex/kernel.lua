-- Kernel x Rex integration module
-- Installed via `kernel rex install` into ~/.config/rex/kernel.lua
-- Usage in ~/.config/rex/init.lua:
--   require("kernel").setup()

local M = {}

local TERMINAL_FLAVOR = "com.superlogical.terminal.shell"

local function trim(s)
  if type(s) ~= "string" then
    return ""
  end
  return (s:gsub("^%s+", ""):gsub("%s+$", ""))
end

local function split_csv(val)
  local out = {}
  if type(val) == "table" then
    for i = 1, #val do
      local item = trim(tostring(val[i]))
      if item ~= "" then
        out[#out + 1] = item
      end
    end
    return out
  end
  if type(val) == "string" then
    for part in val:gmatch("[^,]+") do
      local item = trim(part)
      if item ~= "" then
        out[#out + 1] = item
      end
    end
  end
  return out
end

local function is_list(t)
  if type(t) ~= "table" then
    return false
  end
  local n = #t
  if n == 0 then
    return next(t) == nil
  end
  return true
end

local function first_non_empty(...)
  for i = 1, select("#", ...) do
    local v = select(i, ...)
    if type(v) == "string" and trim(v) ~= "" then
      return trim(v)
    end
  end
  return nil
end

local function normalize_url(input)
  local s = trim(input)
  if s == "" then
    return nil
  end
  if not s:match("^[%a][%a%d%+%-%.]*://") then
    return "https://" .. s
  end
  return s
end

local function short_id(id)
  if type(id) ~= "string" then
    return ""
  end
  if #id <= 10 then
    return id
  end
  return id:sub(1, 10)
end

local function block_tag(session_id)
  return "[kernel:" .. session_id .. "]"
end

local function make_label(session_id, name, url)
  local display = first_non_empty(name)
  if not display and type(url) == "string" and url ~= "" then
    local host = url:match("^[%a][%a%d%+%-%.]*://([^/%?#]+)")
    if host and host ~= "" then
      display = host
    end
  end
  if display then
    return display .. " " .. block_tag(session_id)
  end
  return "browser " .. block_tag(session_id)
end

local function merge_defaults(defaults, args)
  local merged = {}
  if type(defaults) == "table" then
    for k, v in pairs(defaults) do
      merged[k] = v
    end
  end
  if type(args) == "table" then
    for k, v in pairs(args) do
      if v ~= nil then
        merged[k] = v
      end
    end
  end
  return merged
end

local function kernel_exec_json(cfg, subargs, timeout_sec)
  local argv = { cfg.kernel_bin }
  for i = 1, #subargs do
    argv[#argv + 1] = subargs[i]
  end
  local r, err = rex.exec(argv, { timeout = timeout_sec or cfg.exec_timeout })
  if r == nil then
    error("failed to execute " .. cfg.kernel_bin .. ": " .. tostring(err), 0)
  end
  if not r.ok then
    local msg = first_non_empty(r.stderr, r.stdout, "exit status " .. tostring(r.code))
    error(cfg.kernel_bin .. " failed: " .. msg, 0)
  end
  local stdout = trim(r.stdout)
  if stdout == "" then
    return {}
  end
  local decoded, jerr = rex.json.decode(stdout)
  if decoded == nil and jerr ~= nil then
    error("invalid JSON from " .. cfg.kernel_bin .. ": " .. tostring(jerr), 0)
  end
  return decoded
end

local MAX_PICKER_PAGES = 5
local PAGE_LIMIT = 100
-- `kernel profiles list` requests per_page+1 internally to probe hasMore against an API cap of 100.
local PROFILE_PAGE_LIMIT = 99

local function list_browsers(cfg, opts)
  local all = {}
  local seen = {}
  local offset = 0
  for _ = 1, MAX_PICKER_PAGES do
    local argv = { "browsers", "list", "-o", "json", "--limit", tostring(PAGE_LIMIT), "--offset", tostring(offset) }
    if opts.project and opts.project ~= "" then
      argv[#argv + 1] = "--project"
      argv[#argv + 1] = opts.project
    end
    if opts.query and opts.query ~= "" then
      argv[#argv + 1] = "--query"
      argv[#argv + 1] = opts.query
    end
    local res = kernel_exec_json(cfg, argv, cfg.exec_timeout)
    if not is_list(res) or #res == 0 then
      break
    end
    for i = 1, #res do
      local item = res[i]
      local key = type(item) == "table" and item.session_id or nil
      if key and key ~= "" and not seen[key] then
        seen[key] = true
        all[#all + 1] = item
      end
    end
    if #res < PAGE_LIMIT then
      break
    end
    offset = offset + #res
  end
  return all
end

local function list_profiles(cfg, opts)
  local all = {}
  local seen = {}
  for page = 1, MAX_PICKER_PAGES do
    local argv = { "profiles", "list", "-o", "json", "--per-page", tostring(PROFILE_PAGE_LIMIT), "--page", tostring(page) }
    if opts.project and opts.project ~= "" then
      argv[#argv + 1] = "--project"
      argv[#argv + 1] = opts.project
    end
    if opts.query and opts.query ~= "" then
      argv[#argv + 1] = "--query"
      argv[#argv + 1] = opts.query
    end
    local res = kernel_exec_json(cfg, argv, cfg.exec_timeout)
    if not is_list(res) or #res == 0 then
      break
    end
    for i = 1, #res do
      local item = res[i]
      local key = type(item) == "table" and item.id or nil
      if key and key ~= "" and not seen[key] then
        seen[key] = true
        all[#all + 1] = item
      end
    end
    if #res < PROFILE_PAGE_LIMIT then
      break
    end
  end
  return all
end

local function list_proxies(cfg, opts)
  local all = {}
  local seen = {}
  local offset = 0
  for _ = 1, MAX_PICKER_PAGES do
    local argv = { "proxies", "list", "-o", "json", "--limit", tostring(PAGE_LIMIT), "--offset", tostring(offset) }
    if opts.project and opts.project ~= "" then
      argv[#argv + 1] = "--project"
      argv[#argv + 1] = opts.project
    end
    if opts.query and opts.query ~= "" then
      argv[#argv + 1] = "--query"
      argv[#argv + 1] = opts.query
    end
    local res = kernel_exec_json(cfg, argv, cfg.exec_timeout)
    if not is_list(res) or #res == 0 then
      break
    end
    for i = 1, #res do
      local item = res[i]
      local key = type(item) == "table" and item.id or nil
      if key and key ~= "" and not seen[key] then
        seen[key] = true
        all[#all + 1] = item
      end
    end
    if #res < PAGE_LIMIT then
      break
    end
    offset = offset + #res
  end
  return all
end

local function list_vaults(cfg, opts)
  local all = {}
  local seen = {}
  local offset = 0
  for _ = 1, MAX_PICKER_PAGES do
    local argv = { "vaults", "list", "-o", "json", "--limit", tostring(PAGE_LIMIT), "--offset", tostring(offset) }
    if opts.project and opts.project ~= "" then
      argv[#argv + 1] = "--project"
      argv[#argv + 1] = opts.project
    end
    if opts.query and opts.query ~= "" then
      argv[#argv + 1] = "--query"
      argv[#argv + 1] = opts.query
    end
    local res = kernel_exec_json(cfg, argv, cfg.exec_timeout)
    local items = nil
    local next_offset = nil
    if type(res) == "table" and is_list(res.vaults) then
      items = res.vaults
      next_offset = res.next_offset
    elseif is_list(res) then
      items = res
    end
    if not items or #items == 0 then
      break
    end
    for i = 1, #items do
      local item = items[i]
      local key = type(item) == "table" and first_non_empty(item.name, item.id) or nil
      if key and not seen[key] then
        seen[key] = true
        all[#all + 1] = item
      end
    end
    if next_offset ~= nil and tonumber(next_offset) and tonumber(next_offset) > offset then
      offset = tonumber(next_offset)
    elseif #items < PAGE_LIMIT then
      break
    else
      offset = offset + #items
    end
  end
  return all
end

local function build_create_argv(opts)
  local argv = { "browsers", "create", "-o", "json", "--yes" }

  if opts.project and opts.project ~= "" then
    argv[#argv + 1] = "--project"
    argv[#argv + 1] = tostring(opts.project)
  end
  if opts.url and trim(tostring(opts.url)) ~= "" then
    argv[#argv + 1] = "--start-url"
    argv[#argv + 1] = normalize_url(tostring(opts.url))
  end
  if opts.name and trim(tostring(opts.name)) ~= "" then
    argv[#argv + 1] = "--name"
    argv[#argv + 1] = trim(tostring(opts.name))
  end
  if opts.profile_id and trim(tostring(opts.profile_id)) ~= "" then
    argv[#argv + 1] = "--profile-id"
    argv[#argv + 1] = trim(tostring(opts.profile_id))
  elseif opts.profile and trim(tostring(opts.profile)) ~= "" then
    argv[#argv + 1] = "--profile-name"
    argv[#argv + 1] = trim(tostring(opts.profile))
  end
  if opts.save_changes == true then
    argv[#argv + 1] = "--save-changes"
  end
  if opts.proxy_id and trim(tostring(opts.proxy_id)) ~= "" then
    argv[#argv + 1] = "--proxy-id"
    argv[#argv + 1] = trim(tostring(opts.proxy_id))
  elseif opts.proxy and trim(tostring(opts.proxy)) ~= "" then
    argv[#argv + 1] = "--proxy-name"
    argv[#argv + 1] = trim(tostring(opts.proxy))
  elseif opts.proxy_mode and trim(tostring(opts.proxy_mode)) ~= "" then
    argv[#argv + 1] = "--proxy-mode"
    argv[#argv + 1] = trim(tostring(opts.proxy_mode))
  end

  local vaults = split_csv(opts.vaults or opts.vault)
  for i = 1, #vaults do
    argv[#argv + 1] = "--vault"
    argv[#argv + 1] = vaults[i]
  end

  if opts.captcha_solver == true then
    argv[#argv + 1] = "--captcha-solver"
  end
  if opts.stealth == true then
    argv[#argv + 1] = "--stealth"
  end
  if opts.headless == true then
    argv[#argv + 1] = "--headless"
  end
  if opts.gpu == true then
    argv[#argv + 1] = "--gpu"
  end
  if opts.kiosk == true then
    argv[#argv + 1] = "--kiosk"
  end
  if opts.region and trim(tostring(opts.region)) ~= "" then
    argv[#argv + 1] = "--region"
    argv[#argv + 1] = trim(tostring(opts.region))
  end
  if opts.timeout ~= nil then
    argv[#argv + 1] = "--timeout"
    argv[#argv + 1] = tostring(math.floor(tonumber(opts.timeout)))
  end
  if opts.viewport and trim(tostring(opts.viewport)) ~= "" then
    argv[#argv + 1] = "--viewport"
    argv[#argv + 1] = trim(tostring(opts.viewport))
  end
  if opts.memory and trim(tostring(opts.memory)) ~= "" then
    argv[#argv + 1] = "--memory"
    argv[#argv + 1] = trim(tostring(opts.memory))
  end

  return argv
end

local function build_attach_argv(cfg, session_id, opts)
  local argv = { cfg.kernel_bin, "browsers", "attach", session_id }
  if opts.project and opts.project ~= "" then
    argv[#argv + 1] = "--project"
    argv[#argv + 1] = tostring(opts.project)
  end
  if opts.fps ~= nil then
    argv[#argv + 1] = "--fps"
    argv[#argv + 1] = tostring(math.floor(tonumber(opts.fps)))
  end
  if opts.quality ~= nil then
    argv[#argv + 1] = "--quality"
    argv[#argv + 1] = tostring(math.floor(tonumber(opts.quality)))
  end
  if opts.fit_viewport == true then
    argv[#argv + 1] = "--fit-viewport"
  end
  if opts.renderer and trim(tostring(opts.renderer)) ~= "" then
    argv[#argv + 1] = "--renderer"
    argv[#argv + 1] = trim(tostring(opts.renderer))
  end
  if opts.no_chrome == true then
    argv[#argv + 1] = "--no-chrome"
  end
  return argv
end

local function find_attached_blocks(session_id)
  local res, err = rex.session.list_blocks({})
  if err ~= nil or type(res) ~= "table" then
    return {}
  end
  local blocks = res.blocks or res
  if type(blocks) ~= "table" then
    return {}
  end
  local needle = block_tag(session_id)
  local matches = {}
  for i = 1, #blocks do
    local b = blocks[i]
    if type(b) == "table" and type(b.label) == "string" then
      if b.label:find(needle, 1, true) then
        local bid = b.block_id or b.id
        if bid then
          matches[#matches + 1] = bid
        end
      end
    end
  end
  return matches
end

local function open_browser_block(cfg, ctx, session_id, label, opts)
  local placement = opts.placement or cfg.placement or "window"
  local layout = rex.layout.block({
    flavor = TERMINAL_FLAVOR,
    label = label,
    options = {
      command = build_attach_argv(cfg, session_id, opts),
      shell = "none",
    },
  })

  if placement == "split" then
    local req = {
      direction = opts.direction or "horizontal",
      side = opts.side or "after",
      ratio = opts.ratio or 0.5,
      layout = layout,
      focus = opts.focus ~= false,
    }
    if ctx.block_id then
      req.anchor_id = ctx.block_id
    end
    local r, err = rex.session.new_split(req)
    if err ~= nil then
      error("rex.session.new_split failed: " .. tostring(err), 0)
    end
    local bid = r.block_ids and r.block_ids[1] or r.block_id
    if bid then
      rex.session.set_block_label({ block_id = bid, label = label })
    end
    return { block_id = bid, window_id = r.window_id, placement = "split" }
  end

  if placement == "layer" or placement == "float" then
    local x = tonumber(opts.x) or 0.08
    local y = tonumber(opts.y) or 0.08
    local w = tonumber(opts.w) or 0.84
    local h = tonumber(opts.h) or 0.84
    local r, err = rex.session.new_layer({
      bounds = { x, y, w, h },
      layout = layout,
      focus = opts.focus ~= false,
    })
    if err ~= nil then
      error("rex.session.new_layer failed: " .. tostring(err), 0)
    end
    local bid = r.block_ids and r.block_ids[1] or r.block_id
    if bid then
      rex.session.set_block_label({ block_id = bid, label = label })
    end
    return { block_id = bid, layer_id = r.layer_id, window_id = r.window_id, placement = "layer" }
  end

  local r, err = rex.session.new_window({
    window_label = label,
    layout = layout,
    focus = opts.focus ~= false,
  })
  if err ~= nil then
    error("rex.session.new_window failed: " .. tostring(err), 0)
  end
  local bid = r.block_ids and r.block_ids[1] or r.block_id
  if bid then
    rex.session.set_block_label({ block_id = bid, label = label })
  end
  return { block_id = bid, window_id = r.window_id, placement = "window" }
end

local function create_and_open(cfg, ctx, opts)
  local browser = kernel_exec_json(cfg, build_create_argv(opts), cfg.create_timeout)
  local session_id = type(browser) == "table" and browser.session_id or nil
  if not session_id or session_id == "" then
    error("kernel browsers create did not return session_id", 0)
  end
  local label = make_label(session_id, browser.name or opts.name, browser.start_url or opts.url)
  local ok, opened = pcall(open_browser_block, cfg, ctx, session_id, label, opts)
  if not ok then
    -- Don't leave a billed browser running when its pane could not be opened.
    local del_argv = { cfg.kernel_bin, "browsers", "delete", session_id }
    if opts.project and opts.project ~= "" then
      del_argv[#del_argv + 1] = "--project"
      del_argv[#del_argv + 1] = tostring(opts.project)
    end
    local r = rex.exec(del_argv, { timeout = cfg.exec_timeout })
    local cleanup = (r and r.ok) and "deleted browser " .. session_id
      or "failed to delete browser " .. session_id .. "; delete it with: kernel browsers delete " .. session_id
    error(tostring(opened) .. " (" .. cleanup .. ")", 0)
  end
  return {
    session_id = session_id,
    name = browser.name,
    cdp_ws_url = browser.cdp_ws_url,
    live_view_url = browser.browser_live_view_url,
    block_id = opened.block_id,
    window_id = opened.window_id,
    layer_id = opened.layer_id,
    placement = opened.placement,
  }
end

local function attach_existing(cfg, ctx, session_id, opts)
  if opts.new_pane ~= true then
    local existing = find_attached_blocks(session_id)
    if #existing > 0 then
      local _, ferr = rex.session.focus_block({ block_id = existing[1] })
      if ferr == nil then
        return {
          session_id = session_id,
          block_id = existing[1],
          focused_existing = true,
        }
      end
    end
  end
  local info = nil
  local get_argv = { cfg.kernel_bin, "browsers", "get", session_id, "-o", "json" }
  if opts.project and opts.project ~= "" then
    get_argv[#get_argv + 1] = "--project"
    get_argv[#get_argv + 1] = tostring(opts.project)
  end
  local r = rex.exec(get_argv, { timeout = cfg.exec_timeout })
  if r and r.ok and trim(r.stdout) ~= "" then
    info = rex.json.decode(r.stdout)
  end
  local label = make_label(
    session_id,
    info and info.name or nil,
    info and info.start_url or nil
  )
  local opened = open_browser_block(cfg, ctx, session_id, label, opts)
  return {
    session_id = session_id,
    name = info and info.name or nil,
    cdp_ws_url = info and info.cdp_ws_url or nil,
    live_view_url = info and info.browser_live_view_url or nil,
    block_id = opened.block_id,
    window_id = opened.window_id,
    layer_id = opened.layer_id,
    placement = opened.placement,
    focused_existing = false,
  }
end

local function build_browser_pick_items(browsers)
  local items = {}
  for i = 1, #browsers do
    local b = browsers[i]
    local sid = b.session_id
    if sid and sid ~= "" then
      local title = first_non_empty(b.name, short_id(sid))
      local sub_parts = {}
      if type(b.profile) == "table" and first_non_empty(b.profile.name, b.profile.id) then
        sub_parts[#sub_parts + 1] = "profile:" .. first_non_empty(b.profile.name, b.profile.id)
      end
      if type(b.start_url) == "string" and b.start_url ~= "" then
        sub_parts[#sub_parts + 1] = b.start_url
      end
      if #sub_parts == 0 then
        sub_parts[#sub_parts + 1] = sid
      end
      local detail_parts = {}
      if b.region and b.region ~= "" then
        detail_parts[#detail_parts + 1] = b.region
      end
      if b.headless == true then
        detail_parts[#detail_parts + 1] = "headless"
      end
      items[#items + 1] = {
        id = sid,
        title = title,
        subtitle = table.concat(sub_parts, " · "),
        detail = table.concat(detail_parts, " "),
        icon = "globe",
      }
    end
  end
  return items
end

local function check_prompt_cancel(val, why, detail)
  if val ~= nil then
    return false
  end
  if why == "cancelled" or why == "timeout" then
    return true
  end
  rex.log("warn", "kernel prompt failed: " .. tostring(why) .. " " .. tostring(detail or ""))
  return true
end

local CREATE_ARGS = {
  url = "string?",
  name = "string?",
  profile = "string?",
  profile_id = "string?",
  save_changes = "boolean?",
  proxy = "string?",
  proxy_id = "string?",
  proxy_mode = "string?",
  vault = "any?",
  vaults = "any?",
  captcha_solver = "boolean?",
  stealth = "boolean?",
  headless = "boolean?",
  gpu = "boolean?",
  kiosk = "boolean?",
  region = "string?",
  timeout = "integer?",
  viewport = "string?",
  memory = "string?",
  placement = "string?",
  fit_viewport = "boolean?",
  fps = "integer?",
  quality = "integer?",
  renderer = "string?",
  no_chrome = "boolean?",
  focus = "boolean?",
  project = "string?",
}

local function copy_args(base, extra)
  local out = {}
  for k, v in pairs(base) do
    out[k] = v
  end
  for k, v in pairs(extra) do
    out[k] = v
  end
  return out
end

function M.setup(user_opts)
  user_opts = user_opts or {}
  local cfg = {
    kernel_bin = user_opts.kernel_bin or "kernel",
    placement = user_opts.placement or "window",
    exec_timeout = user_opts.exec_timeout or 15,
    create_timeout = user_opts.create_timeout or 25,
    defaults = user_opts.defaults or {},
  }

  -- Register OSC 7577 Program Resume trust rule at config load time when supported by the Rex server.
  if rex.set and rex.match and rex.match.name then
    rex.set("resume.trust.kernel", {
      command = { cfg.kernel_bin, "browsers", "attach", rex.match.name },
      flags = {
        ["--fps"] = { "keep", values = 1 },
        ["--quality"] = { "keep", values = 1 },
        ["--fit-viewport"] = "keep",
        ["--renderer"] = { "keep", values = 1 },
        ["--no-chrome"] = "keep",
        ["--project"] = { "keep", values = 1 },
      },
    })
  end

  -- 1. Pick an active browser (or type a URL to launch a new one)
  rex.action({
    name = "kernel_pick",
    title = "Kernel: Pick or Open Browser…",
    description = "Pick a running Kernel browser to focus/attach, or type a URL to create a new one.",
    category = "Kernel",
    keywords = "kernel browser pick attach open chrome live view",
    args = {
      query = "string?",
      placement = "string?",
      fit_viewport = "boolean?",
      fps = "integer?",
      new_pane = "boolean?",
      project = "string?",
    },
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local browsers = list_browsers(cfg, opts)
      local items = build_browser_pick_items(browsers)
      local choice, why, detail = rex.ui.pick({
        title = "Kernel Browsers",
        placeholder = "Filter sessions or type a URL to launch…",
        items = items,
        allow_other = true,
      })
      if check_prompt_cancel(choice, why, detail) then
        return
      end
      if type(choice) == "table" then
        opts.url = choice.text
        return create_and_open(cfg, ctx, opts)
      end
      return attach_existing(cfg, ctx, choice, opts)
    end,
  })

  -- 2. Create a new browser session and open live view
  rex.action({
    name = "kernel_new",
    title = "Kernel: New Browser…",
    description = "Create a new Kernel browser session (supports profile, proxy, vaults, stealth, viewport) and open live view.",
    category = "Kernel",
    keywords = "kernel browser new create launch url profile proxy vault",
    args = CREATE_ARGS,
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      if opts.url == nil and ctx.origin ~= "cli" and ctx.origin ~= "api" and ctx.origin ~= "script" then
        local url, why, detail = rex.ui.input({
          title = "New Kernel Browser URL",
          placeholder = "https://example.com (leave empty for blank)",
          confirm = "Launch Browser",
        })
        if check_prompt_cancel(url, why, detail) then
          return
        end
        if trim(url) ~= "" then
          opts.url = url
        end
      end
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- 3. Open a browser in a split beside the focused pane
  rex.action({
    name = "kernel_split",
    title = "Kernel: Split Browser Pane…",
    description = "Open a new or existing Kernel browser in a split beside the current pane.",
    category = "Kernel",
    keywords = "kernel browser split pane side beside agent",
    args = copy_args(CREATE_ARGS, {
      session_id = "string?",
      direction = "string?",
      side = "string?",
      ratio = "number?",
      new_pane = "boolean?",
    }),
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      opts.placement = "split"
      if opts.session_id and trim(opts.session_id) ~= "" then
        return attach_existing(cfg, ctx, trim(opts.session_id), opts)
      end
      if opts.url == nil and ctx.origin ~= "cli" and ctx.origin ~= "api" and ctx.origin ~= "script" then
        local url, why, detail = rex.ui.input({
          title = "Split Kernel Browser URL",
          placeholder = "https://example.com (leave empty for blank)",
          confirm = "Open Split",
        })
        if check_prompt_cancel(url, why, detail) then
          return
        end
        if trim(url) ~= "" then
          opts.url = url
        end
      end
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- 4. Open a browser in a floating overlay layer
  rex.action({
    name = "kernel_float",
    title = "Kernel: Floating Browser…",
    description = "Open a new or existing Kernel browser in a floating layer over the current window.",
    category = "Kernel",
    keywords = "kernel browser float layer overlay modal auth captcha",
    args = copy_args(CREATE_ARGS, {
      session_id = "string?",
      x = "number?",
      y = "number?",
      w = "number?",
      h = "number?",
      new_pane = "boolean?",
    }),
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      opts.placement = "layer"
      if opts.session_id and trim(opts.session_id) ~= "" then
        return attach_existing(cfg, ctx, trim(opts.session_id), opts)
      end
      if opts.url == nil and ctx.origin ~= "cli" and ctx.origin ~= "api" and ctx.origin ~= "script" then
        local url, why, detail = rex.ui.input({
          title = "Floating Kernel Browser URL",
          placeholder = "https://example.com (leave empty for blank)",
          confirm = "Open Floating Browser",
        })
        if check_prompt_cancel(url, why, detail) then
          return
        end
        if trim(url) ~= "" then
          opts.url = url
        end
      end
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- 5. Attach an existing browser session by ID or picker
  rex.action({
    name = "kernel_attach",
    title = "Kernel: Attach to Browser…",
    description = "Attach an existing Kernel browser session to a tab, split, or floating layer.",
    category = "Kernel",
    keywords = "kernel browser attach existing session focus",
    args = {
      session_id = "string?",
      placement = "string?",
      direction = "string?",
      side = "string?",
      ratio = "number?",
      fit_viewport = "boolean?",
      fps = "integer?",
      quality = "integer?",
      renderer = "string?",
      no_chrome = "boolean?",
      new_pane = "boolean?",
      focus = "boolean?",
      project = "string?",
    },
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local sid = opts.session_id
      if not sid or trim(sid) == "" then
        local browsers = list_browsers(cfg, opts)
        local items = build_browser_pick_items(browsers)
        if #items == 0 then
          error("no active Kernel browsers found", 0)
        end
        local picked, why, detail = rex.ui.pick({
          title = "Attach to Kernel Browser",
          placeholder = "Filter active sessions…",
          items = items,
        })
        if check_prompt_cancel(picked, why, detail) then
          return
        end
        sid = picked
      end
      return attach_existing(cfg, ctx, trim(sid), opts)
    end,
  })

  -- 6. Delete a browser session and close its attached Rex block(s)
  rex.action({
    name = "kernel_delete",
    title = "Kernel: Delete Browser…",
    description = "Delete a Kernel browser session and close any Rex panes attached to it.",
    category = "Kernel",
    keywords = "kernel browser delete close kill destroy",
    args = {
      session_id = "string?",
      project = "string?",
    },
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local sid = opts.session_id
      if not sid or trim(sid) == "" then
        local browsers = list_browsers(cfg, opts)
        local items = build_browser_pick_items(browsers)
        if #items == 0 then
          return { deleted = false, reason = "no_active_browsers" }
        end
        local picked, why, detail = rex.ui.pick({
          title = "Delete Kernel Browser",
          placeholder = "Select session to delete…",
          items = items,
        })
        if check_prompt_cancel(picked, why, detail) then
          return
        end
        sid = picked
      end
      sid = trim(sid)
      local argv = { cfg.kernel_bin, "browsers", "delete", sid }
      if opts.project and opts.project ~= "" then
        argv[#argv + 1] = "--project"
        argv[#argv + 1] = tostring(opts.project)
      end
      local r, err = rex.exec(argv, { timeout = cfg.exec_timeout })
      if r == nil then
        error("failed to execute " .. cfg.kernel_bin .. ": " .. tostring(err), 0)
      end
      if not r.ok then
        error(first_non_empty(r.stderr, r.stdout, "delete failed"), 0)
      end
      local blocks = find_attached_blocks(sid)
      for i = 1, #blocks do
        rex.call("block.close", { session_id = ctx.session_id, block_id = blocks[i] })
      end
      return { deleted = true, session_id = sid, closed_blocks = blocks }
    end,
  })

  -- 7. List or pick a Profile (launches a browser with the profile attached)
  rex.action({
    name = "kernel_profiles",
    title = "Kernel: Profiles…",
    description = "List Kernel browser profiles, or pick one to launch a browser with it attached.",
    category = "Kernel",
    keywords = "kernel profiles cookies logins session auth",
    args = copy_args(CREATE_ARGS, {
      query = "string?",
      list_only = "boolean?",
    }),
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local profiles = list_profiles(cfg, opts)
      if opts.list_only == true then
        return { profiles = profiles }
      end
      if #profiles == 0 then
        error("no Kernel profiles found", 0)
      end
      local items = {}
      for i = 1, #profiles do
        local p = profiles[i]
        if p.id and p.id ~= "" then
          items[#items + 1] = {
            id = p.id,
            title = first_non_empty(p.name, p.id),
            subtitle = p.id,
            detail = p.last_used_at or p.updated_at or "",
            icon = "person",
          }
        end
      end
      local picked, why, detail = rex.ui.pick({
        title = "Kernel Profiles (pick to launch browser)",
        placeholder = "Filter profiles…",
        items = items,
      })
      if check_prompt_cancel(picked, why, detail) then
        return
      end
      opts.profile_id = picked
      opts.profile = nil
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- 8. List or pick a Proxy (launches a browser routed through that proxy)
  rex.action({
    name = "kernel_proxies",
    title = "Kernel: Proxies…",
    description = "List Kernel proxies, or pick one to launch a browser routed through it.",
    category = "Kernel",
    keywords = "kernel proxies network egress isp residential mobile",
    args = copy_args(CREATE_ARGS, {
      query = "string?",
      list_only = "boolean?",
    }),
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local proxies = list_proxies(cfg, opts)
      if opts.list_only == true then
        return { proxies = proxies }
      end
      if #proxies == 0 then
        error("no Kernel proxies found", 0)
      end
      local items = {}
      for i = 1, #proxies do
        local p = proxies[i]
        if p.id and p.id ~= "" then
          local sub = {}
          if p.type and p.type ~= "" then
            sub[#sub + 1] = p.type
          end
          if p.ip_address and p.ip_address ~= "" then
            sub[#sub + 1] = p.ip_address
          end
          sub[#sub + 1] = p.id
          items[#items + 1] = {
            id = p.id,
            title = first_non_empty(p.name, p.id),
            subtitle = table.concat(sub, " · "),
            detail = p.status or "",
            icon = "server",
          }
        end
      end
      local picked, why, detail = rex.ui.pick({
        title = "Kernel Proxies (pick to launch browser)",
        placeholder = "Filter proxies…",
        items = items,
      })
      if check_prompt_cancel(picked, why, detail) then
        return
      end
      opts.proxy_id = picked
      opts.proxy = nil
      opts.proxy_mode = nil
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- 9. List or pick Vault(s) (launches a browser with selected vaults attached)
  rex.action({
    name = "kernel_vaults",
    title = "Kernel: Vaults…",
    description = "List Kernel vaults, or pick one or more vaults to attach to a new browser.",
    category = "Kernel",
    keywords = "kernel vaults credentials passwords payments cards",
    args = copy_args(CREATE_ARGS, {
      query = "string?",
      list_only = "boolean?",
    }),
    run = function(ctx, args)
      local opts = merge_defaults(cfg.defaults, args)
      local vaults = list_vaults(cfg, opts)
      if opts.list_only == true then
        return { vaults = vaults }
      end
      if #vaults == 0 then
        error("no Kernel vaults found", 0)
      end
      local items = {}
      for i = 1, #vaults do
        local v = vaults[i]
        local vid = first_non_empty(v.name, v.id)
        if vid then
          items[#items + 1] = {
            id = vid,
            title = first_non_empty(v.name, v.id),
            subtitle = v.id or "",
            detail = v.updated_at or "",
            icon = "database",
          }
        end
      end
      local picked, why, detail = rex.ui.pick({
        title = "Kernel Vaults (tick vaults to attach)",
        placeholder = "Filter vaults…",
        items = items,
        multiple = true,
        confirm = "Launch Browser",
      })
      if check_prompt_cancel(picked, why, detail) then
        return
      end
      if type(picked) ~= "table" or #picked == 0 then
        return
      end
      opts.vaults = picked
      return create_and_open(cfg, ctx, opts)
    end,
  })

  -- Optional keybindings when user supplies bind_prefix (e.g. "ctrl+b>k")
  if type(user_opts.bind_prefix) == "string" and user_opts.bind_prefix ~= "" then
    local p = user_opts.bind_prefix
    rex.bind(p .. ">b", "kernel_pick")
    rex.bind(p .. ">n", "kernel_new")
    rex.bind(p .. ">s", "kernel_split")
    rex.bind(p .. ">f", "kernel_float")
    rex.bind(p .. ">a", "kernel_attach")
    rex.bind(p .. ">d", "kernel_delete")
    rex.bind(p .. ">p", "kernel_profiles")
    rex.bind(p .. ">x", "kernel_proxies")
    rex.bind(p .. ">v", "kernel_vaults")
  end

  return M
end

return M
