package nelan.internal.mobile.androidvpn

import android.Manifest
import android.app.Activity
import android.net.VpnService
import android.os.Build
import dev.mygo.Native
import dev.mygo.PluginHost
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import org.json.JSONObject

fun makeTransport(): Transport = AndroidTransport

// A stopped or canceled prompt must not start a tunnel if its result arrives
// later. No request bytes are retained by Android's activity result callback.
internal class Consent {
    private var answer: CompletableDeferred<Boolean>? = null
    private var cancelled = false

    fun cancel() {
        cancelled = true
        answer?.complete(false)
    }

    suspend fun ask(show: ((Boolean) -> Unit) -> Unit): Boolean {
        if (cancelled) return false
        val result = CompletableDeferred<Boolean>()
        answer = result
        try {
            show { result.complete(it) }
            return withTimeoutOrNull(120_000) { result.await() } == true && !cancelled
        } finally {
            answer = null
        }
    }

    fun requireCurrent() {
        if (cancelled) throw Failure("permission_cancelled", "已取消连接")
    }
}

private object AndroidTransport : Transport {
    // Accessed only on Main while waiting for the OS permission activities.
    private var consent: Consent? = null

    override suspend fun exchange(request: String): String {
        try {
            val input = JSONObject(request)
            val op = input.text("op")
            val start = op == "start" || op == "recover"
            if (start) {
                val scope = Scope.parse(input)
                checkedRevision(input)
                // Check before consent can replace another app's VPN. The
                // service checks again immediately before opening its fd.
                rejectExistingVpn(Native.context)
                withContext(Dispatchers.Main.immediate) { authorize(scope) }
            } else if (op == "stop" || op == "snapshot") {
                val asking = withContext(Dispatchers.Main.immediate) {
                    if (op == "stop") consent?.cancel()
                    consent != null
                }
                if (op == "snapshot" && asking) return JSONObject().put("ok", true)
                    .put("running", false).put("state", "authorizing").put("status", "等待系统授权").toString()
            }
            currentCoroutineContext().ensureActive()
            return exchangeWithService(Native.context, request, start)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Failure) {
            return e.json().toString()
        } catch (_: SecurityException) {
            return Failure("permission_denied", "系统不允许启动网络服务，请检查授权和设备策略").json().toString()
        } catch (_: Exception) {
            return Failure("service_unavailable", "无法与 Android 网络服务通信，请重新检查状态").json().toString()
        }
    }

    private suspend fun authorize(scope: Scope) {
        if (consent != null) throw Failure("busy", "已有连接请求正在等待系统授权")
        if (Native.activity == null) throw Failure("no_activity", "请在应用前台确认连接")
        if (scope.packageName == Native.context.packageName) throw Failure("invalid_package", "不能接管本应用")
        val request = Consent()
        consent = request
        try {
            if (!scope.root) {
                val intent = VpnService.prepare(Native.context)
                if (intent != null) {
                    val granted = request.ask { done ->
                        PluginHost.startForResult(intent) { result, _ -> done(result == Activity.RESULT_OK) }
                    }
                    if (!granted) throw Failure("permission_cancelled", "已取消系统 VPN 授权")
                }
                if (VpnService.prepare(Native.context) != null)
                    throw Failure("permission_denied", "系统 VPN 授权已失效，请重新连接")
            }
            // A notification denial does not revoke the Android VPN grant.
            if (Build.VERSION.SDK_INT >= 33) {
                request.ask { done -> PluginHost.requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), done) }
            }
            request.requireCurrent()
        } finally {
            consent = null
        }
    }
}
