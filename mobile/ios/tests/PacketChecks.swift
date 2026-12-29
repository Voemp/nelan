import CryptoKit
import Foundation

// Only built by the offline tests. No network interface or real core is used.
private enum Fixture {
    static var revision: String?
    static var failReload = false
    static var calls = 0
    static var frees = 0
    static var writes = 0
    static var reads = 0
    static let frame = Data([0x45, 0, 0, 20] + [UInt8](repeating: 0, count: 16))
    static let closed = DispatchSemaphore(value: 0)
}

func NelanCall(_ request: UnsafePointer<CChar>?) -> UnsafeMutablePointer<CChar>? {
    let object = try! JSONSerialization.jsonObject(with: Data(String(cString: request!).utf8)) as! NelanJSON
    Fixture.calls += 1
    var result: NelanJSON = ["ok": true]
    switch object["op"] as! String {
    case "start":
        precondition(object["mode"] as? String == "packet")
        precondition(object["home"] as? String == "/extension/cache")
        Fixture.revision = object["revision"] as? String
    case "reload":
        precondition(object["mode"] == nil && object["home"] == nil)
        precondition(object["base"] as? String == Fixture.revision)
        if Fixture.failReload {
            result = ["ok": false, "error": "invalid candidate"]
        } else {
            Fixture.revision = object["revision"] as? String
        }
    case "stop":
        Fixture.revision = nil
    case "snapshot", "review", "select":
        break
    default:
        fatalError("unapproved operation reached core")
    }
    result["running"] = Fixture.revision != nil
    result["revision"] = Fixture.revision ?? ""
    let body = try! JSONSerialization.data(withJSONObject: result)
    return strdup(String(decoding: body, as: UTF8.self))
}

func NelanFree(_ response: UnsafeMutablePointer<CChar>?) {
    Fixture.frees += 1
    free(response)
}

func NelanWritePacket(_ packet: UnsafePointer<UInt8>?, _ length: Int32) -> Int32 {
    precondition(!Thread.isMainThread)
    precondition(Data(bytes: packet!, count: Int(length)) == Fixture.frame)
    Fixture.writes += 1
    if Fixture.writes == 1 { return 0 }
    if Fixture.writes == 2 { return -2 }
    return length
}

func NelanReadPacket(_ buffer: UnsafeMutablePointer<UInt8>, _ capacity: Int32, _ timeout: Int32) -> Int32 {
    precondition(!Thread.isMainThread && capacity >= 1400 && timeout > 0)
    Fixture.reads += 1
    switch Fixture.reads {
    case 1: return 0
    case 2:
        Fixture.frame.copyBytes(to: buffer, count: Fixture.frame.count)
        return Int32(Fixture.frame.count)
    default:
        return Fixture.closed.wait(timeout: .now() + .milliseconds(Int(timeout))) == .success ? -1 : 0
    }
}

@main
enum PacketChecks {
    private static func command(_ op: String, _ source: String = "", base: String? = nil) throws -> NelanCommand {
        let revision = SHA256.hash(data: Data(source.utf8)).map { String(format: "%02x", $0) }.joined()
        var input: NelanJSON = ["op": op, "yaml": source, "revision": revision]
        input["base"] = base
        return try NelanCommand(JSONSerialization.data(withJSONObject: input))
    }

    private static func control() throws {
        let core = NelanCore()
        let first = try command("start", "one")
        let second = try command("reload", "two", base: first.revision)
        let home = URL(fileURLWithPath: "/extension/cache")
        do {
            _ = try core.message(first)
            fatalError("message started tunnel")
        } catch {}
        precondition(Fixture.calls == 0)
        _ = try core.start(first, home: home)
        precondition(core.revision == first.revision)
        let stale = try core.message(command("reload", "three", base: "stale"))
        precondition(stale["ok"] as? Bool == false && Fixture.calls == 1)
        Fixture.failReload = true
        let failed = try core.message(second)
        precondition(failed["ok"] as? Bool == false && core.revision == first.revision)
        Fixture.failReload = false
        _ = try core.message(second)
        precondition(core.revision == second.revision)
        Fixture.revision = "unexpected"
        do {
            _ = try core.message(command("snapshot"))
            fatalError("unverified revision accepted")
        } catch let error as NelanProblem {
            precondition(error.code == NelanCore.lost.code)
        }
        core.stop()
        precondition(core.revision == nil && Fixture.revision == nil && Fixture.calls == Fixture.frees)
    }

    private static func packets() {
        let readAgain = DispatchSemaphore(value: 0)
        let received = DispatchSemaphore(value: 0)
        let failed = DispatchSemaphore(value: 0)
        var delivered = false
        var outstanding: (([Data], [NSNumber]) -> Void)?
        let ipv4 = NSNumber(value: AF_INET)
        let pump = PacketPump(read: { callback in
            if delivered {
                outstanding = callback
                readAgain.signal()
                return
            }
            delivered = true
            callback([Data(), Data(repeating: 0x45, count: 1401), Fixture.frame] +
                     Array(repeating: Fixture.frame, count: 3),
                     [ipv4, ipv4, NSNumber(value: AF_INET6), ipv4, ipv4, ipv4])
        }, write: { packets, families in
            precondition(packets == [Fixture.frame] && families == [ipv4])
            received.signal()
            return true
        }, failed: { failed.signal() })
        pump.start()
        precondition(received.wait(timeout: .now() + 3) == .success)
        precondition(readAgain.wait(timeout: .now() + 3) == .success)
        Fixture.closed.signal()
        precondition(failed.wait(timeout: .now() + 3) == .success)
        pump.stop()
        // A queued packetFlow callback from an earlier session is harmless.
        outstanding?([Fixture.frame], [ipv4])
        pump.stop()
        precondition(Fixture.writes == 3 && Fixture.reads >= 3)
        precondition(failed.wait(timeout: .now()) == .timedOut)
    }

    static func main() throws {
        try control()
        packets()
        print("VPN revision, rollback and packet pump checks passed")
    }
}
