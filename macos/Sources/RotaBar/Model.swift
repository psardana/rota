import Foundation

// The parts of the daemon's /api/state answer the menu bar shows.

struct Snapshot: Decodable {
    let now: Date
    let machine: Machine
    let jobs: [Job]
    let plan: Plan
    let unread: Int
    let affected: [Affected]?
    let events: [Event]?
}

struct Event: Decodable {
    let at: Date
    let kind: String
    let text: String
}

struct Enforcement: Decodable {
    let backend: String?
    let taskId: Int64?
    let frozen: Bool?
    let resumePending: Bool?
}

struct Machine: Decodable {
    let cores: Int
    let ramGB: Double
    let cpuUsed: Double
    let ramUsedGB: Double
    let gpuPct: Double
}

struct Job: Decodable, Identifiable {
    let id: Int64
    let name: String
    let tool: String
    let cpu: Double
    let ramGB: Double
    let gpu: Double
    let state: String
    let startedAt: Date?
    let kind: String?
    let enforce: Enforcement?

    /// Rota really controls it: an enforced command, not an agent session.
    var enforced: Bool { enforce?.backend?.isEmpty == false && kind != "session" }
    /// Stopped by Rota and waiting to come back.
    var heldByRota: Bool { state == "paused" && (enforce?.frozen == true || enforce?.resumePending == true) }
}

struct Plan: Decodable {
    let decisions: [String: Decision]
    let runs: [Run]?
    let blocks: [Interval]?
    let limits: [Limit]?
    let capacity: Capacity
}

struct Decision: Decodable {
    let verdict: String
    let until: Date?
    let reason: String
    let atRisk: String?
}

struct Run: Decodable {
    let jobId: Int64
    let start: Date
    let end: Date
    let running: Bool
    let atRisk: Bool
}

struct Interval: Decodable {
    let label: String
    let start: Date
    let end: Date
}

struct Limit: Decodable {
    let tool: String
    let pct: Double
    let projected: Double
    let atRisk: [Int64]?
}

struct Capacity: Decodable {
    let cpu: Double
    let ramGB: Double
    let gpu: Double
}

struct Affected: Decodable {
    let jobId: Int64
    let name: String
    let verdict: String
    let until: Date
    let reason: String
}

extension Date {
    /// Go writes the zero time as year 1; treat that as no date.
    var isSet: Bool { timeIntervalSince1970 > 0 }
}

enum API {
    static var base: URL {
        if let s = ProcessInfo.processInfo.environment["ROTA_URL"], let u = URL(string: s) { return u }
        return URL(string: "http://127.0.0.1:7420")!
    }

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        let withFraction = ISO8601DateFormatter()
        withFraction.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        d.dateDecodingStrategy = .custom { dec in
            let s = try dec.singleValueContainer().decode(String.self)
            if let t = withFraction.date(from: s) ?? plain.date(from: s) { return t }
            return Date(timeIntervalSince1970: 0)
        }
        return d
    }()

    static func state() async throws -> Snapshot {
        var req = URLRequest(url: base.appendingPathComponent("api/state"))
        req.timeoutInterval = 5
        let (data, resp) = try await URLSession.shared.data(for: req)
        guard (resp as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
        return try decoder.decode(Snapshot.self, from: data)
    }

    static func blockNext(minutes: Int) async throws {
        let now = Date()
        let f = ISO8601DateFormatter()
        let body: [String: Any] = [
            "start": f.string(from: now),
            "end": f.string(from: now.addingTimeInterval(Double(minutes) * 60)),
            "label": "From the menu bar",
            "weekly": false,
        ]
        var req = URLRequest(url: base.appendingPathComponent("api/blocks"))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.setValue("1", forHTTPHeaderField: "X-Rota")
        req.httpBody = try JSONSerialization.data(withJSONObject: body)
        let (_, resp) = try await URLSession.shared.data(for: req)
        guard let code = (resp as? HTTPURLResponse)?.statusCode, code < 300 else { throw URLError(.badServerResponse) }
    }
}
