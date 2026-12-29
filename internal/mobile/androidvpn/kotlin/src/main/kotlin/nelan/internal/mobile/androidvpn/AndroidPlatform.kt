package nelan.internal.mobile.androidvpn

import android.app.NotificationManager
import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.VpnService
import android.os.ParcelFileDescriptor
import android.os.Process
import android.system.Os
import android.util.AtomicFile
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.util.concurrent.TimeUnit
import java.util.concurrent.FutureTask
import kotlin.concurrent.thread

@Suppress("DEPRECATION")
internal fun rejectExistingVpn(context: Context) {
    val manager = context.getSystemService(ConnectivityManager::class.java)
    if (manager.allNetworks.any { manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true })
        throw Failure("vpn_conflict", "系统已有其他 VPN，请先手动断开")
}

internal class AndroidPlatform(private val app: Context) : Platform {
    private val marker = File(app.noBackupFilesDir, "tunnel-active")
    private val journal = AtomicFile(File(app.noBackupFilesDir, "tun-routes.json"))
    private val routes = RootRoutes(AndroidRoutes(journal))

    override val home: String
        get() = File(app.noBackupFilesDir, "kernel").also {
            if (!it.isDirectory && !it.mkdirs()) throw Failure("private_storage", "内核私有目录不可用")
        }.absolutePath

    override fun interrupted(): Boolean {
        val crashed = marker.exists() || journal.baseFile.exists()
        if (crashed) runCatching { recoverRoutes() }
        return crashed
    }

    override fun systemStatus(result: JSONObject) {
        val notices = try {
            app.getSystemService(NotificationManager::class.java).areNotificationsEnabled()
        } catch (_: SecurityException) {
            false
        }
        result.put("notificationsEnabled", notices)
        if (!notices && result.optBoolean("running"))
            result.put("status", result.optString("status") + " · 通知已关闭，请在应用内断开")
        if (!result.optBoolean("running") && journal.baseFile.exists())
            result.put("state", "interrupted").put("cleanupPending", true)
                .put("status", "root TUN 规则待安全恢复，请检查权限后重试断开")
    }

    private fun recoverRoutes() {
        if (!journal.baseFile.exists()) return
        if (!CoreJNI.rootAvailable()) throw Failure("recovery_permission", "尚有 root TUN 路由待恢复，当前进程缺少 CAP_NET_ADMIN")
        routes.restore()
    }

    override fun markRunning(running: Boolean) {
        if (running) {
            marker.createNewFile()
        } else {
            recoverRoutes()
            if (marker.exists() && !marker.delete()) throw IOException()
        }
    }

    @Suppress("DEPRECATION")
    private fun validateDevice(scope: Scope): Int? {
        rejectExistingVpn(app)
        if (scope.packageName.isEmpty()) return null
        val manager = app.packageManager
        val info = try {
            manager.getPackageInfo(scope.packageName, 0)
        } catch (_: PackageManager.NameNotFoundException) {
            throw Failure("package_missing", "所选应用未安装或不可见，未扩大接管范围")
        }
        val uid = info.applicationInfo?.uid
        if (uid == null || uid == Process.myUid() || uid == app.applicationInfo.uid || info.sharedUserId != null)
            throw Failure("invalid_package", "无法单独接管本应用或共享 UID 的应用")
        return uid
    }

    override fun open(scope: Scope): Tunnel {
        recoverRoutes()
        if (scope.root && !CoreJNI.rootAvailable())
            throw Failure("root_unavailable", "服务进程未获 CAP_NET_ADMIN，无法创建 root TUN。不会调用 su 或请求提权")
        val target = validateDevice(scope)
        val ranges = if (scope.root) routes.prepare(app.applicationInfo.uid, target, Process.myUid()) else null
        if (!scope.root && VpnService.prepare(app) != null)
            throw Failure("permission_denied", "系统 VPN 授权已失效")
        val foreground = launchForeground(app, scope)
        try {
            val fd = if (scope.root) {
                val raw = CoreJNI.openRootTun()
                if (raw < 0) throw Failure("tun_open", "无法独占打开 root TUN（${Os.strerror(-raw)}）")
                ParcelFileDescriptor.adoptFd(raw)
            } else {
                establish(foreground.service as NelanVpnService, scope.packageName)
            }
            return OwnedTunnel(foreground, fd, ranges, routes)
        } catch (e: Throwable) {
            foreground.close()
            throw e
        }
    }

