import CryptoKit
import Foundation

// Link the real Go C archive. This runs in a temporary home, with only an
// in-memory IP stack, no listener, and no upstream network or system routes.
@main
enum CoreChecks {
    static let source = """
    mode: rule
    ipv6: false
    dns:
      enable: true
      use-hosts: false
      use-system-hosts: false
      enhanced-mode: fake-ip
      nameserver: [rcode://refused]
    proxy-groups:
      - {name: route, type: select, proxies: [DIRECT, REJECT]}
    rules:
      - MATCH,REJECT
    """

    private static func command(_ op: String, _ yaml: String = "", base: String? = nil) throws -> NelanCommand {
        let revision = SHA256.hash(data: Data(yaml.utf8)).map { String(format: "%02x", $0) }.joined()
        var input: NelanJSON = ["op": op, "yaml": yaml, "revision": revision, "group": "route", "node": "REJECT"]
        input["base"] = base
        return try NelanCommand(JSONSerialization.data(withJSONObject: input))
    }

    static func main() throws {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let core = NelanCore()
        defer {
            if core.revision != nil { core.stop() }
            try? FileManager.default.removeItem(at: home)
        }
        let start = try command("start", source)
        let preview = try core.message(command("review", source))
        precondition(preview["ok"] as? Bool == true && preview["revision"] as? String == start.revision)
        let started = try core.start(start, home: home)
        precondition(started["ok"] as? Bool == true && core.revision == start.revision)
        let choice = try core.message(command("select", base: start.revision))
        let groups = choice["groups"] as! [NelanJSON]
        precondition(groups.first?["now"] as? String == "REJECT")
        let rejected = try core.message(command("reload", "dns: {enable: false}", base: start.revision))
        precondition(rejected["ok"] as? Bool == false && core.revision == start.revision)
        let next = try command("reload", source + "\n# reviewed\n", base: start.revision)
        let committed = try core.message(next)
        precondition(committed["ok"] as? Bool == true && core.revision == next.revision)

        // IPv4/UDP A query for echo.test sent directly to the virtual DNS
        // endpoint. The answer must carry the original DNS transaction ID.
        let query = Data([
            0x45, 0, 0, 55, 0, 1, 0, 0, 64, 17, 0xee, 0x8d, 198, 18, 0, 1, 198, 18, 0, 2,
            0xcb, 0x20, 0, 53, 0, 35, 0, 0, 0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0,
            4, 101, 99, 104, 111, 4, 116, 101, 115, 116, 0, 0, 1, 0, 1
        ])
        let answer = DispatchSemaphore(value: 0)
        var sent = false
        let pump = PacketPump(read: { read in
            if !sent {
                sent = true
                read([query], [NSNumber(value: AF_INET)])
            }
        }, write: { packets, _ in
            let packet = packets[0]
            precondition(packet.count >= 55 && packet[9] == 17)
            precondition(Array(packet[12..<20]) == [198, 18, 0, 2, 198, 18, 0, 1])
            precondition(Array(packet[20..<24]) == [0, 53, 0xcb, 0x20])
            precondition(Array(packet[28..<30]) == [0x12, 0x34] && packet[30] & 0x80 != 0)
            precondition(packet[35] == 1)
            answer.signal()
            return true
        }, failed: { fatalError("packet channel closed") })
        pump.start()
        precondition(answer.wait(timeout: .now() + 5) == .success)
        pump.stop()
        let actual = try core.message(command("snapshot"))
        precondition(actual["revision"] as? String == next.revision)
        core.stop()
        var buffer = [UInt8](repeating: 0, count: PacketPump.mtu)
        precondition(NelanReadPacket(&buffer, Int32(PacketPump.mtu), 0) == -1)
        print("Swift to Mihomo C archive and in-memory DNS checks passed")
    }
}
