package nelan.internal.mobile.androidvpn

import android.app.Service
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.os.Binder
import android.os.IBinder
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.os.Process
import android.system.Os
import android.system.OsConstants
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import org.json.JSONObject
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.TimeUnit

private const val INTERFACE = "nelan.internal.mobile.androidvpn.control"
private const val EXCHANGE = IBinder.FIRST_CALL_TRANSACTION
private const val RECEIVED = 1
private val deadlines = ScheduledThreadPoolExecutor(1).apply { removeOnCancelPolicy = true }

// Binder only carries a descriptor. Large configs and connection snapshots
// never occupy its shared transaction buffer or appear in an Intent.
private fun <T> ParcelFileDescriptor.channel(block: (DataInputStream, DataOutputStream) -> T): T {
    // Os.setsockoptTimeval is public only from API 29. shutdown wakes
    // blocked readers and writers on every Android version we support.
    val deadline = deadlines.schedule({
        runCatching { Os.shutdown(fileDescriptor, OsConstants.SHUT_RDWR) }
    }, 60, TimeUnit.SECONDS)
    try {
        return DataInputStream(FileInputStream(fileDescriptor)).use { input ->
            DataOutputStream(FileOutputStream(fileDescriptor)).use { output -> block(input, output) }
        }
    } finally {
        deadline.cancel(false)
    }
}

internal suspend fun exchangeWithService(context: Context, request: String, start: Boolean): String = withContext(Dispatchers.IO) {
    val bound = CompletableDeferred<IBinder>()
    val connection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName, binder: IBinder) { bound.complete(binder) }
        override fun onServiceDisconnected(name: ComponentName) { bound.completeExceptionally(IOException()) }
        override fun onBindingDied(name: ComponentName) = onServiceDisconnected(name)
        override fun onNullBinding(name: ComponentName) = onServiceDisconnected(name)
    }
    val intent = Intent(context, ControlService::class.java)
    val connected = context.bindService(intent, connection, Context.BIND_AUTO_CREATE)
    try {
        if (!connected) throw Failure("bind_failed", "无法绑定 Android 网络服务")
        val binder = withTimeoutOrNull(10_000) { bound.await() }
            ?: throw Failure("bind_timeout", "等待 Android 网络服务超时")
        val caller = currentCoroutineContext()
        caller.ensureActive()
        val (client, server) = ParcelFileDescriptor.createSocketPair()
        client.use {
            server.use {
                val data = Parcel.obtain()
                try {
                    data.writeInterfaceToken(INTERFACE)
                    data.writeFileDescriptor(server.fileDescriptor)
                    if (!binder.transact(EXCHANGE, data, null, IBinder.FLAG_ONEWAY)) throw IOException()
                } finally {
                    data.recycle()
                }
            }
            client.channel { input, output ->
                output.writeFrame(request)
                val response = input.readFrame()
                if (start && JSONObject(response).optBoolean("ok")) {
                    caller.ensureActive()
                    output.writeByte(RECEIVED)
                }
                response
            }
        }
    } finally {
        context.unbindService(connection)
    }
}

// Singleton in the private :vpn process. A bound control request can end
// without ending its separately started foreground service.
internal object Worker {
    private val queue = Executors.newSingleThreadExecutor { task -> Thread(task, "nelan-vpn") }
    private var session: Session? = null

    fun execute(context: Context, task: (Session) -> Unit) {
        val app = context.applicationContext
        queue.execute {
            val current = session ?: Session(NativeCore, AndroidPlatform(app)).also { session = it }
            task(current)
        }
    }
}

class ControlService : Service() {
    private val control = object : Binder() {
        override fun onTransact(code: Int, data: Parcel, reply: Parcel?, flags: Int): Boolean {
            if (code != EXCHANGE) return super.onTransact(code, data, reply, flags)
            if (getCallingUid() != Process.myUid()) throw SecurityException()
            data.enforceInterface(INTERFACE)
            val descriptor = data.readFileDescriptor() ?: return false
            Worker.execute(this@ControlService) { session -> serve(session, descriptor) }
            return true
        }
    }

    override fun onBind(intent: Intent): IBinder = control

    private fun serve(session: Session, descriptor: ParcelFileDescriptor) {
        var started = false
        try {
            descriptor.use {
                it.channel { input, output ->
                    val request = JSONObject(input.readFrame())
                    val response = session.exchange(request)
                    started = request.opt("op") in listOf("start", "recover") && response.optBoolean("ok")
                    output.writeFrame(response.toString())
                    if (started && input.read() != RECEIVED) throw IOException()
                    started = false
                }
            }
        } catch (_: Exception) {
            // A lost caller must not leave an unacknowledged new tunnel up.
            if (started) session.exchange(JSONObject().put("op", "stop"))
        }
    }
}
