import AppKit
import SwiftUI


struct RotaBarApp: App {
    @StateObject private var store = Store()
    @AppStorage("theme") private var theme = "light"

    var body: some Scene {
        MenuBarExtra {
            PopoverView()
                .environmentObject(store)
                .onAppear { Theme.apply(theme) }
                .onChange(of: theme) { _, t in Theme.apply(t) }
        } label: {
            Image(nsImage: store.icon)
        }
        .menuBarExtraStyle(.window)
    }

}

/// The menu bar window ignores SwiftUI's preferred colour scheme, so the theme
/// is set on the app's appearance instead: light, dark, or nil to follow macOS.
enum Theme {
    static func apply(_ theme: String) {
        switch theme {
        case "dark": NSApp.appearance = NSAppearance(named: .darkAqua)
        case "system": NSApp.appearance = nil
        default: NSApp.appearance = NSAppearance(named: .aqua)
        }
    }
}

@MainActor
final class Store: ObservableObject {
    @Published var snap: Snapshot?
    @Published var down = false
    @Published var message: String?
    @Published var icon: NSImage = BarIcon.make(cpu: 0, ram: 0, gpu: 0, warn: false)

    private var timer: Timer?

    init() {
        Task { @MainActor in Theme.apply(UserDefaults.standard.string(forKey: "theme") ?? "light") }
        Task { await refresh() }
        timer = Timer.scheduledTimer(withTimeInterval: 10, repeats: true) { [weak self] _ in
            Task { await self?.refresh() }
        }
    }

    func refresh() async {
        do {
            let s = try await API.state()
            snap = s
            down = false
            let m = s.machine
            let cpu = m.cores > 0 ? m.cpuUsed / Double(m.cores) : 0
            let ram = m.ramGB > 0 ? m.ramUsedGB / m.ramGB : 0
            let warn = !(s.affected ?? []).isEmpty || (s.plan.limits ?? []).contains { !($0.atRisk ?? []).isEmpty }
            icon = BarIcon.make(cpu: cpu, ram: ram, gpu: m.gpuPct / 100, warn: warn)
        } catch {
            down = true
            icon = BarIcon.make(cpu: 0, ram: 0, gpu: 0, warn: false, off: true)
        }
    }

    func blockNextHour() async {
        do {
            try await API.blockNext(minutes: 60)
            message = "Blocked the next hour. Jobs will wait or wrap up."
        } catch {
            message = "Couldn't block time. Is Rota running?"
        }
        await refresh()
    }

    func open(_ path: String = "") {
        NSWorkspace.shared.open(URL(string: API.base.absoluteString + "/" + path)!)
    }
}

/// The menu bar icon: three small bars for CPU, memory and GPU.
enum BarIcon {
    static func make(cpu: Double, ram: Double, gpu: Double, warn: Bool, off: Bool = false) -> NSImage {
        let size = NSSize(width: 18, height: 16)
        let img = NSImage(size: size, flipped: false) { _ in
            let values = [cpu, ram, gpu].map { min(max($0, 0), 1) }
            for (i, v) in values.enumerated() {
                let x = 2.0 + Double(i) * 5.5
                let track = NSBezierPath(roundedRect: NSRect(x: x, y: 2, width: 3.5, height: 12), xRadius: 1, yRadius: 1)
                NSColor.black.withAlphaComponent(0.25).setFill()
                track.fill()
                if !off {
                    let h = max(1.5, 12 * v)
                    NSColor.black.setFill()
                    NSBezierPath(roundedRect: NSRect(x: x, y: 2, width: 3.5, height: h), xRadius: 1, yRadius: 1).fill()
                }
            }
            if warn {
                NSColor.black.setFill()
                NSBezierPath(ovalIn: NSRect(x: 14.5, y: 11.5, width: 3.5, height: 3.5)).fill()
            }
            return true
        }
        img.isTemplate = true
        img.accessibilityDescription = off ? "Rota is not running" : "Rota machine load"
        return img
    }
}
