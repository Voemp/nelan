package nelan.internal.mobile.androidvpn

import org.json.JSONObject
import java.security.MessageDigest

internal class Failure(val code: String, val detail: String) : Exception(detail) {
    fun json(): JSONObject = JSONObject().put("ok", false).put("code", code).put("error", detail)
}

internal fun JSONObject.text(name: String): String =
    (opt(name) as? String)?.takeIf { it.isNotBlank() }
        ?: throw Failure("invalid_request", "请求缺少有效的 $name")

internal data class Scope(val mode: String, val packageName: String) {
    val root get() = mode == "root"
    val label get() = when (mode) {
        "root" -> "root TUN"
        "tun" -> "TUN（通过系统 VPN）"
        else -> "系统 VPN"
    }
    val description get() = "$label · " + packageName.ifEmpty {
        if (root) "当前用户的普通应用（排除本应用）" else "全部应用（排除本应用）"
    }

    companion object {
        private val validPackage = Regex("[a-zA-Z][a-zA-Z0-9_]*(\\.[a-zA-Z][a-zA-Z0-9_]*)+")

        fun parse(input: JSONObject): Scope {
            val mode = if (input.has("mode")) input.text("mode") else "vpn"
            if (mode !in listOf("vpn", "tun", "root")) throw Failure("invalid_mode", "无法识别接管模式")
            if (mode == "root" && input.opt("rootConfirmed") != true)
                throw Failure("root_confirmation", "请先确认使用已有 root 网络权限接管所选应用")
            val pkg = if (!input.has("packageName")) "" else input.opt("packageName") as? String
                ?: throw Failure("invalid_package", "应用包名必须是字符串")
            if (pkg.isNotEmpty() && (pkg.length > 255 || !validPackage.matches(pkg)))
                throw Failure("invalid_package", "应用包名无效，未扩大接管范围")
            return Scope(mode, pkg)
        }
    }
}

internal fun checkedRevision(input: JSONObject): String {
    val revision = input.text("revision")
    val digest = MessageDigest.getInstance("SHA-256").digest(input.text("yaml").toByteArray())
    if (revision != digest.toHexString()) throw Failure("revision_mismatch", "配置与预览不一致，请重新审阅")
    return revision
}

internal fun interface Core {
    fun call(request: JSONObject): JSONObject
}

internal interface Tunnel : AutoCloseable {
    val owner: Any
    val fd: Int
    val alive: Boolean
    fun protect()
    fun activate()
}

internal interface Platform {
    val home: String
    fun open(scope: Scope): Tunnel
    fun markRunning(running: Boolean)
    fun interrupted(): Boolean
    fun systemStatus(result: JSONObject) {}
}

private fun command(op: String) = JSONObject().put("op", op)
private fun success() = JSONObject().put("ok", true)

// Confined to the :vpn worker. No second configuration, URLs or credentials
// live here. We remember only the running digest and the actual OS scope.
internal class Session(private val core: Core, private val platform: Platform) {
    private class Active(val scope: Scope, val tunnel: Tunnel, var revision: String)

    private var active: Active? = null
    private var stopPending = false
    private var state = if (platform.interrupted()) "interrupted" else "stopped"
    private var status = if (state == "interrupted") "上次服务意外中断，请确认后重新连接" else "未接管网络"

    private fun describe(result: JSONObject): JSONObject {
        val a = active
        result.put("running", a != null).put("state", state).put("status", status)
            .put("cleanupPending", stopPending)
            .put("mode", a?.scope?.mode.orEmpty()).put("packageName", a?.scope?.packageName.orEmpty())
        if (a != null && !result.has("revision")) result.put("revision", a.revision)
        return result
    }

    fun exchange(input: JSONObject): JSONObject {
        val op = input.opt("op")
        val response = try {
            when (op) {
                "review" -> core.call(command("review").put("yaml", input.text("yaml")))
                "start", "recover" -> start(input)
                "reload" -> reload(input)
                "snapshot" -> snapshot()
                "select" -> select(input)
                "stop" -> stop("stopped", "已断开，已释放网络接管")
                else -> throw Failure("invalid_op", "不支持的 Android 操作")
            }
        } catch (e: Failure) {
            e.json()
        } catch (_: LinkageError) {
            Failure(if (op == "review") "review_unavailable" else "core_unavailable",
                "无法加载本机内核，请检查应用架构和动态库").json()
        } catch (_: Exception) {
            // Native exceptions can contain the request or paths. Keep them out
            // of responses, notifications and logcat.
            Failure("service_error", "Android 服务操作失败，请检查权限和内核状态").json()
        }
        describe(response)
        if (op == "snapshot" || op == "start" || op == "recover") platform.systemStatus(response)
        return response
    }

    private fun requireActive(): Active = active ?: throw Failure("not_running", "尚未连接")

