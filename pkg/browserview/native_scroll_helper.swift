// Trackpad helper for the terminal browser viewer.
//
// stdin  (control): "arm 1" | "arm 0" | "quit"; EOF exits.
// stdout (events):  "s <deltaY> <deltaX> <precise:0|1> <phase> <momentum> <x> <y>"
//                   "z <magnification> <x> <y>"
//                   "scale <backingScaleFactor>"
// Scroll and zoom events are only emitted while armed AND when the cursor lies
// inside the frontmost on-screen window owned by a known terminal application.

import AppKit

signal(SIGPIPE, SIG_IGN)

let app = NSApplication.shared
app.setActivationPolicy(.prohibited)

// Only read and written on the main thread.
var armed = false

let terminalBundleHints: [String] = [
    "rex", "ghostty", "kitty", "wezterm", "iterm", "terminal", "alacritty", "cmux", "herdr", "warp", "rio",
]

func emit(_ line: String) {
    let bytes = Array((line + "\n").utf8)
    var offset = 0
    while offset < bytes.count {
        let written = bytes[offset...].withUnsafeBytes { write(STDOUT_FILENO, $0.baseAddress, $0.count) }
        if written < 0 {
            if errno == EINTR { continue }
            exit(0)
        }
        offset += written
    }
}

func emitScale() {
    emit("scale \(NSScreen.main?.backingScaleFactor ?? 2.0)")
}

func cursorPoint() -> CGPoint {
    CGEvent(source: nil)?.location ?? .zero
}

func isFrontmostTerminalAt(_ point: CGPoint) -> Bool {
    guard let front = NSWorkspace.shared.frontmostApplication else { return false }
    let bid = (front.bundleIdentifier ?? "").lowercased()
    let name = (front.localizedName ?? "").lowercased()
    let isTerm = terminalBundleHints.contains { bid.contains($0) || name.contains($0) }
    guard isTerm else { return false }

    // Confirm the topmost on-screen window under the cursor belongs to the frontmost terminal.
    guard let list = CGWindowListCopyWindowInfo(
        [.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID
    ) as? [[String: Any]] else {
        return false
    }
    let frontPID = front.processIdentifier
    for info in list {
        let layer = (info[kCGWindowLayer as String] as? Int) ?? 0
        if layer != 0 { continue }
        guard let boundsDict = info[kCGWindowBounds as String] as? NSDictionary,
              let rect = CGRect(dictionaryRepresentation: boundsDict),
              rect.contains(point) else {
            continue
        }
        let ownerPID = (info[kCGWindowOwnerPID as String] as? Int32) ?? 0
        return ownerPID == frontPID
    }
    return false
}

let monitor = NSEvent.addGlobalMonitorForEvents(matching: [.scrollWheel, .magnify]) { event in
    guard armed else { return }
    let point = cursorPoint()
    guard isFrontmostTerminalAt(point) else { return }
    if event.type == .magnify {
        emit("z \(event.magnification) \(point.x) \(point.y)")
        return
    }
    let precise = event.hasPreciseScrollingDeltas ? 1 : 0
    emit("s \(event.scrollingDeltaY) \(event.scrollingDeltaX) \(precise) "
        + "\(event.phase.rawValue) \(event.momentumPhase.rawValue) \(point.x) \(point.y)")
}

let screenObserver = NotificationCenter.default.addObserver(
    forName: NSApplication.didChangeScreenParametersNotification, object: nil, queue: .main
) { _ in
    emitScale()
}

Thread.detachNewThread {
    while let line = readLine() {
        switch line {
        case "arm 1": DispatchQueue.main.async { armed = true }
        case "arm 0": DispatchQueue.main.async { armed = false }
        case "quit": exit(0)
        default: break
        }
    }
    exit(0)
}

emitScale()
app.run()
