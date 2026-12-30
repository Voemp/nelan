import Foundation

// Runs without a provisioning profile or a VPN. Use only a temporary directory.
@main
enum ProtocolChecks {
    private static func rejected(_ test: () throws -> Void) {
        do {
            try test()
            fatalError("invalid input was accepted")
        } catch {}
    }

    static func main() throws {
        let stopped = NelanPhase.stopped.result()
        precondition(stopped["running"] as? Bool == false && stopped["revision"] as? String == "")
        for key in ["groups", "rules", "connections"] {
            precondition((stopped[key] as? [Any])?.isEmpty == true)
        }
        let preview = NelanPhase.stopped.result(["ok": true, "revision": "candidate", "rules": ["MATCH"]])
        precondition(preview["revision"] as? String == "candidate" && preview["rules"] as? [String] == ["MATCH"])

        let yaml = "# e\u{301}\r\nmode: rule\r\n"
        let revision = "db404a1f3d89f16602fe56395a11db4084a9812d8cf431195e2073c7557a42b6"
        var input: NelanJSON = [
            "op": "start", "yaml": yaml, "revision": revision, "fd": 123,
            "home": "untrusted", "mode": "untrusted", "selectionID": "untrusted", "extra": 123
        ]
        func command() throws -> NelanCommand {
            try NelanCommand(JSONSerialization.data(withJSONObject: input))
        }
        let start = try command()
        precondition(Set(start.arguments.keys) == ["op", "yaml", "revision"])
        input["yaml"] = yaml.precomposedStringWithCanonicalMapping
        rejected { _ = try command() }
        input["yaml"] = yaml.replacingOccurrences(of: "\r\n", with: "\n")
        rejected { _ = try command() }
        input["op"] = "review"
        input["yaml"] = String(repeating: "中", count: 700_000)
        rejected { _ = try command() }
        input["yaml"] = yaml
        input["op"] = "reload"
        rejected { _ = try command() }
        input["base"] = revision
        let reload = try command()
        precondition(reload.base == revision)
        input["op"] = "unknown"
        rejected { _ = try command() }
        input["op"] = "select"
        rejected { _ = try command() }
        input = ["op": "select", "group": "策略", "node": "节点"]
        let legacy = try command()
        precondition(legacy.arguments["node"] as? String == "节点")
        precondition(legacy.base == nil && legacy.arguments["selectionID"] == nil)
        for (key, value) in [("base", revision), ("selectionID", "current")] {
            input[key] = value
            let single = try command()
            precondition(single.arguments[key] as? String == value)
            for invalid in ["", 1, false, NSNull(), ["value"], ["id": "value"]] as [Any] {
                input[key] = invalid
                rejected { _ = try command() }
            }
            input[key] = nil
        }
        input["base"] = revision
        input["selectionID"] = "current"
        let select = try command()

        let files = FileManager.default
        let path = files.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try files.createDirectory(at: path, withIntermediateDirectories: false)
        defer { try? files.removeItem(at: path) }
        let host = NelanExchange(directory: path)
        let receipt = try host.receipt()
        let provider = try NelanExchange(directory: path, receipt: receipt)
        func onlyFile() throws -> URL {
            let entries = try files.contentsOfDirectory(at: path, includingPropertiesForKeys: nil)
            precondition(entries.count == 1)
            return entries[0]
        }

        try host.write(start.arguments, to: .request)
        let encrypted = try Data(contentsOf: onlyFile())
        for bytes in [receipt, encrypted] {
            precondition(bytes.range(of: Data("mode: rule".utf8)) == nil)
            precondition(bytes.range(of: Data(revision.utf8)) == nil)
        }
        let decoded = try NelanCommand(provider.take(.request))
        precondition(decoded.revision == revision)
        rejected { _ = try provider.take(.request) }
        try host.write(select.arguments, to: .request)
        let forwarded = try NelanCommand(provider.take(.request))
        precondition(forwarded.base == revision && forwarded.arguments["selectionID"] as? String == "current")
        try provider.write(["ok": true, "revision": revision, "selectionID": "next", "uploadTotal": 9007199254740993], to: .response)
        let reply = try NelanPhase.running.result(host.response())
        precondition(reply["selectionID"] as? String == "next")
        precondition(reply["uploadTotal"] as? Int == 9007199254740993)
        rejected { _ = try host.response() }

        try host.write(start.arguments, to: .request)
        let file = try onlyFile()
        var damaged = try Data(contentsOf: file)
        damaged[damaged.endIndex - 1] ^= 1
        try damaged.write(to: file)
        rejected { _ = try provider.take(.request) }
        try host.write(start.arguments, to: .request)
        try files.moveItem(at: file, to: file.deletingPathExtension().appendingPathExtension("out"))
        rejected { _ = try host.response() }
        var ticket = try JSONSerialization.jsonObject(with: receipt) as! NelanJSON
        ticket["expiry"] = 0
        rejected { _ = try NelanExchange(directory: path, receipt: JSONSerialization.data(withJSONObject: ticket)) }
        rejected { _ = try NelanExchange(directory: path, receipt: Data(repeating: 0, count: 513)) }
        try host.write(start.arguments, to: .request)
        host.discard()
        let entries = try files.contentsOfDirectory(atPath: path.path)
        precondition(entries.isEmpty)
        print("VPN request and protected handoff checks passed")
    }
}
