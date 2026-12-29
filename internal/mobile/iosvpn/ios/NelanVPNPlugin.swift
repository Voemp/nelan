import Foundation
import NetworkExtension

// MyGo invokes call on the main thread. Chain the asynchronous operations so
// even a suspended authorization prompt cannot race a later start or reload.
final class NelanVPNPlugin: MyGoPlugin {
    private var pending: [String: (op: String, task: Task<Void, Never>)] = [:]
    private var tail: Task<Void, Never>?

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        guard let id = args["id"] as? String else {
            reply(.success(NelanProblem.invalid.json))
            return
        }
        if method == "cancel" {
            pending[id]?.task.cancel()
            reply(.success(nil))
            return
        }
        guard method == "call", let request = args["request"] as? String,
              let op = args["op"] as? String, pending[id] == nil else {
            reply(.success(NelanProblem.invalid.json))
            return
        }
        if op == "stop" || op == "revoke" {
            for job in pending.values where job.op == "start" { job.task.cancel() }
        }
        let previous = tail
        let task = Task { @MainActor in
            await previous?.value
            let response = await NelanVPNControl.execute(request)
            self.pending.removeValue(forKey: id)
            reply(.success(response))
        }
        pending[id] = (op, task)
        tail = task
    }
}

private struct NelanVPNControl {
    let hostID: String
    var providerID: String { hostID + NelanGroup.providerSuffix }
    private static let owner = "nelan.packet.v1"

    static func execute(_ request: String) async -> NelanJSON {
        do {
            try Task.checkCancellation()
            guard let id = Bundle.main.bundleIdentifier else { throw NelanProblem.unavailable }
            let command = try NelanCommand(Data(request.utf8))
            return try await NelanVPNControl(hostID: id).perform(command)
        } catch is CancellationError {
            return NelanProblem.cancelled.json
        } catch let problem as NelanProblem {
            return problem.json
        } catch {
            return NelanProblem.unavailable.json
        }
    }

    private func load() async throws -> NETunnelProviderManager? {
        let all = try await NETunnelProviderManager.loadAllFromPreferences()
        let matching = all.filter {
            ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID
        }
        guard let manager = matching.first else { return nil }
        guard matching.count == 1, let config = manager.protocolConfiguration as? NETunnelProviderProtocol,
              config.providerConfiguration?["owner"] as? String == Self.owner else {
            throw NelanProblem("configuration_conflict", "存在其他隧道配置，请先在系统设置中核对。")
        }
        return manager
    }

