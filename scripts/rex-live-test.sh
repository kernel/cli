#!/usr/bin/env bash
# Live end-to-end checks for the Kernel x Rex integration.
#
# Run from a shell inside a Rex pane (REX_BLOCK/REX_SESSION set), authenticated with
# `kernel login` (KERNEL_API_KEY is ignored so the Rex server path is exercised too).
# Creates real Kernel browsers (deleted on exit) and drives the viewer panes exactly as a
# user would: keys/text/mouse go through `rex send`/`rex send-key`, the viewer's status row is
# read with `rex capture`, and page-side effects are checked with `kernel browsers repl`.
#
#   scripts/rex-live-test.sh            # all checks
#   KERNEL_BIN=./bin/kernel scripts/rex-live-test.sh
#
# The element-grab check runs in a separate Rex window with a fake "claude" agent pane, so it
# never pastes into the pane running this script.
set -uo pipefail
unset KERNEL_API_KEY

[[ -n "${REX_BLOCK:-}" ]] || { echo "run this inside a Rex pane"; exit 2; }
tmpdir=$(mktemp -d)
mkdir -p "$tmpdir/bin"
ln -s "$(command -v "${KERNEL_BIN:-kernel}")" "$tmpdir/bin/kernel"
rex_path=${REX_BIN_DIR:+$REX_BIN_DIR/rex}
ln -s "${rex_path:-$(command -v rex)}" "$tmpdir/bin/rex"
export PATH="$tmpdir/bin:$PATH"
KERNEL=kernel REX=rex

pass=0 fail=0
ok() { echo "  PASS $*"; pass=$((pass + 1)); }
bad() { echo "  FAIL $*"; fail=$((fail + 1)); }
check() { local name=$1; shift; if "$@"; then ok "$name"; else bad "$name"; fi; }

sessions=() blocks=()
cleanup() {
	for s in "${sessions[@]}"; do "$KERNEL" browsers delete "$s" >/dev/null 2>&1; done
	for b in "${blocks[@]}"; do "$REX" block close "$b" >/dev/null 2>&1; done
	rm -rf "$tmpdir"
}
trap cleanup EXIT

status() { "$REX" capture -b "$1" --trim 2>/dev/null | tail -1; }
state() { status "$1" | awk -F'|' '{gsub(/ /, "", $2); print $2}'; }
js() { "$KERNEL" browsers repl "$1" "{ repl.write(JSON.stringify(await js(\`$2\`))); }" 2>/dev/null | tail -1; }
cmd() { "$REX" send-key -b "$1" 'ctrl+]' && "$REX" send -b "$1" "$2"; }
status_has() { [[ "$(status "$1")" == *"$2"* ]]; }
url_is() { [[ "$("$KERNEL" browsers repl "$1" '{ repl.write((await pageInfo()).url) }' 2>/dev/null | tail -1)" == "$2" ]]; }
js_is() { [[ "$(js "$1" "$2")" == "$3" ]]; }
has_new_block() { [[ -n "$(new_block "$1")" ]]; }
block_gone() { ! "$REX" block ls 2>/dev/null | grep -q "$1"; }
wait_for() { # wait_for SECONDS COMMAND...
	local deadline=$((SECONDS + $1)); shift
	until "$@"; do ((SECONDS < deadline)) || return 1; sleep 0.5; done
}
blocks_now() { "$REX" block ls 2>/dev/null | awk 'NR > 1 {print $2}'; }
new_block() { comm -13 <(sort <<<"$1") <(blocks_now | sort) | head -1; }
pane_px() { "$REX" block call -b "$1" size | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["columns"]*d["cell_width_px"], d["rows"], d["cell_width_px"], d["cell_height_px"])'; }
create() { "$KERNEL" browsers create "$@" -o json 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)["session_id"])'; }

