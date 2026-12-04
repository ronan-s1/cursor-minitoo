import AppKit
import Darwin
import Foundation

struct DisplaySnapshot: Decodable {
    let mode: String
    let active_agents: Int?
    let sessions: Int?
    let workspace: String?
    let detail: String?
    let meeting_start: String?
    let connected: Bool?
    let dry_run: Bool?
}

struct DaemonResponse: Decodable {
    let ok: Bool
    let error: String?
    let snapshot: DisplaySnapshot?
}

func defaultSocketPath() -> String {
    if let env = ProcessInfo.processInfo.environment["MINITOO_SOCKET"], !env.isEmpty {
        return (env as NSString).expandingTildeInPath
    }
    let home = FileManager.default.homeDirectoryForCurrentUser.path
    return "\(home)/.minitoo/sock"
}

func parseSocketPath() -> String {
    let args = CommandLine.arguments
    var i = 1
    while i < args.count {
        if args[i] == "--socket", i + 1 < args.count {
            return (args[i + 1] as NSString).expandingTildeInPath
        }
        i += 1
    }
    return defaultSocketPath()
}

func sendUnixRequest(socketPath: String, payload: String) -> DaemonResponse? {
    let fd = socket(AF_UNIX, SOCK_STREAM, 0)
    if fd < 0 { return nil }
    defer { close(fd) }

    var tv = timeval(tv_sec: 1, tv_usec: 0)
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
    setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let pathBytes = Array(socketPath.utf8CString)
    let maxLen = MemoryLayout.size(ofValue: addr.sun_path)
    guard pathBytes.count <= maxLen else { return nil }
    withUnsafeMutableBytes(of: &addr.sun_path) { rawBuf in
        for (idx, byte) in pathBytes.enumerated() {
            rawBuf[idx] = UInt8(bitPattern: byte)
        }
    }

    let connectRes = withUnsafePointer(to: &addr) { ptr in
        ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
            connect(fd, sockPtr, socklen_t(MemoryLayout<sockaddr_un>.size))
        }
    }
    if connectRes != 0 { return nil }

    let line = payload + "\n"
    let sent = line.withCString { cstr in
        write(fd, cstr, strlen(cstr))
    }
    if sent <= 0 { return nil }

    var buffer = Data()
    var chunk = [UInt8](repeating: 0, count: 4096)
    while true {
        let n = read(fd, &chunk, chunk.count)
        if n <= 0 { break }
        buffer.append(contentsOf: chunk[0 ..< n])
        if buffer.contains(0x0A) { break }
    }
    guard !buffer.isEmpty else { return nil }
    return try? JSONDecoder().decode(DaemonResponse.self, from: buffer)
}

// Animated 12x8 Clawd pixel-art mascot matching internal/render/clawd.go.
final class ClawdMascotView: NSView {
    private static let bodyColor = NSColor(calibratedRed: 218.0/255.0, green: 119.0/255.0, blue: 86.0/255.0, alpha: 1.0)
    private static let eyeColor = NSColor(calibratedRed: 12.0/255.0, green: 12.0/255.0, blue: 14.0/255.0, alpha: 1.0)

    private static let baseSprite: [String] = [
        "..OOOOOOOO..",
        "..OEOOOOEO..",
        "OOOOOOOOOOOO",
        "OOOOOOOOOOOO",
        "..OOOOOOOO..",
        "..OOOOOOOO..",
        "..O.O..O.O..",
        "..O.O..O.O..",
    ]

    private static let raisedSprite: [String] = [
        "..OOOOOOOO..",
        "OOOEOOOOEOOO",
        "OOOOOOOOOOOO",
        "..OOOOOOOO..",
        "..OOOOOOOO..",
        "..OOOOOOOO..",
        "..O.O..O.O..",
        "..O.O..O.O..",
    ]

    private var frameIndex = 0
    private var animTimer: Timer?

