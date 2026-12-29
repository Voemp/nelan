package nelan.internal.mobile.androidvpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.IBinder
import java.util.UUID
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

private const val CHANNEL = "nelan_tunnel"
private const val NOTIFICATION = 7381
private const val DISCONNECT = "nelan.android.DISCONNECT"
private const val TOKEN = "session"

internal fun configureIntent(context: Context): PendingIntent? {
    val launch = context.packageManager.getLaunchIntentForPackage(context.packageName) ?: return null
    return PendingIntent.getActivity(context, 0, launch, PendingIntent.FLAG_IMMUTABLE)
}

internal class Foreground(val service: Service, private val token: String) : AutoCloseable {
    private val valid = AtomicBoolean(true)
    val alive get() = valid.get()

    fun show(scope: Scope) {
        val manager = service.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "网络接管", NotificationManager.IMPORTANCE_LOW))
        val intent = Intent(service, service.javaClass).setAction(DISCONNECT).putExtra(TOKEN, token)
        val stop = PendingIntent.getService(service, 0, intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_CANCEL_CURRENT)
        val notification = Notification.Builder(service, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_lock_lock)
            .setContentTitle("nelan · " + scope.label)
            .setContentText("IPv4 · " + scope.packageName.ifEmpty { "排除本应用" })
            .setContentIntent(configureIntent(service))
            .setCategory(Notification.CATEGORY_SERVICE)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setOngoing(true)
            .addAction(Notification.Action.Builder(null, "断开", stop).build())
            .build()
        service.startForeground(NOTIFICATION, notification)
    }

    fun lost(reason: String) {
        if (valid.getAndSet(false)) Worker.execute(service) { it.lost(this, reason) }
    }

    fun disconnect(id: String?) {
        if (id == token) lost("stopped")
    }

    override fun close() {
        valid.set(false)
        service.stopForeground(Service.STOP_FOREGROUND_REMOVE)
        service.stopSelf()
    }
}

// The worker waits off-main for onStartCommand. The Intent carries a random
// single-use token only. A stale system restart cannot recreate a session.
private class Launch(val scope: Scope) {
    val token = UUID.randomUUID().toString()
    val ready = CompletableFuture<Foreground>()
}

private val launching = AtomicReference<Launch?>()

internal fun launchForeground(context: Context, scope: Scope): Foreground {
    val launch = Launch(scope)
    check(launching.compareAndSet(null, launch))
    try {
        val type = if (scope.root) RootTunService::class.java else NelanVpnService::class.java
        context.startForegroundService(Intent(context, type).putExtra(TOKEN, launch.token))
        return launch.ready.get(10, TimeUnit.SECONDS)
    } catch (_: Exception) {
        if (!launch.ready.cancel(false) && !launch.ready.isCompletedExceptionally)
            launch.ready.getNow(null)?.close()
        throw Failure("foreground_denied", "无法启动前台服务，请在应用前台重试并检查系统限制")
    } finally {
        launching.compareAndSet(launch, null)
    }
}

private class Lifecycle(private val service: Service) {
    @Volatile private var current: Foreground? = null

    fun command(intent: Intent?): Int {
        val token = intent?.getStringExtra(TOKEN)
        if (intent?.action == DISCONNECT) {
            current?.disconnect(token) ?: service.stopSelf()
            return Service.START_NOT_STICKY
        }
        val launch = launching.get()
        if (launch == null || token != launch.token || launch.scope.root != (service is RootTunService)) {
            if (current?.alive != true) service.stopSelf()
            return Service.START_NOT_STICKY
        }
        val foreground = Foreground(service, launch.token)
        current = foreground
        try {
            foreground.show(launch.scope)
            if (!launch.ready.complete(foreground)) foreground.close()
        } catch (e: Exception) {
            foreground.close()
            launch.ready.completeExceptionally(e)
        }
        return Service.START_NOT_STICKY
    }

    fun lost(reason: String) = current?.lost(reason)
}

class NelanVpnService : VpnService() {
    private val lifecycle = Lifecycle(this)
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int) = lifecycle.command(intent)
    override fun onRevoke() { lifecycle.lost("revoked") }
    override fun onDestroy() {
        lifecycle.lost("interrupted")
        super.onDestroy()
    }
}

// Root TUN is a distinct service with no VPN binding or consent APIs.
class RootTunService : Service() {
    private val lifecycle = Lifecycle(this)
    override fun onBind(intent: Intent): IBinder? = null
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int) = lifecycle.command(intent)
    override fun onDestroy() {
        lifecycle.lost("interrupted")
        super.onDestroy()
    }
}
