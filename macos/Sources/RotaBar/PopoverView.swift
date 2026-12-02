import SwiftUI

// Colours match the dashboard (direction B): light by default, dark when chosen.
enum Palette {
    static let light: [Color] = ["4F7FE0", "2E9E86", "9B6FD6", "7D8FA8", "8EA06E", "D9718F", "C98A2E", "3F9CC0"].map(Color.init(hex:))
    static let dark: [Color] = ["7FA7F5", "6FC2B0", "C9A6F0", "9DB0C8", "B7C4A0", "E8A3B5", "E3C07A", "7CC4DE"].map(Color.init(hex:))
    static func job(_ id: Int64, _ scheme: ColorScheme) -> Color {
        let p = scheme == .dark ? dark : light
        return p[Int((id - 1) % Int64(p.count))]
    }
    static func warn(_ scheme: ColorScheme) -> Color { scheme == .dark ? Color(hex: "F0C27A") : Color(hex: "A55A0B") }
}

extension Color {
    init(hex: String) {
        let v = UInt64(hex, radix: 16) ?? 0
        self.init(red: Double((v >> 16) & 0xFF) / 255, green: Double((v >> 8) & 0xFF) / 255, blue: Double(v & 0xFF) / 255)
    }
}

struct PopoverView: View {
    @EnvironmentObject var store: Store
    @Environment(\.colorScheme) var scheme
    @AppStorage("theme") private var theme = "light"

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if store.down {
                VStack(alignment: .leading, spacing: 6) {
                    Text("Rota isn't running").font(.headline)
                    Text("Start it with rota service install.").foregroundStyle(.secondary).font(.callout)
                }
            } else if let s = store.snap {
                resources(s)
                Divider()
                notices(s)
                jobs(s)
            } else {
                ProgressView().frame(maxWidth: .infinity)
            }
            if let m = store.message {
                Text(m).font(.callout).foregroundStyle(.secondary)
            }
            HStack(spacing: 8) {
                Button("Block next hour") { Task { await store.blockNextHour() } }
                    .buttonStyle(RotaButton(primary: false))
                    .disabled(store.down)
                Button("Open dashboard") { store.open() }
                    .buttonStyle(RotaButton(primary: true))
            }
            footer
        }
        .padding(16)
        .frame(width: 340)
    }

    // CPU, memory and GPU, split by the running jobs' declared shares.
    private func resources(_ s: Snapshot) -> some View {
        let running = s.jobs.filter { $0.state == "running" }
        let m = s.machine
        return VStack(spacing: 10) {
            row("CPU", value: m.cores > 0 ? "\(Int((m.cpuUsed / Double(m.cores) * 100).rounded()))%" : "–",
                total: Double(max(m.cores, 1)), used: m.cpuUsed, parts: running.map { ($0.id, $0.cpu) })
            row("RAM", value: "\(Int(m.ramUsedGB.rounded())) GB", total: max(m.ramGB, 1), used: m.ramUsedGB,
                parts: running.map { ($0.id, $0.ramGB) })
            row("GPU", value: m.gpuPct < 3 ? "Idle" : "\(Int(m.gpuPct))%", total: 100, used: m.gpuPct,
                parts: running.map { ($0.id, $0.gpu) })
        }
    }

    private func row(_ label: String, value: String, total: Double, used: Double, parts: [(Int64, Double)]) -> some View {
        HStack(spacing: 10) {
            Text(label).foregroundStyle(.secondary).frame(width: 34, alignment: .leading)
            GeometryReader { g in
                let declared = parts.reduce(0) { $0 + $1.1 }
                let other = max(0, used - declared)
                HStack(spacing: 1) {
                    Rectangle().fill(Color.secondary.opacity(0.45)).frame(width: g.size.width * min(other / total, 1))
                    ForEach(parts.filter { $0.1 > 0 }, id: \.0) { p in
                        Rectangle().fill(Palette.job(p.0, scheme)).frame(width: g.size.width * min(p.1 / total, 1))
                    }
                    Spacer(minLength: 0)
                }
                .background(Color.secondary.opacity(0.15))
                .clipShape(RoundedRectangle(cornerRadius: 5))
            }
            .frame(height: 10)
            Text(value).frame(width: 54, alignment: .trailing).monospacedDigit()
        }
        .font(.callout)
    }

    @ViewBuilder
    private func notices(_ s: Snapshot) -> some View {
        let now = s.now
        if let b = (s.plan.blocks ?? []).first(where: { $0.start <= now && $0.end > now }) {
            Text("Your time until \(clock(b.end)). Jobs are waiting.").font(.callout)
        }
        ForEach(s.affected ?? [], id: \.jobId) { a in
            Text("\(a.name): \(a.verdict == "pause" ? "asked to pause" : "wrap up by \(clock(a.until))")")
                .font(.callout).foregroundStyle(Palette.warn(scheme))
        }
        let risks = (s.plan.limits ?? []).filter { !($0.atRisk ?? []).isEmpty }
        ForEach(risks, id: \.tool) { l in
            Text("\(toolName(l.tool)) may run out: about \(Int(l.projected))% with planned jobs.")
                .font(.callout).foregroundStyle(Palette.warn(scheme))
        }
    }

    private func jobs(_ s: Snapshot) -> some View {
        let active = s.jobs.filter { ["running", "waiting", "paused"].contains($0.state) }
        let order: (Job) -> Date = { j in
            if j.state == "running" { return .distantPast }
            if let d = s.plan.decisions[String(j.id)], let u = d.until, u.isSet { return u }
            if s.plan.decisions[String(j.id)]?.verdict == "go" { return s.now }
            return .distantFuture
        }
        let shown = active.filter { !$0.heldByRota }.sorted { order($0) < order($1) }
        let paused = active.filter { $0.heldByRota }
        let list = shown.prefix(6)
        let held = paused.prefix(4)
        let more = shown.count - list.count + paused.count - held.count
        return VStack(alignment: .leading, spacing: 10) {
            if list.isEmpty && held.isEmpty {
                Text("No jobs announced.").foregroundStyle(.secondary).font(.callout)
            }
            ForEach(Array(list)) { j in jobRow(j, s) }
            if !held.isEmpty {
                Text("Paused by Rota").font(.caption.weight(.semibold)).foregroundStyle(.secondary).padding(.top, 2)
                ForEach(Array(held)) { j in jobRow(j, s) }
            }
            if more > 0 {
                Text("\(more) more on the dashboard").font(.caption).foregroundStyle(.secondary)
            }
            backstop(s)
        }
    }

    private func jobRow(_ j: Job, _ s: Snapshot) -> some View {
        HStack(spacing: 10) {
            RoundedRectangle(cornerRadius: 3).fill(Palette.job(j.id, scheme)).frame(width: 10, height: 10)
            Text(j.name).lineLimit(1).truncationMode(.tail)
            Spacer()
            status(j, s)
        }
        .font(.callout)
    }

    // The backstop's latest action, for an hour after it happened.
    @ViewBuilder
    private func backstop(_ s: Snapshot) -> some View {
        if let e = (s.events ?? []).first(where: { $0.kind == "backstop" }), s.now.timeIntervalSince(e.at) < 3600 {
            VStack(alignment: .leading, spacing: 4) {
                Text("Backstop, \(clock(e.at))").font(.caption.weight(.semibold)).foregroundStyle(Palette.warn(scheme))
                Text(e.text).font(.callout).lineLimit(3)
            }
            .padding(.top, 4)
        }
    }

    private func status(_ j: Job, _ s: Snapshot) -> AnyView {
        let d = s.plan.decisions[String(j.id)]
        var text = "Waiting"
        var warn = d?.atRisk != nil
        switch (j.state, d?.verdict) {
        case ("running", "pause"): text = "Pause"; warn = true
        case ("running", "wrapup"): text = "Wrap up \(clock(d!.until!))"; warn = true
        case ("running", _): text = "Running"
        case (_, "go"): text = "Go"
        case (_, "wait"): if let u = d?.until, u.isSet { text = clock(u) }
        default: break
        }
        if warn && j.state != "running" && d?.atRisk != nil { text = "Limit risk" }
        if j.heldByRota {
            if j.enforce?.frozen == true {
                text = "holds \(Int(j.ramGB.rounded())) GB"
            } else if let u = d?.until, u.isSet {
                text = "resumes \(clock(u))"
            } else {
                text = "resumes later"
            }
            return AnyView(Text(text).foregroundStyle(Color.secondary).monospacedDigit())
        }
        if j.enforced && j.state == "running" && !warn {
            return AnyView(Badge(text: "Enforced", scheme: scheme))
        }
        return AnyView(Text(text)
            .foregroundStyle(warn ? Palette.warn(scheme) : (j.state == "running" ? Color.primary : Color.secondary))
            .monospacedDigit())
    }

    private var footer: some View {
        HStack(spacing: 8) {
            if let s = store.snap, s.unread > 0 {
                Button("\(s.unread) new in Activity") { store.open("#activity") }
                    .buttonStyle(.plain)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            HStack(spacing: 2) {
                ForEach(["light", "system", "dark"], id: \.self) { t in
                    Button(t.capitalized) { theme = t }
                        .buttonStyle(.plain)
                        .lineLimit(1)
                        .fixedSize()
                        .font(.caption)
                        .padding(.horizontal, 8).padding(.vertical, 4)
                        .background(theme == t ? Color(nsColor: .controlBackgroundColor) : .clear)
                        .clipShape(RoundedRectangle(cornerRadius: 5))
                        .foregroundStyle(theme == t ? Color.primary : Color.secondary)
                        .accessibilityAddTraits(theme == t ? .isSelected : [])
                }
            }
            .padding(2)
            .background(Color.secondary.opacity(0.15))
            .clipShape(RoundedRectangle(cornerRadius: 7))
            .accessibilityLabel("Theme")
            Button("Quit") { NSApp.terminate(nil) }
                .buttonStyle(.plain)
                .foregroundStyle(.secondary)
                .font(.caption)
        }
        .font(.callout)
    }

    private func clock(_ d: Date) -> String {
        let f = DateFormatter()
        f.dateFormat = Calendar.current.isDateInToday(d) ? "HH:mm" : "EEE HH:mm"
        return f.string(from: d)
    }

    private func toolName(_ t: String) -> String {
        ["claude": "Claude Code", "codex": "Codex", "opencode": "OpenCode", "gemini": "Gemini CLI"][t] ?? t
    }
}

