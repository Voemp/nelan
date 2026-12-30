import CryptoKit
import Foundation

typealias NelanJSON = [String: Any]

struct NelanProblem: Error {
    let code: String
    let message: String

    init(_ code: String, _ message: String) {
        self.code = code
        self.message = message
    }

    var json: NelanJSON { ["ok": false, "code": code, "error": message] }

    static let invalid = NelanProblem("invalid_request", "无效的 iOS 隧道请求")
    static let reviewUnavailable = NelanProblem("review_unavailable", "暂时无法使用 iOS 隧道预检。可先预览 YAML，确认连接后由内核校验。")
    static let transfer = NelanProblem("transfer_failed", "无法安全传递配置，请解锁设备并检查 App Group 签名。")
    static let interrupted = NelanProblem("interrupted", "系统已中断 iOS 隧道，请检查连接状态。")
    static let cancelled = NelanProblem("cancelled", "已取消本次操作")
    static let unavailable = NelanProblem("unavailable", "暂时无法获取隧道结果，请刷新状态。")
}

enum NelanPhase: String {
    case stopped, starting, running, stopping, interrupted, revoked

    var status: String {
        switch self {
        case .stopped: return "iOS 隧道已停止"
        case .starting: return "iOS 隧道正在连接"
        case .running: return "iOS 隧道已连接，处理 IPv4 TCP 和 UDP"
        case .stopping: return "iOS 隧道正在断开"
        case .interrupted: return "iOS 隧道已中断，请重新连接"
        case .revoked: return "系统 VPN 配置已移除或停用，请重新授权"
        }
    }

    func result(_ body: NelanJSON = ["ok": true]) -> NelanJSON {
        var response = body
        response["state"] = rawValue
        response["status"] = status
        response["mode"] = "packet"
        response["running"] = self == .running
        if self != .running {
            response["revision"] = body["revision"] ?? ""
            for key in ["groups", "rules", "connections"] where body[key] == nil { response[key] = [Any]() }
            for key in ["uploadTotal", "downloadTotal"] where body[key] == nil { response[key] = 0 }
        }
        return response
    }
}

// Both processes apply this allowlist. In particular the host cannot pass
// file paths, TUN descriptors or alternate modes through to the core.
struct NelanCommand {
    enum Operation: String {
        case review, start, reload, snapshot, select, stop, revoke
    }

    let op: Operation
    let arguments: NelanJSON
    var revision: String? { arguments["revision"] as? String }
    var base: String? { arguments["base"] as? String }

    init(_ data: Data) throws {
        guard let input = try? JSONSerialization.jsonObject(with: data) as? NelanJSON,
              let name = input["op"] as? String, let operation = Operation(rawValue: name) else {
            throw NelanProblem.invalid
        }
        op = operation
        var args: NelanJSON = ["op": name]
        switch op {
        case .start, .reload, .review:
            guard let yaml = input["yaml"] as? String, !yaml.isEmpty else { throw NelanProblem.invalid }
            guard yaml.utf8.count <= 2 * 1024 * 1024 else {
                throw NelanProblem("too_large", "移动端 YAML 不能超过 2 MiB")
            }
            args["yaml"] = yaml
            if op != .review {
                let digest = SHA256.hash(data: Data(yaml.utf8)).map { String(format: "%02x", $0) }.joined()
                guard input["revision"] as? String == digest else {
                    throw NelanProblem("revision_mismatch", "YAML 与已确认的版本不一致，请重新预览。")
                }
                args["revision"] = digest
            }
            if op == .reload {
                guard let base = input["base"] as? String, !base.isEmpty else { throw NelanProblem.invalid }
                args["base"] = base
            }
        case .select:
            for key in ["group", "node"] {
                guard let value = input[key] as? String, !value.isEmpty else { throw NelanProblem.invalid }
                args[key] = value
            }
            // Older callers can omit these checks. Never drop a malformed one.
            for key in ["base", "selectionID"] where input[key] != nil {
                guard let value = input[key] as? String, !value.isEmpty else { throw NelanProblem.invalid }
                args[key] = value
            }
        case .snapshot, .stop, .revoke:
            break
        }
        arguments = args
    }
}