    private fun establish(service: NelanVpnService, pkg: String): ParcelFileDescriptor {
        val builder = service.Builder()
            .setSession("nelan")
            .setBlocking(false)
            .setMtu(1400)
            .addAddress("198.18.0.1", 30)
            .addRoute("0.0.0.0", 0)
            .addDnsServer("198.18.0.2")
        configureIntent(service)?.let { builder.setConfigureIntent(it) }
        // Android forbids mixing allow and deny lists. The allow-list for
        // one other UID already excludes this app and the :vpn process.
        try {
            if (pkg.isEmpty()) builder.addDisallowedApplication(app.packageName)
            else builder.addAllowedApplication(pkg)
            return builder.establish() ?: throw Failure("revoked", "系统未建立 VPN，授权可能已被撤销")
        } catch (_: PackageManager.NameNotFoundException) {
            throw Failure("package_missing", "接管应用已不可用，请重新选择")
        } catch (_: SecurityException) {
            throw Failure("permission_denied", "设备策略或系统权限不允许建立 VPN")
        }
    }
}

private class OwnedTunnel(
    override val owner: Foreground,
    private val descriptor: ParcelFileDescriptor,
    private val ranges: List<String>?,
    private val routes: RootRoutes,
) : Tunnel {
    override val fd get() = descriptor.fd
    override val alive get() = owner.alive
    override fun protect() {
        if (!CoreJNI.setProtect(owner.service as? VpnService, ranges != null))
            throw Failure("protect_failed", "无法保护内核出站连接，已取消接管")
    }

    override fun activate() {
        if (ranges != null) routes.activate(ranges)
    }

    override fun close() {
        try {
            try {
                CoreJNI.setProtect(null, false)
            } finally {
                if (ranges != null) routes.restore()
            }
        } finally {
            try {
                descriptor.close()
            } finally {
                owner.close()
            }
        }
    }
}

private class AndroidRoutes(private val journal: AtomicFile) : RouteSystem {
    override fun readJournal(): List<String> {
        if (!journal.baseFile.exists()) return emptyList()
        val data = JSONArray(journal.readFully().decodeToString())
        if (data.length() !in 1..2) throw Failure("journal_invalid", "root TUN 恢复记录损坏，已保留现有规则")
        return List(data.length()) { data.getString(it) }
    }

    override fun writeJournal(ranges: List<String>) {
        val out = journal.startWrite()
        try {
            out.write(JSONArray(ranges).toString().toByteArray())
            out.fd.sync()
            journal.finishWrite(out)
        } catch (e: Exception) {
            journal.failWrite(out)
            throw e
        }
        if (readJournal() != ranges) throw Failure("journal_error", "无法安全记录 root TUN 路由，已取消接管")
    }

    override fun clearJournal() { journal.delete() }

    override fun ip(vararg args: String): String {
        // Fixed binary and separate arguments. Never run a shell or su.
        val process = try {
            ProcessBuilder("/system/bin/ip", *args).redirectErrorStream(true).start()
        } catch (_: IOException) {
            throw Failure("ip_unavailable", "系统未提供可用的 ip 路由工具")
        }
        // Drain the pipe while waiting. Reading it to EOF on this worker
        // before waitFor would make the timeout ineffective on a stuck ip.
        val output = FutureTask { process.inputStream.bufferedReader().use { it.readText() } }
        thread(name = "nelan-ip-output", isDaemon = true) { output.run() }
        try {
            if (!process.waitFor(5, TimeUnit.SECONDS) || process.exitValue() != 0)
                throw Failure("route_denied", "设备拒绝 root TUN 路由操作或不支持 UID 路由")
            return output.get(1, TimeUnit.SECONDS)
        } finally {
            if (process.isAlive) process.destroyForcibly()
            output.cancel(true)
        }
    }
}
