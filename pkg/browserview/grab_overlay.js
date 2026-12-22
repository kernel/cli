((ownerId) => {
  const owners = (window.__kernelGrabOwners = window.__kernelGrabOwners || Object.create(null));
  const sel = `[data-kernel-grab-owner="${ownerId}"]`;
  if (owners[ownerId] && typeof owners[ownerId].teardown === "function") {
    try { owners[ownerId].teardown(); } catch (_) {}
  }
  for (const stale of Array.from(document.querySelectorAll(sel))) {
    if (stale.parentNode) stale.parentNode.removeChild(stale);
  }

  const rootEl = document.documentElement || document.body;
  if (!rootEl) return "no-root";

  const gen = ((owners[ownerId] && owners[ownerId].gen) || 0) + 1;

  const host = document.createElement("div");
  host.setAttribute("data-kernel-grab-owner", ownerId);
  host.style.cssText =
    "position:fixed;inset:0;z-index:2147483647;pointer-events:none;background:transparent;";
  const shadow = host.attachShadow({ mode: "closed" });

  const box = document.createElement("div");
  box.style.cssText =
    "position:fixed;display:none;pointer-events:none;box-sizing:border-box;" +
    "border:2px solid #7c5cff;background:rgba(124,92,255,0.14);border-radius:3px;";
  const label = document.createElement("div");
  label.style.cssText =
    "position:fixed;display:none;pointer-events:none;font:12px/1.3 monospace;" +
    "background:#111318;color:#eef0f6;padding:2px 6px;border-radius:3px;" +
    "border:1px solid #7c5cff;max-width:60vw;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;";
  shadow.appendChild(box);
  shadow.appendChild(label);

  function ensureAttached() {
    if (!host.parentNode && rootEl) {
      rootEl.appendChild(host);
    }
  }
  ensureAttached();

  const safeAttrs = new Set([
    "id", "class", "role", "type", "name", "aria-label", "placeholder", "title", "alt", "href", "src",
  ]);
  const urlAttrs = new Set(["href", "src"]);
  const voidTags = new Set([
    "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr",
  ]);

  function scrubHTTPURL(raw) {
    try {
      const u = new URL(raw, location.href);
      if (u.protocol !== "http:" && u.protocol !== "https:") return "";
      return u.origin + u.pathname;
    } catch (_) {
      return "";
    }
  }

  function escapeAttr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  function escapeText(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  function cssEscape(s) {
    if (typeof CSS !== "undefined" && typeof CSS.escape === "function") {
      return CSS.escape(s);
    }
    return String(s).replace(/([^\w-])/g, "\\$1");
  }

  function buildSelector(el) {
    if (!el || el.nodeType !== 1) return "";
    if (el.id) return "#" + cssEscape(el.id);
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 6) {
      let seg = node.tagName.toLowerCase();
      if (node.id) {
        parts.unshift("#" + cssEscape(node.id));
        break;
      }
      const cls = Array.from(node.classList || []).slice(0, 2).map(cssEscape).join(".");
      if (cls) seg += "." + cls;
      const parent = node.parentElement;
      if (parent) {
        const same = Array.from(parent.children).filter((c) => c.tagName === node.tagName);
        if (same.length > 1) {
          seg += ":nth-of-type(" + (same.indexOf(node) + 1) + ")";
        }
      }
      parts.unshift(seg);
      node = parent;
    }
    return parts.join(" > ").slice(0, 512);
  }

  // Shallow allowlisted serialization: only the target element's own tag, allowlisted
  // attributes, and rendered innerText — never deep-clones templates, comments, scripts,
  // or hidden descendant inputs.
  function redactedOuterHTML(el, visibleText) {
    try {
      const tag = String(el.tagName || "").toLowerCase();
      if (!tag) return "";
      let open = "<" + tag;
      for (const attr of Array.from(el.attributes || [])) {
        const lower = attr.name.toLowerCase();
        if (!safeAttrs.has(lower)) continue;
        let val = attr.value || "";
        if (urlAttrs.has(lower)) {
          val = scrubHTTPURL(val);
          if (!val) continue;
        }
        open += " " + lower + '="' + escapeAttr(val.slice(0, 256)) + '"';
      }
      open += ">";
      if (voidTags.has(tag)) return open.slice(0, 2048);
      const body = visibleText ? escapeText(visibleText.slice(0, 256)) : "";
      return (open + body + "</" + tag + ">").slice(0, 2048);
    } catch (_) {
      return "";
    }
  }

  function pageClipRect(el) {
    const r = el.getBoundingClientRect();
    if (!r || r.width <= 0 || r.height <= 0) return { x: 0, y: 0, width: 0, height: 0 };
    const pad = 8;
    const vv = window.visualViewport;
    const minX = vv ? vv.offsetLeft : 0;
    const minY = vv ? vv.offsetTop : 0;
    const maxX = vv ? vv.offsetLeft + vv.width : window.innerWidth;
    const maxY = vv ? vv.offsetTop + vv.height : window.innerHeight;

    const left = Math.max(minX, r.left - pad);
    const top = Math.max(minY, r.top - pad);
    const right = Math.min(maxX, r.right + pad);
    const bottom = Math.min(maxY, r.bottom + pad);
    if (right <= left || bottom <= top) return { x: 0, y: 0, width: 0, height: 0 };

    const sx = window.scrollX || window.pageXOffset || 0;
    const sy = window.scrollY || window.pageYOffset || 0;
    return { x: left + sx, y: top + sy, width: right - left, height: bottom - top };
  }

  function targetAt(x, y) {
    const el = document.elementFromPoint(x, y);
    if (!el || el === host || el === rootEl) return null;
    return el;
  }

  // Hide/detach only this owner's visible highlight host after 30s of idle so a
  // disconnected session leaves no visual artifact, while keeping its owner-keyed
  // hover/pick handlers live and lazily re-attaching on hover.
  let idleTimer = 0;
  function armIdleHide() {
    if (idleTimer) clearTimeout(idleTimer);
    idleTimer = setTimeout(() => {
      if (owners[ownerId] && owners[ownerId].gen === gen) {
        box.style.display = "none";
        label.style.display = "none";
        if (host.parentNode) host.parentNode.removeChild(host);
      }
    }, 30000);
  }

  function teardown() {
    if (idleTimer) {
      clearTimeout(idleTimer);
      idleTimer = 0;
    }
    if (host.parentNode) host.parentNode.removeChild(host);
    if (owners[ownerId] && owners[ownerId].gen === gen) {
      delete owners[ownerId];
    }
  }

  armIdleHide();

  owners[ownerId] = {
    gen,
    hover(x, y) {
      armIdleHide();
      const el = targetAt(x, y);
      if (!el) {
        box.style.display = "none";
        label.style.display = "none";
        return;
      }
      ensureAttached();
      const r = el.getBoundingClientRect();
      box.style.display = "block";
      box.style.left = r.left + "px";
      box.style.top = r.top + "px";
      box.style.width = r.width + "px";
      box.style.height = r.height + "px";

      label.textContent = buildSelector(el);
      label.style.display = "block";
      label.style.left = Math.max(4, r.left) + "px";
      label.style.top = Math.max(4, r.top - 24) + "px";
    },
    pick(x, y) {
      const el = targetAt(x, y);
      teardown();
      if (!el) return "";
      const tag = el.tagName;
      const isFormControl = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
      const visibleText = isFormControl ? "" : (el.innerText || "").slice(0, 512);
      return JSON.stringify({
        selector: buildSelector(el),
        tag: tag.toLowerCase(),
        id: el.id || "",
        classes: typeof el.className === "string" ? el.className.slice(0, 256) : "",
        text: visibleText,
        outerHTML: redactedOuterHTML(el, visibleText),
        url: scrubHTTPURL(location.href),
        pageTitle: (document.title || "").slice(0, 256),
        rect: pageClipRect(el),
      });
    },
    teardown,
  };
  return "active";
})