    func startAnimating() {
        guard animTimer == nil else { return }
        animTimer = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in
            guard let self else { return }
            self.frameIndex = (self.frameIndex + 1) % 4
            self.needsDisplay = true
        }
    }

    func stopAnimating() {
        animTimer?.invalidate()
        animTimer = nil
    }

    override func draw(_ dirtyRect: NSRect) {
        super.draw(dirtyRect)
        let sprite = (frameIndex % 2 == 1) ? Self.raisedSprite : Self.baseSprite
        let scale: CGFloat = 4.0 // 12*4 = 48w, 8*4 = 32h
        let spriteW = 12 * scale
        let spriteH = 8 * scale
        let bobY: CGFloat = (frameIndex % 2 == 1) ? 3.0 : 0.0
        let originX = floor((bounds.width - spriteW) / 2.0)
        let originY = floor((bounds.height - spriteH) / 2.0) + bobY

        for (rowIdx, row) in sprite.enumerated() {
            let flippedRow = sprite.count - 1 - rowIdx
            for (colIdx, ch) in row.enumerated() {
                switch ch {
                case "O":
                    Self.bodyColor.setFill()
                case "E":
                    Self.eyeColor.setFill()
                default:
                    continue
                }
                let rect = NSRect(
                    x: originX + CGFloat(colIdx) * scale,
                    y: originY + CGFloat(flippedRow) * scale,
                    width: scale,
                    height: scale
                )
                rect.fill()
            }
        }
    }
}

