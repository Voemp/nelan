package nelan.internal.mobile.androidvpn

import android.net.VpnService
import org.json.JSONObject

// Referenced only by the :vpn service process. The UI loads libmygoapp.so.
internal object CoreJNI {
    init { System.loadLibrary("nelan_jni") }

    external fun call(input: ByteArray): ByteArray?
    external fun setProtect(service: VpnService?, root: Boolean): Boolean
    external fun rootAvailable(): Boolean
    external fun openRootTun(): Int
}

internal object NativeCore : Core {
    override fun call(request: JSONObject): JSONObject {
        val bytes = CoreJNI.call(request.toString().toByteArray())
            ?: throw Failure("core_unavailable", "内核没有返回有效响应")
        val response = JSONObject(bytes.decodeToString(throwOnInvalidSequence = true))
        if (response.opt("ok") !is Boolean) throw Failure("core_protocol", "内核响应缺少操作结果")
        return response
    }
}