    private fun start(input: JSONObject): JSONObject {
        if (active != null) throw Failure("already_running", "已在接管网络，请先断开再切换范围")
        if (stopPending) throw Failure("cleanup_pending", "上次断开未完成，请先重试断开")
        val scope = Scope.parse(input)
        val revision = checkedRevision(input)
        val yaml = input.text("yaml")
        // A malformed or incompatible config must not even create an interface.
        val review = core.call(command("review").put("yaml", yaml))
        if (!review.optBoolean("ok")) return review
        if (review.opt("revision") != revision) throw Failure("revision_mismatch", "内核返回的预览摘要不一致")
        val home = platform.home
        val tunnel = platform.open(scope)
        var attempted = false
        try {
            if (!tunnel.alive) throw Failure("revoked", "系统已撤销接管权限")
            tunnel.protect()
            attempted = true
            val response = core.call(command(input.text("op")).put("yaml", yaml).put("revision", revision)
                .put("mode", "android").put("home", home).put("fd", tunnel.fd))
            if (!response.optBoolean("ok")) return response
            if (!response.optBoolean("running") || response.opt("revision") != revision)
                throw Failure("core_protocol", "内核未确认当前配置已运行")
            tunnel.activate()
            if (!tunnel.alive) throw Failure("revoked", "系统已撤销接管权限")
            platform.markRunning(true)
            active = Active(scope, tunnel, revision)
            state = "running"
            status = scope.description + if (scope.root) " · IPv4，系统 DNS 未更改" else " · IPv4"
            return response
        } finally {
            if (active == null) {
                // Failure between opening the device and publishing Active
                // must leave a retryable cleanup state just like normal stop.
                release(tunnel, attempted, state, status)
            }
        }
    }

    private fun reload(input: JSONObject): JSONObject {
        val a = requireActive()
        if ((input.has("mode") && input.opt("mode") != a.scope.mode) ||
            (input.has("packageName") && input.opt("packageName") != a.scope.packageName))
            throw Failure("scope_change", "切换接管模式或应用前请先断开")
        if (input.text("base") != a.revision) throw Failure("base_mismatch", "运行版本已变化，请重新审阅")
        val next = checkedRevision(input)
        val response = core.call(command("reload").put("base", a.revision)
            .put("yaml", input.text("yaml")).put("revision", next))
        if (response.optBoolean("ok")) {
            if (response.opt("revision") != next || !response.optBoolean("running"))
                return stop("interrupted", "重载后内核版本未知，已断开").put("ok", false)
                    .put("error", "重载后内核版本未知，已断开").put("code", "core_protocol")
            a.revision = next
        }
        return reconcile(response)
    }

    private fun select(input: JSONObject): JSONObject {
        val a = requireActive()
        if (input.has("base") && input.opt("base") != a.revision)
            throw Failure("base_mismatch", "运行版本已变化，请重新选择")
        val request = command("select").put("base", a.revision)
            .put("group", input.text("group")).put("node", input.text("node"))
        // The native core checks this together with the digest under its
        // control lock, even after a service restart with identical YAML.
        if (input.has("selectionID")) request.put("selectionID", input.text("selectionID"))
        return reconcile(core.call(request))
    }

    // A failed TUN read is reported by the core as ok:false AND running:false.
    // Preserve its diagnostic while promptly releasing the original fd.
    private fun reconcile(response: JSONObject): JSONObject {
        if (response.opt("running") == false) {
            stop("interrupted", "内核数据通道已关闭，请重新连接")
        }
        return response
    }

    private fun snapshot(): JSONObject {
        val a = active ?: return success()
        if (!a.tunnel.alive) return stop("revoked", "系统已撤销接管权限")
        return reconcile(core.call(command("snapshot")))
    }

    // Owner identity protects the next session from late callbacks belonging
    // to an already stopped instance or notification.
    fun lost(owner: Any, reason: String) {
        if (active?.tunnel?.owner !== owner) return
        try {
            when (reason) {
                "revoked" -> stop(reason, "系统已撤销 VPN 授权，请重新连接")
                "stopped" -> stop(reason, "已从通知断开")
                else -> stop("interrupted", "前台服务已结束，请重新连接")
            }
        } catch (_: Exception) {
            // No caller to report to. The pending state stays observable by
            // snapshot and stop can retry cleanup on the same worker.
        } catch (_: LinkageError) {
            status = "内核未能正常结束，请重试断开"
        }
    }

    private fun stop(next: String, message: String): JSONObject {
        val a = active
        active = null
        return release(a?.tunnel, stopPending || a != null, next, message)
    }

    private fun release(tunnel: Tunnel?, stopCore: Boolean, next: String, message: String): JSONObject {
        state = "interrupted"
        status = "资源回收未完成，请重试断开"
        stopPending = true
        // The core owns a dup. It must release that and finish callbacks
        // before the original Android descriptor and protection can go away.
        val result = try {
            if (stopCore) core.call(command("stop")) else success()
        } finally {
            tunnel?.close()
        }
        if (result.opt("ok") != true || (stopCore && result.opt("running") != false))
            throw Failure("cleanup_pending", status)
        platform.markRunning(false)
        stopPending = false
        state = next
        status = message
        return result
    }
}
