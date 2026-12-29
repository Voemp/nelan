import Foundation
import NetworkExtension

final class PacketTunnelProvider: NEPacketTunnelProvider {
    private let control = DispatchQueue(label: "nelan.tunnel.control", qos: .userInitiated)
    private let core = NelanCore()
    private var group: NelanGroup?
    private var pump: PacketPump?
    private var pending: PendingStart?
    private var generation = UUID()

    private struct PendingStart {
        let exchange: NelanExchange
        let complete: (Error?) -> Void
    }

    private func sharedGroup() throws -> NelanGroup {
        guard let id = Bundle.main.bundleIdentifier, id.hasSuffix(NelanGroup.providerSuffix) else {
            throw NelanProblem.transfer
        }
        return try NelanGroup(hostID: String(id.dropLast(NelanGroup.providerSuffix.count)))
    }

    private static func failure() -> NSError {
        // The system error must never contain a YAML fragment, path or ticket.
        NSError(domain: "nelan.PacketTunnel", code: 1,
                userInfo: [NSLocalizedDescriptionKey: "无法继续运行 nelan 隧道"])
    }

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        let receipt = options?["ticket"] as? Data
        control.async {
            // No automatic restart from a stale profile, On Demand or Settings.
            guard self.pending == nil, self.pump == nil, let receipt,
                  let group = try? self.sharedGroup(),
                  let exchange = try? NelanExchange(directory: group.directory, receipt: receipt) else {
                completionHandler(Self.failure())
                return
            }
            self.group = group
            self.pending = PendingStart(exchange: exchange, complete: completionHandler)
            self.generation = UUID()
            let token = self.generation
            do {
                let command = try NelanCommand(exchange.take(.request))
                let caches = try FileManager.default.url(for: .cachesDirectory, in: .userDomainMask,
                                                        appropriateFor: nil, create: true)
                // Keep the core's working files private to this extension.
                let home = caches.appendingPathComponent("nelan", isDirectory: true)
                let result = try self.core.start(command, home: home)
                guard result["ok"] as? Bool == true else { self.rejectStart(result); return }
                self.setTunnelNetworkSettings(Self.networkSettings()) { error in
                    self.control.async {
                        guard self.generation == token, self.pending != nil else { return }
                        guard error == nil else {
                            self.rejectStart(NelanProblem("settings_failed", "系统拒绝安装 IPv4 隧道配置。").json)
                            return
                        }
                        self.ready(result, token: token)
                    }
                }
                self.control.asyncAfter(deadline: .now() + 15) { [weak self] in
                    guard let self, self.generation == token, self.pending != nil else { return }
                    self.rejectStart(NelanProblem("settings_timeout", "系统安装隧道配置超时。").json)
                }
            } catch {
                self.rejectStart((error as? NelanProblem ?? .transfer).json)
            }
        }
    }

    private static func networkSettings() -> NEPacketTunnelNetworkSettings {
        // The packet endpoint is local. Keep its control-plane address
        // separate from the DNS destination, which must enter packetFlow.
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        let ipv4 = NEIPv4Settings(addresses: ["198.18.0.1"], subnetMasks: ["255.255.255.252"])
        ipv4.includedRoutes = [NEIPv4Route.default()]
        settings.ipv4Settings = ipv4
        settings.mtu = NSNumber(value: PacketPump.mtu)
        let dns = NEDNSSettings(servers: ["198.18.0.2"])
        dns.matchDomains = [""]
        settings.dnsSettings = dns
        return settings
    }

    private func ready(_ result: NelanJSON, token: UUID) {
        guard let pending else { return }
        do {
            try pending.exchange.write(result, to: .response)
        } catch {
            rejectStart(NelanProblem.transfer.json)
            return
        }
        let flow = packetFlow
        let pump = PacketPump(read: { handler in flow.readPackets(completionHandler: handler) },
                              write: { flow.writePackets($0, withProtocols: $1) }) { [weak self] in
            self?.control.async { [weak self] in
                guard let self, self.generation == token else { return }
                self.interrupt()
            }
        }
        self.pump = pump
        self.pending = nil
        group?.phase = .running
        pump.start()
        pending.complete(nil)
    }

    private func rejectStart(_ result: NelanJSON) {
        guard let pending else { return }
        self.pending = nil
        core.stop()
        try? pending.exchange.write(result, to: .response)
        group?.phase = .stopped
        pending.complete(Self.failure())
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        control.async {
            guard let group = try? self.sharedGroup(),
                  let exchange = try? NelanExchange(directory: group.directory, receipt: messageData) else {
                completionHandler?(nil)
                return
            }
            let response: NelanJSON
            do {
                let command = try NelanCommand(exchange.take(.request))
                // A review can launch an authorized, disconnected extension.
                // A message can never start the core or install system routes.
                guard command.op == .review || self.pump != nil else { throw NelanProblem.interrupted }
                response = try self.core.message(command)
            } catch {
                let problem = error as? NelanProblem ?? .transfer
                response = problem.json
                if problem.code == NelanCore.lost.code, self.pump != nil { self.interrupt() }
            }
            do {
                try exchange.write(response, to: .response)
                completionHandler?(Data([1]))
            } catch {
                completionHandler?(nil)
            }
        }
    }

    private func interrupt() {
        guard pump != nil else { return }
        shutdown(.interrupted)
        cancelTunnelWithError(Self.failure())
    }

    private func shutdown(_ phase: NelanPhase) {
        generation = UUID()
        if pending != nil { rejectStart(NelanProblem.interrupted.json) }
        if let pump {
            pump.stop()
            self.pump = nil
            core.stop()
        }
        group?.phase = phase
        group = nil
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        control.async {
            switch reason {
            case .userInitiated:
                self.shutdown(.stopped)
            case .configurationRemoved, .configurationDisabled, .providerDisabled:
                self.shutdown(.revoked)
            default:
                self.shutdown(.interrupted)
            }
            completionHandler()
        }
    }
}