// Floating non-activating HUD card styled like the MiniToo MEETING screen with animated Clawd.
final class MeetingPopupHUD {
    private let panel: NSPanel
    private let clawdView: ClawdMascotView
    private let headerRightLabel: NSTextField
    private let titleLabel: NSTextField
    private let subtitleLabel: NSTextField
    private let onAck: () -> Void

    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    private static let isoPlain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    private static let timeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "h:mma"
        return f
    }()

    init(onAck: @escaping () -> Void) {
        self.onAck = onAck

        let accent = NSColor(calibratedRed: 186.0/255.0, green: 118.0/255.0, blue: 255.0/255.0, alpha: 1.0)
        let bright = NSColor(calibratedRed: 242.0/255.0, green: 232.0/255.0, blue: 255.0/255.0, alpha: 1.0)
        let dim = NSColor(calibratedRed: 58.0/255.0, green: 30.0/255.0, blue: 92.0/255.0, alpha: 1.0)
        let bg = NSColor(calibratedRed: 14.0/255.0, green: 10.0/255.0, blue: 22.0/255.0, alpha: 0.96)

        let width: CGFloat = 344
        let height: CGFloat = 92
        panel = NSPanel(
            contentRect: NSRect(x: 0, y: 0, width: width, height: height),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        panel.isFloatingPanel = true
        panel.level = .statusBar
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary]
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.hidesOnDeactivate = false

        let container = NSView(frame: NSRect(x: 0, y: 0, width: width, height: height))
        container.wantsLayer = true
        container.layer?.backgroundColor = bg.cgColor
        container.layer?.cornerRadius = 12
        container.layer?.masksToBounds = true
        container.layer?.borderWidth = 2.0
        container.layer?.borderColor = accent.cgColor

        // Subtle inner dim header divider matching the MiniToo screen layout.
        let headerBar = NSView(frame: NSRect(x: 12, y: height - 24, width: width - 24, height: 1))
        headerBar.wantsLayer = true
        headerBar.layer?.backgroundColor = dim.cgColor
        container.addSubview(headerBar)

        let headerLeft = NSTextField(labelWithString: "CALENDAR")
        headerLeft.frame = NSRect(x: 12, y: height - 21, width: 120, height: 15)
        headerLeft.font = NSFont.monospacedSystemFont(ofSize: 10, weight: .bold)
        headerLeft.textColor = bright
        container.addSubview(headerLeft)

        headerRightLabel = NSTextField(labelWithString: "SOON")
        headerRightLabel.frame = NSRect(x: width - 102, y: height - 21, width: 90, height: 15)
        headerRightLabel.alignment = .right
        headerRightLabel.font = NSFont.monospacedSystemFont(ofSize: 10, weight: .bold)
        headerRightLabel.textColor = accent
        container.addSubview(headerRightLabel)

        clawdView = ClawdMascotView(frame: NSRect(x: 10, y: 12, width: 58, height: 48))
        container.addSubview(clawdView)

        titleLabel = NSTextField(labelWithString: "MEETING")
        titleLabel.frame = NSRect(x: 72, y: 36, width: 184, height: 20)
        titleLabel.font = NSFont.monospacedSystemFont(ofSize: 13, weight: .bold)
        titleLabel.textColor = bright
        titleLabel.lineBreakMode = .byTruncatingTail
        container.addSubview(titleLabel)

        subtitleLabel = NSTextField(labelWithString: "JOIN CALL")
        subtitleLabel.frame = NSRect(x: 72, y: 16, width: 184, height: 16)
        subtitleLabel.font = NSFont.monospacedSystemFont(ofSize: 11, weight: .medium)
        subtitleLabel.textColor = accent
        subtitleLabel.lineBreakMode = .byTruncatingTail
        container.addSubview(subtitleLabel)

        let ackBtn = NSButton(title: "ACK", target: nil, action: nil)
        ackBtn.frame = NSRect(x: width - 78, y: 18, width: 64, height: 34)
        ackBtn.wantsLayer = true
        ackBtn.isBordered = false
        ackBtn.layer?.backgroundColor = accent.cgColor
        ackBtn.layer?.cornerRadius = 7
        ackBtn.attributedTitle = NSAttributedString(
            string: "ACK",
            attributes: [
                .font: NSFont.monospacedSystemFont(ofSize: 12, weight: .bold),
                .foregroundColor: bg,
            ]
        )
        container.addSubview(ackBtn)

        panel.contentView = container
        ackBtn.target = self
        ackBtn.action = #selector(ackClicked)
    }

    @objc private func ackClicked() {
        onAck()
    }

    private static func badgeText(for meetingStart: String?) -> String {
        guard let raw = meetingStart?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return "SOON"
        }
        if let date = isoFractional.date(from: raw) ?? isoPlain.date(from: raw) {
            return timeFormatter.string(from: date).uppercased()
        }
        return "SOON"
    }

    func show(title: String, calendar: String, meetingStart: String?) {
        let displayTitle = title.isEmpty ? "MEETING" : title.uppercased()
        headerRightLabel.stringValue = Self.badgeText(for: meetingStart)
        titleLabel.stringValue = displayTitle
        subtitleLabel.stringValue = calendar.isEmpty ? "JOIN CALL" : calendar.uppercased()

        if let screen = NSScreen.main ?? NSScreen.screens.first {
            let visible = screen.visibleFrame
            let x = visible.maxX - panel.frame.width - 16
            let y = visible.maxY - panel.frame.height - 14
            panel.setFrameOrigin(NSPoint(x: x, y: y))
        }
        if !panel.isVisible {
            panel.orderFrontRegardless()
        }
        clawdView.startAnimating()
    }

    func hide() {
        clawdView.stopAnimating()
        if panel.isVisible {
            panel.orderOut(nil)
        }
    }
}