/// The dashboard's "Enforced" tag.
struct Badge: View {
    let text: String
    let scheme: ColorScheme
    var body: some View {
        Text(text)
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 6).padding(.vertical, 1)
            .foregroundStyle(scheme == .dark ? Color(hex: "B4CAFF") : Color(hex: "1E46B4"))
            .background(scheme == .dark ? Color(hex: "2A3756") : Color(hex: "E6EEFC"))
            .clipShape(RoundedRectangle(cornerRadius: 5))
    }
}

/// Buttons drawn in SwiftUI so they match the dashboard in both themes.
struct RotaButton: ButtonStyle {
    let primary: Bool
    @Environment(\.colorScheme) var scheme
    @Environment(\.isEnabled) var enabled

    func makeBody(configuration: Configuration) -> some View {
        let ink = scheme == .dark ? Color(hex: "E7EAF0") : Color(hex: "1B2029")
        let paper = scheme == .dark ? Color(hex: "1C2129") : Color(hex: "F4F5F7")
        return configuration.label
            .font(.callout.weight(primary ? .semibold : .regular))
            .frame(maxWidth: .infinity, minHeight: 34)
            .foregroundStyle(primary ? paper : ink)
            .background(primary ? ink : Color.clear)
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(primary ? Color.clear : Color.secondary.opacity(0.35)))
            .clipShape(RoundedRectangle(cornerRadius: 8))
            .contentShape(Rectangle())
            .opacity(configuration.isPressed ? 0.75 : (enabled ? 1 : 0.5))
    }
}