echo "== zero-Lua split: kernel browsers create --split right"
before=$(blocks_now)
A=$(create --start-url https://httpbin.org/forms/post --timeout 900 --split right) || { echo "create failed"; exit 1; }
sessions+=("$A")
wait_for 30 has_new_block "$before"
BA=$(new_block "$before"); blocks+=("$BA")
check "viewer pane opened" test -n "$BA"
check "create --split pane is labeled for the Rex actions" bash -c 'rex block ls | grep "$1" | grep -q "httpbin.org \[kernel:$2\]"' _ "$BA" "$A"
check "viewer goes live" wait_for 30 status_has "$BA" '| live |'

echo "== URL bar (Ctrl+] l), typing, paste, pixel-accurate mouse"
cmd "$BA" l; sleep 0.5
check "URL bar opens prefilled" status_has "$BA" 'URL: https://httpbin.org/forms/post'
"$REX" send -b "$BA" 'example.com'; "$REX" send-key -b "$BA" enter
check "URL bar navigates" wait_for 20 url_is "$A" https://example.com/
"$KERNEL" browsers repl "$A" '{ await gotoUrl("https://httpbin.org/forms/post"); await waitForLoad(); }' >/dev/null 2>&1
js "$A" 'window.__clicks = []; document.addEventListener("mousedown", e => __clicks.push([e.clientX, e.clientY, e.isTrusted]), true); document.querySelector("input[name=custname]").focus(); 1' >/dev/null
"$REX" send -b "$BA" 'Kernel Rex'; "$REX" send-key -b "$BA" backspace; "$REX" send -b "$BA" 'x'
check "keyboard reaches page" wait_for 5 js_is "$A" 'document.querySelector("input[name=custname]").value' '"Kernel Rex"'
js "$A" 'document.querySelector("textarea[name=comments]").focus(); 1' >/dev/null
"$REX" send -b "$BA" $'\x1b[200~line 1\nline \xc3\xa9 2\x1b[201~'
check "bracketed paste (newline + UTF-8)" wait_for 5 js_is "$A" 'document.querySelector("textarea[name=comments]").value' '"line 1\nline é 2"'
read -r _ rows cw ch < <(pane_px "$BA"); cols=$("$REX" block call -b "$BA" size | python3 -c 'import json,sys; print(json.load(sys.stdin)["columns"])')
x=$((cols * cw / 2)) y=$((ch + (rows - 1) * ch / 2))
"$REX" send -b "$BA" $'\x1b[<0;'"$x;$y"'M'; "$REX" send -b "$BA" $'\x1b[<0;'"$x;$y"'m'; sleep 1
click=$(js "$A" 'JSON.stringify([__clicks.at(-1), innerWidth, innerHeight])')
check "pane-center click lands within 6px of page center ($click)" python3 -c "
import json,sys; c,w,h=json.loads(json.loads(sys.argv[1])); sys.exit(0 if c and c[2] and abs(c[0]-w/2)<=6 and abs(c[1]-h/2)<=6 else 1)" "$click"

echo "== tabs, history, bfcache, pause"
"$KERNEL" browsers repl "$A" '{ await newTab("https://example.org"); await waitMs(2000); }' >/dev/null 2>&1
cmd "$BA" t
check "Ctrl+] t switches tab" wait_for 10 status_has "$BA" example.org
cmd "$BA" t; sleep 2
"$KERNEL" browsers repl "$A" '{ await gotoUrl("https://example.com"); await waitForLoad(); }' >/dev/null 2>&1; sleep 1
cmd "$BA" '['
check "back navigation (bfcache) settles to live, not stuck loading" wait_for 6 status_has "$BA" '| live |'
cmd "$BA" p
check "pause" wait_for 5 status_has "$BA" '| paused |'
"$KERNEL" browsers repl "$A" '{ await gotoUrl("https://example.org"); await waitForLoad(); }' >/dev/null 2>&1; sleep 1
check "navigation while paused keeps the paused status" status_has "$BA" '| paused |'
cmd "$BA" p
check "resume" wait_for 5 status_has "$BA" '| live |'

echo "== Lua actions: kernel_split fit_viewport, kernel_attach, kernel_delete"
out=$("$REX" do kernel_split url=https://example.com fit_viewport=true timeout=900 focus=false --json --timeout 90s 2>/dev/null)
B=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["session_id"])' "$out" 2>/dev/null); sessions+=("$B")
BB=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["block_id"].split(":")[1][-6:])' "$out" 2>/dev/null)
check "kernel_split returns session + labeled block" bash -c 'rex block ls | grep -q "kernel:$1"' _ "$B"
wait_for 30 status_has "$BB" '| live |'
# A new Rex block starts at 80x24 until a client sizes it; wait for that, then for the debounced refit.
wait_for 20 bash -c 'rex block call -b "$1" size | grep -q "\"owner\":\"client:"' _ "$BB"; sleep 3
fp=$(js "$B" '[innerWidth, innerHeight, outerWidth, outerHeight, screen.width, screen.height]')
read -r ppx prow pcw pch < <(pane_px "$BB")
check "fit_viewport: page == pane, window/screen consistent ($fp vs ${ppx}x$(((prow - 1) * pch)))" python3 -c "
import json,sys; iw,ih,ow,oh,sw,sh=json.loads(sys.argv[1]); pw,ph=int(sys.argv[2]),int(sys.argv[3])
sys.exit(0 if iw==pw==ow==sw and abs(ih-ph)<=2 and ih<oh<=sh else 1)" "$fp" "$ppx" "$(((prow - 1) * pch))"
before=$(blocks_now)
"$KERNEL" browsers attach "$B" --split down --split-ratio 0.4 >/dev/null 2>&1
wait_for 20 has_new_block "$before"
BZ=$(new_block "$before"); blocks+=("$BZ")
check "zero-Lua attach --split down --split-ratio 0.4" test -n "$BZ"
check "attach --split pane is labeled for the Rex actions" bash -c 'rex block ls | grep "$1" | grep -q "\[kernel:$2\]"' _ "$BZ" "$B"
focused=$("$REX" do kernel_attach session_id="$B" --json --timeout 60s 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("focused_existing"))')
check "kernel_attach focuses the existing pane" test "$focused" = True
closed=$("$REX" do kernel_delete session_id="$B" --json --timeout 60s 2>/dev/null | python3 -c 'import json,sys; print(len(json.load(sys.stdin).get("closed_blocks", [])))')
check "kernel_delete closes both the Lua and --split panes ($closed closed)" test "$closed" = 2
check "no viewer pane left for the deleted session" wait_for 20 bash -c '! rex block ls | grep -qE "$1|$2"' _ "$BB" "$BZ"