final class MiniTooMenuBarController: NSObject {
    private let socketPath: String
    private let statusItem: NSStatusItem
    private let menu = NSMenu()
    private let ackItem = NSMenuItem(title: "Ack", action: #selector(handleAck), keyEquivalent: "a")
    private let statusLineItem = NSMenuItem(title: "Connecting…", action: nil, keyEquivalent: "")
    private let idleItem = NSMenuItem(title: "Set Idle", action: #selector(handleIdle), keyEquivalent: "")
    private let quitItem = NSMenuItem(title: "Quit MiniToo Menu Bar", action: #selector(handleQuit), keyEquivalent: "q")
    private var hud: MeetingPopupHUD!

    private let ioQueue = DispatchQueue(label: "com.ronans1.minitoo.menubar.io")
    private var timer: Timer?
    private var currentSnap: DisplaySnapshot?

    init(socketPath: String) {
        self.socketPath = socketPath
        self.statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        super.init()

        self.hud = MeetingPopupHUD { [weak self] in
            self?.handleAck()
        }

        ackItem.target = self
        idleItem.target = self
        quitItem.target = self
        statusLineItem.isEnabled = false

        menu.autoenablesItems = false
        menu.addItem(ackItem)
        menu.addItem(statusLineItem)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(idleItem)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(quitItem)

        if let button = statusItem.button {
            button.action = #selector(handleStatusBarClick)
            button.target = self
            button.sendAction(on: [.leftMouseUp, .rightMouseUp])
        }

        renderUI(snapshot: nil)
        poll()
        timer = Timer.scheduledTimer(withTimeInterval: 1.0, repeats: true) { [weak self] _ in
            self?.poll()
        }
    }

    private func isAckable(_ mode: String) -> Bool {
        switch mode {
        case "MEETING", "APPROVE", "ERROR", "DONE":
            return true
        default:
            return false
        }
    }

    private func poll() {
        ioQueue.async { [weak self] in
            guard let self else { return }
            let resp = sendUnixRequest(socketPath: self.socketPath, payload: #"{"type":"status"}"#)
            DispatchQueue.main.async {
                self.currentSnap = resp?.ok == true ? resp?.snapshot : nil
                self.renderUI(snapshot: self.currentSnap)
            }
        }
    }

    private func renderUI(snapshot: DisplaySnapshot?) {
        guard let button = statusItem.button else { return }

        guard let snap = snapshot else {
            hud.hide()
            setButton(button, symbol: "display", title: "")
            button.toolTip = "MiniToo daemon offline"
            ackItem.title = "Ack"
            ackItem.isEnabled = false
            statusLineItem.title = "Daemon offline"
            idleItem.isEnabled = false
            return
        }

        idleItem.isEnabled = true
        let mode = snap.mode
        let detail = (snap.detail ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let workspace = (snap.workspace ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let ackable = isAckable(mode)
        ackItem.isEnabled = ackable

        let deviceActive = (snap.connected == true) || (snap.dry_run == true)
        if mode == "MEETING" && deviceActive {
            hud.show(title: detail, calendar: workspace, meetingStart: snap.meeting_start)
        } else {
            hud.hide()
        }

        switch mode {
        case "MEETING":
            let short = detail.isEmpty ? "Meeting" : String(detail.prefix(18))
            setButton(button, symbol: "calendar.badge.exclamationmark", title: " Ack")
            button.toolTip = "Click to Ack meeting alert: \(short) (Right-click for menu)"
            ackItem.title = "✓ Ack Meeting: \(short)"
            statusLineItem.title = workspace.isEmpty ? "MEETING — \(short)" : "MEETING (\(workspace)) — \(short)"

        case "APPROVE":
            let short = detail.isEmpty ? "Approval" : String(detail.prefix(18))
            setButton(button, symbol: "exclamationmark.bubble.fill", title: " Approve?")
            button.toolTip = "Click to Ack approval alert: \(short) (Right-click for menu)"
            ackItem.title = "✓ Ack Approval: \(short)"
            statusLineItem.title = "APPROVE? — \(short)"

        case "ERROR":
            let short = detail.isEmpty ? "Error" : String(detail.prefix(18))
            setButton(button, symbol: "exclamationmark.triangle.fill", title: " Err")
            button.toolTip = "Click to Ack error: \(short) (Right-click for menu)"
            ackItem.title = "✓ Ack Error"
            statusLineItem.title = workspace.isEmpty ? "ERROR — \(short)" : "ERROR (\(workspace)) — \(short)"

        case "DONE":
            setButton(button, symbol: "checkmark.circle.fill", title: " Done")
            button.toolTip = "Click to Ack DONE (Right-click for menu)"
            ackItem.title = "✓ Ack Done"
            statusLineItem.title = workspace.isEmpty ? "DONE" : "DONE — \(workspace)"

        case "WORKING":
            let agents = max(1, snap.active_agents ?? 1)
            setButton(button, symbol: "bolt.fill", title: agents > 1 ? " \(agents)" : "")
            button.toolTip = "Cursor working (\(agents) active)"
            ackItem.title = "Ack"
            statusLineItem.title = workspace.isEmpty ? "WORKING (\(agents) active)" : "WORKING (\(agents)) — \(workspace)"

        default:
            setButton(button, symbol: "display", title: "")
            button.toolTip = "MiniToo: Idle"
            ackItem.title = "Ack"
            statusLineItem.title = "IDLE"
        }
    }

    private func setButton(_ button: NSStatusBarButton, symbol: String, title: String) {
        if let img = NSImage(systemSymbolName: symbol, accessibilityDescription: "MiniToo") {
            img.isTemplate = true
            button.image = img
            button.imagePosition = title.isEmpty ? .imageOnly : .imageLeading
        }
        button.title = title
    }

    @objc private func handleStatusBarClick() {
        let event = NSApp.currentEvent
        let isRightClick = event?.type == .rightMouseUp || (event?.modifierFlags.contains(.control) == true)
        if !isRightClick, let snap = currentSnap, isAckable(snap.mode) {
            handleAck()
            return
        }
        statusItem.menu = menu
        statusItem.button?.performClick(nil)
        statusItem.menu = nil
    }

    @objc private func handleAck() {
        hud.hide()
        ioQueue.async { [weak self] in
            guard let self else { return }
            let resp = sendUnixRequest(socketPath: self.socketPath, payload: #"{"type":"ack"}"#)
            DispatchQueue.main.async {
                if resp?.ok == true {
                    self.currentSnap = resp?.snapshot
                    self.renderUI(snapshot: self.currentSnap)
                }
            }
        }
    }

    @objc private func handleIdle() {
        hud.hide()
        ioQueue.async { [weak self] in
            guard let self else { return }
            let resp = sendUnixRequest(socketPath: self.socketPath, payload: #"{"type":"send","mode":"IDLE"}"#)
            DispatchQueue.main.async {
                if resp?.ok == true {
                    self.currentSnap = resp?.snapshot
                    self.renderUI(snapshot: self.currentSnap)
                }
            }
        }
    }

    @objc private func handleQuit() {
        NSApp.terminate(nil)
    }
}

func acquireSingleInstanceLock() -> Int32 {
    let home = FileManager.default.homeDirectoryForCurrentUser.path
    let dir = "\(home)/.minitoo"
    try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
    let lockPath = "\(dir)/menubar.lock"
    let fd = open(lockPath, O_CREAT | O_RDWR, 0o600)
    if fd < 0 { return -1 }
    if flock(fd, LOCK_EX | LOCK_NB) != 0 {
        let err = errno
        close(fd)
        if err == EWOULDBLOCK {
            fputs("minitoo-menubar: another instance is already running\n", stderr)
            exit(0)
        }
        return -1
    }
    _ = ftruncate(fd, 0)
    let pidStr = "\(getpid())\n"
    pidStr.withCString { cstr in
        _ = write(fd, cstr, strlen(cstr))
    }
    return fd
}

let instanceLockFD = acquireSingleInstanceLock()
let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let controller = MiniTooMenuBarController(socketPath: parseSocketPath())
withExtendedLifetime((instanceLockFD, controller)) {
    app.run()
}
