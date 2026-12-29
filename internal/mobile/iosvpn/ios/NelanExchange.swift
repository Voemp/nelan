import CryptoKit
import Foundation

// App Group storage contains only a coarse lifecycle marker and single-use
// encrypted messages. The ticket (including its independent random key) travels
// via NetworkExtension IPC, never through preferences or the shared directory.
struct NelanGroup {
    static let providerSuffix = ".PacketTunnel"
    let directory: URL

    init(hostID: String) throws {
        let files = FileManager.default
        guard let root = files.containerURL(forSecurityApplicationGroupIdentifier: "group." + hostID) else {
            throw NelanProblem.transfer
        }
        directory = root.appendingPathComponent("Library/Caches/NelanVPN", isDirectory: true)
        try files.createDirectory(at: directory, withIntermediateDirectories: true,
                                  attributes: [.posixPermissions: 0o700])
    }

    var phase: NelanPhase? {
        get {
            guard let data = try? Data(contentsOf: directory.appendingPathComponent("phase")) else { return nil }
            return NelanPhase(rawValue: String(decoding: data, as: UTF8.self))
        }
        nonmutating set {
            guard let phase = newValue else { return }
            try? Data(phase.rawValue.utf8).write(to: directory.appendingPathComponent("phase"), options: .atomic)
        }
    }

    // Also clean up if either process was killed mid-operation.
    func removeExpired() {
        let files = FileManager.default
        guard let names = try? files.contentsOfDirectory(atPath: directory.path) else { return }
        let now = Int(Date().timeIntervalSince1970)
        for name in names {
            let parts = name.split(separator: ".")
            if parts.count == 3, let expiry = Int(parts[0]), expiry < now,
               UUID(uuidString: String(parts[1])) != nil, parts[2] == "in" || parts[2] == "out" {
                try? files.removeItem(at: directory.appendingPathComponent(name))
            }
        }
    }
}

struct NelanExchange {
    private struct Ticket: Codable {
        let id: UUID
        let key: Data
        let expiry: Int
    }

    enum Side: String { case request = "in", response = "out" }
    private let directory: URL
    private let ticket: Ticket

    init(directory: URL) {
        self.directory = directory
        let key = SymmetricKey(size: .bits256)
        ticket = Ticket(id: UUID(), key: key.withUnsafeBytes { Data($0) },
                        expiry: Int(Date().timeIntervalSince1970) + 90)
    }

    init(directory: URL, receipt: Data) throws {
        self.directory = directory
        let now = Int(Date().timeIntervalSince1970)
        guard receipt.count <= 512, let decoded = try? JSONDecoder().decode(Ticket.self, from: receipt),
              decoded.key.count == 32, decoded.expiry > now, decoded.expiry <= now + 90 else {
            throw NelanProblem.transfer
        }
        ticket = decoded
    }

    func receipt() throws -> Data { try JSONEncoder().encode(ticket) }

    private func file(_ side: Side) -> URL {
        directory.appendingPathComponent("\(ticket.expiry).\(ticket.id.uuidString).\(side.rawValue)")
    }

    func write(_ body: NelanJSON, to side: Side) throws {
        let url = file(side)
        let plaintext = try JSONSerialization.data(withJSONObject: body)
        let box = try AES.GCM.seal(plaintext, using: SymmetricKey(data: ticket.key),
                                  authenticating: Data(url.lastPathComponent.utf8))
        guard let data = box.combined else { throw NelanProblem.transfer }
        try data.write(to: url, options: [.atomic, .completeFileProtection])
    }

    func take(_ side: Side) throws -> Data {
        let url = file(side)
        let data = try Data(contentsOf: url, options: .mappedIfSafe)
        try FileManager.default.removeItem(at: url)
        let box = try AES.GCM.SealedBox(combined: data)
        return try AES.GCM.open(box, using: SymmetricKey(data: ticket.key),
                                authenticating: Data(url.lastPathComponent.utf8))
    }

    func response() throws -> NelanJSON {
        guard let result = try JSONSerialization.jsonObject(with: take(.response)) as? NelanJSON,
              result["ok"] is Bool else { throw NelanProblem.unavailable }
        return result
    }

    func discard() {
        for side in [Side.request, .response] {
            try? FileManager.default.removeItem(at: file(side))
        }
    }
}
