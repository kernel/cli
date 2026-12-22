(() => {
  if (typeof window.__kernelCursorDispose === "function") {
    try { window.__kernelCursorDispose(); } catch (_) {}
  }

  let lastSent = "";
  let scheduled = false;
  let lastX = 0;
  let lastY = 0;
  let hasPoint = false;

  const textInputTypes = new Set([
    "", "text", "search", "url", "tel", "email", "password", "number",
  ]);

  function resolveAuto(el) {
    if (!el || el.nodeType !== 1) return "default";
    const tag = el.tagName;
    if (tag === "TEXTAREA" || el.isContentEditable) return "text";
    if (tag === "INPUT") {
      const t = (el.getAttribute("type") || "").toLowerCase();
      return textInputTypes.has(t) ? "text" : "default";
    }
    if (el.closest && el.closest("a[href], area[href]")) return "pointer";
    return "default";
  }

  function cursorAt(x, y) {
    const el = document.elementFromPoint(x, y);
    if (!el) return "default";
    if (el.tagName === "IFRAME" || el.tagName === "FRAME") {
      lastSent = "";
      return "default";
    }
    const raw = (getComputedStyle(el).cursor || "").trim();
    if (!raw || raw === "auto") return resolveAuto(el);
    return raw;
  }

  function flush() {
    scheduled = false;
    if (!hasPoint) return;
    const shape = cursorAt(lastX, lastY);
    if (shape === lastSent) return;
    lastSent = shape;
    try {
      if (typeof window.__kernelCursorShape === "function") {
        window.__kernelCursorShape(shape);
      }
    } catch (_) {}
  }

  function onMove(e) {
    lastX = e.clientX;
    lastY = e.clientY;
    hasPoint = true;
    if (!scheduled) {
      scheduled = true;
      if (typeof requestAnimationFrame === "function") {
        requestAnimationFrame(flush);
      } else {
        setTimeout(flush, 30);
      }
    }
  }

  function onLeave() {
    lastSent = "";
    hasPoint = false;
  }

  const opts = { capture: true, passive: true };
  window.addEventListener("pointermove", onMove, opts);
  window.addEventListener("pointerover", onMove, opts);
  window.addEventListener("pointerdown", onMove, opts);
  window.addEventListener("pointerup", onMove, opts);
  document.addEventListener("pointerleave", onLeave, opts);

  window.__kernelCursorDispose = () => {
    window.removeEventListener("pointermove", onMove, opts);
    window.removeEventListener("pointerover", onMove, opts);
    window.removeEventListener("pointerdown", onMove, opts);
    window.removeEventListener("pointerup", onMove, opts);
    document.removeEventListener("pointerleave", onLeave, opts);
    lastSent = "";
    hasPoint = false;
  };
})();