echo "== element grab (Ctrl+] g) into an isolated fake agent"
mkdir -p "$tmpdir/decoy"; printf '#!/bin/bash\nstty raw -echo\ncat > %s\n' "$tmpdir/received" >"$tmpdir/decoy/claude"; chmod +x "$tmpdir/decoy/claude"
wid=$("$REX" run --focus=false --shell=none --label rex-live-test-agent --json -- "$tmpdir/decoy/claude" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["block_ids"][0])')
blocks+=("$wid")
gv=$("$REX" split -b "$wid" --split right --focus=false --shell=none --label rex-live-test-viewer --json -- "$(command -v "$KERNEL")" browsers attach "$A" | python3 -c 'import json,sys; print(json.load(sys.stdin)["block_ids"][0])')
blocks+=("$gv")
wait_for 30 status_has "$gv" '| live |'
read -r _ grows gcw gch < <(pane_px "$gv"); gcols=$("$REX" block call -b "$gv" size | python3 -c 'import json,sys; print(json.load(sys.stdin)["columns"])')
cmd "$gv" g; sleep 1
gx=$((gcols * gcw / 2)) gy=$((gch + (grows - 1) * gch / 2))
"$REX" send -b "$gv" $'\x1b[<0;'"$gx;$gy"'M'; "$REX" send -b "$gv" $'\x1b[<0;'"$gx;$gy"'m'
check "grab pasted a prompt into the adjacent agent" wait_for 15 bash -c "grep -aq 'element: .*url: .*screenshot: ' $tmpdir/received 2>/dev/null"
shot=$(grep -ao 'screenshot: [^[:cntrl:]]*\.png' "$tmpdir/received" 2>/dev/null | head -1 | cut -d' ' -f2)
check "grab screenshot is a private PNG" bash -c "[[ -n '$shot' && \$(stat -f %Sp '$shot' 2>/dev/null || stat -c %A '$shot') == -rw------- ]] && file '$shot' | grep -q PNG"

echo
echo "passed $pass, failed $fail"
((fail == 0))
