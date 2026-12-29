import Foundation

// Confined to PacketTunnelProvider's control queue. Packet I/O has separate
// entry points, so a blocking read never prevents configuration or teardown.
final class NelanCore {
    private(set) var revision: String?
    static let lost = NelanProblem("core_lost", "无法确认内核运行版本，已中止隧道。")

    private func invoke(_ arguments: NelanJSON) throws -> NelanJSON {
        var input = try JSONSerialization.data(withJSONObject: arguments)
        input.append(0)
        let reply = input.withUnsafeBytes { bytes in
            NelanCall(bytes.bindMemory(to: CChar.self).baseAddress)
        }
        guard let reply else { throw Self.lost }
        defer { NelanFree(reply) }
        let data = Data(bytes: reply, count: strlen(reply))
        guard let result = try? JSONSerialization.jsonObject(with: data) as? NelanJSON,
              result["ok"] is Bool else { throw Self.lost }
        return result
    }

    func start(_ command: NelanCommand, home: URL) throws -> NelanJSON {
        guard command.op == .start, revision == nil else { throw NelanProblem.invalid }
        var request = command.arguments
        request["mode"] = "packet"
        request["home"] = home.path
        let result = try invoke(request)
        guard result["ok"] as? Bool == true else { return result }
        guard result["running"] as? Bool == true, result["revision"] as? String == command.revision else {
            throw Self.lost
        }
        revision = command.revision
        return result
    }

    func message(_ command: NelanCommand) throws -> NelanJSON {
        switch command.op {
        case .review:
            guard let preview = try? invoke(command.arguments) else { throw NelanProblem.unavailable }
            return preview
        case .select, .snapshot, .reload:
            break
        case .start, .stop, .revoke:
            // Only the OS can change the tunnel lifecycle.
            throw NelanProblem.invalid
        }
        guard let current = revision else { throw NelanProblem.interrupted }
        if let base = command.base, base != current {
            var error = NelanProblem("stale_base", "正在运行的版本已变化，请刷新后重新预览。").json
            error["revision"] = current
            error["running"] = true
            return error
        }

        // The core reload is transactional. Only advance on a confirmed commit.
        // A failed reload must still report the previous, running revision.
        let result = try invoke(command.arguments)
        let committed = command.op == .reload && result["ok"] as? Bool == true
        let expected = committed ? command.revision : current
        guard result["running"] as? Bool == true, result["revision"] as? String == expected else {
            throw Self.lost
        }
        revision = expected
        return result
    }

    func stop() {
        _ = try? invoke(["op": "stop"])
        revision = nil
    }
}
