// Trackpad helper for the terminal browser viewer.
//
// stdin  (control): "arm 1" | "arm 0" | "quit"; EOF exits.
// stdout (events):  "s <deltaY> <deltaX> <precise:0|1> <phase> <momentum> <x> <y>"
//                   "z <magnification> <x> <y>"
//                   "scale <backingScaleFactor>"
// x/y are the cursor position in global display points (origin top-left).
// Scroll and zoom lines are only written while armed.

import AppKit

signal(SIGPIPE, SIG_IGN)

let app = NSApplication.shared
app.setActivationPolicy(.prohibited)

// Only read and written on the main thread.
var armed = false

func emit(_ line: String) {
    let bytes = Array((line + "\n").utf8)
    var offset = 0
    while offset < bytes.count {
        let written = bytes[offset...].withUnsafeBytes { write(STDOUT_FILENO, $0.baseAddress, $0.count) }
        if written < 0 {
            if errno == EINTR { continue }
            exit(0)  // the parent closed the pipe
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

let monitor = NSEvent.addGlobalMonitorForEvents(matching: [.scrollWheel, .magnify]) { event in
    guard armed else { return }
    let point = cursorPoint()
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
    exit(0)  // stdin EOF: the parent is gone
}

emitScale()
app.run()