    // Only explicit start may create or re-enable our configuration. No YAML,
    // paths, key or session state are placed in the system VPN preferences.
    private func authorize(_ existing: NETunnelProviderManager?) async throws -> NETunnelProviderManager {
        if let existing, existing.isEnabled { return existing }
        let manager = existing ?? NETunnelProviderManager()
        let config = NETunnelProviderProtocol()
        config.providerBundleIdentifier = providerID
        config.providerConfiguration = ["owner": Self.owner]
        config.serverAddress = "nelan"
        manager.protocolConfiguration = config
        manager.localizedDescription = "nelan"
        manager.isOnDemandEnabled = false
        manager.isEnabled = true
        try Task.checkCancellation()
        do {
            try await manager.saveToPreferences()
        } catch {
            throw NelanProblem("permission_cancelled", "未能保存系统 VPN 授权，请检查权限或签名。")
        }
        try Task.checkCancellation()
        try await manager.loadFromPreferences()
        guard manager.isEnabled,
              (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID else {
            throw NelanProblem("revoked", "系统 VPN 授权已失效")
        }
        return manager
    }

    private func perform(_ command: NelanCommand) async throws -> NelanJSON {
        let existing: NETunnelProviderManager?
        do {
            existing = try await load()
        } catch where command.op == .review {
            throw NelanProblem.reviewUnavailable
        }
        try Task.checkCancellation()
        let group = try? NelanGroup(hostID: hostID)
        if command.op != .snapshot { group?.removeExpired() }
        if command.op == .stop || command.op == .revoke {
            return try await disconnect(existing, group: group, revoke: command.op == .revoke)
        }
        if command.op == .start {
            guard let group else { throw NelanProblem.transfer }
            let manager = try await authorize(existing)
            try Task.checkCancellation()
            guard let session = manager.connection as? NETunnelProviderSession else { throw NelanProblem.unavailable }
            guard session.status == .disconnected else {
                throw NelanProblem("already_active", "隧道已启动或正在切换，请先刷新状态。运行中的配置可通过热加载更新。")
            }
            return try await start(command, session: session, group: group)
        }

        let phase = phase(of: existing, previous: group?.phase)
        if command.op == .snapshot && phase != .running { return phase.result() }
        if command.op != .review && phase != .running { return phase.result(NelanProblem.interrupted.json) }
        guard let group, let manager = existing, manager.isEnabled,
              let session = manager.connection as? NETunnelProviderSession else {
            throw command.op == .review ? NelanProblem.reviewUnavailable : NelanProblem.unavailable
        }
        do {
            let response: NelanJSON
            do {
                response = try await message(command, session: session, group: group)
            } catch where command.op == .reload && session.status == .connected && !Task.isCancelled {
                // A broken reply does not say whether the change committed.
                // Query the real owner once, never apply a reload twice.
                let snapshot = try NelanCommand(Data(#"{"op":"snapshot"}"#.utf8))
                let actual = try await message(snapshot, session: session, group: group)
                guard actual["ok"] as? Bool == true, actual["running"] as? Bool == true,
                      let revision = actual["revision"] as? String else { throw NelanProblem.unavailable }
                if revision == command.revision {
                    response = actual
                } else {
                    let reason = revision == command.base ? "未能确认热加载，上一配置仍在运行。" : "运行版本已变化，请刷新后重新预览。"
                    response = actual.merging(NelanProblem("reload_unconfirmed", reason).json) { _, failure in failure }
                }
            }
            let current = self.phase(of: manager, previous: group.phase)
            if command.op != .review {
                guard current == .running else { return current.result(NelanProblem.interrupted.json) }
                guard response["running"] as? Bool == true else {
                    return response["ok"] as? Bool == false ? response : NelanProblem.unavailable.json
                }
            }
            return current.result(response)
        } catch where command.op == .review && phase != .running {
            throw NelanProblem.reviewUnavailable
        }
    }

    private func phase(of manager: NETunnelProviderManager?, previous: NelanPhase?) -> NelanPhase {
        guard let manager else { return previous == nil ? .stopped : .revoked }
        guard manager.isEnabled else { return .revoked }
        switch manager.connection.status {
        case .connected: return .running
        case .connecting, .reasserting: return .starting
        case .disconnecting: return .stopping
        case .disconnected:
            return previous == .running || previous == .interrupted ? .interrupted : .stopped
        case .invalid: return .revoked
        @unknown default: return .interrupted
        }
    }

    private func start(_ command: NelanCommand, session: NETunnelProviderSession, group: NelanGroup) async throws -> NelanJSON {
        let exchange = NelanExchange(directory: group.directory)
        defer { exchange.discard() }
        try exchange.write(command.arguments, to: .request)
        try Task.checkCancellation()
        do {
            try session.startTunnel(options: ["ticket": try exchange.receipt() as NSData])
        } catch {
            throw NelanProblem("start_failed", "系统未能启动隧道，请检查 VPN 授权与扩展签名。")
        }

        // startTunnel returns when connection has been requested, not when the
        // provider has installed settings and the core is accepting packets.
        var confirmed = false
        defer { if !confirmed { session.stopTunnel() } }
        var sawTransition = false
        let clock = ContinuousClock()
        let began = clock.now
        while clock.now < began + .seconds(35) {
            try Task.checkCancellation()
            switch session.status {
            case .connected:
                let response = try exchange.response()
                guard response["ok"] as? Bool == true, response["running"] as? Bool == true,
                      response["revision"] as? String == command.revision else { throw NelanProblem.unavailable }
                try Task.checkCancellation()
                confirmed = true
                return NelanPhase.running.result(response)
            case .invalid:
                throw NelanProblem("revoked", "系统 VPN 授权已失效")
            case .disconnecting:
                sawTransition = true
            case .disconnected:
                if sawTransition || clock.now >= began + .seconds(3) {
                    if let result = try? exchange.response(), result["ok"] as? Bool == false {
                        return NelanPhase.stopped.result(result)
                    }
                    throw NelanProblem.interrupted
                }
            default:
                sawTransition = true
            }
            try await Task.sleep(for: .milliseconds(100))
        }
        throw NelanProblem("start_timeout", "隧道启动超时，已请求系统停止连接。")
    }

    private func message(_ command: NelanCommand, session: NETunnelProviderSession, group: NelanGroup) async throws -> NelanJSON {
        let exchange = NelanExchange(directory: group.directory)
        defer { exchange.discard() }
        try exchange.write(command.arguments, to: .request)
        let receipt = try exchange.receipt()
        try Task.checkCancellation()
        // NetworkExtension may return nil or never reply if iOS ends the provider.
        // Keep both directions small on IPC, including long rules and snapshots.
        let ack = AsyncStream<Bool> { continuation in
            do {
                try session.sendProviderMessage(receipt) { data in
                    continuation.yield(data != nil)
                    continuation.finish()
                }
                DispatchQueue.global().asyncAfter(deadline: .now() + 20) { continuation.finish() }
            } catch {
                continuation.finish()
            }
        }
        for await received in ack {
            if received { return try exchange.response() }
        }
        try Task.checkCancellation()
        // A lost reply must not cause a second application of a successful reload.
        if let response = try? exchange.response() { return response }
        throw NelanProblem.unavailable
    }

    private func disconnect(_ manager: NETunnelProviderManager?, group: NelanGroup?, revoke: Bool) async throws -> NelanJSON {
        guard let manager else { return (revoke ? NelanPhase.revoked : .stopped).result() }
        guard let session = manager.connection as? NETunnelProviderSession else { throw NelanProblem.unavailable }
        if session.status != .disconnected && session.status != .invalid {
            session.stopTunnel()
            let deadline = ContinuousClock.now + .seconds(15)
            while session.status != .disconnected && session.status != .invalid {
                guard ContinuousClock.now < deadline else {
                    return NelanPhase.stopping.result(NelanProblem("stop_timeout", "系统仍在断开隧道，请稍后刷新状态。").json)
                }
                try await Task.sleep(for: .milliseconds(100))
            }
        }
        if revoke {
            try Task.checkCancellation()
            try await manager.removeFromPreferences()
        }
        let phase: NelanPhase = revoke ? .revoked : .stopped
        group?.phase = phase
        return phase.result()
    }
}
