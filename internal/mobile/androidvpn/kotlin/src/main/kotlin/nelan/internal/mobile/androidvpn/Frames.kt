package nelan.internal.mobile.androidvpn

import java.io.DataInputStream
import java.io.DataOutputStream
import org.json.JSONObject

private const val MAX_FRAME = 32 * 1024 * 1024
private const val RECEIVED = 1

internal fun DataOutputStream.writeFrame(text: String) {
    val bytes = text.toByteArray()
    if (bytes.size !in 1..MAX_FRAME) throw Failure("frame_size", "消息长度超出 32 MiB 限制")
    writeInt(bytes.size)
    write(bytes)
    flush()
}

internal fun DataInputStream.readFrame(): String {
    val size = readInt()
    if (size !in 1..MAX_FRAME) throw Failure("frame_size", "消息长度超出 32 MiB 限制")
    return ByteArray(size).also(::readFully).decodeToString(throwOnInvalidSequence = true)
}

internal fun requestFrame(
    input: DataInputStream,
    output: DataOutputStream,
    request: String,
    start: Boolean,
    ensureActive: () -> Unit,
): String {
    ensureActive()
    output.writeFrame(request)
    val response = input.readFrame()
    if (start && JSONObject(response).optBoolean("ok")) {
        ensureActive()
        output.writeByte(RECEIVED)
        output.flush()
    }
    return response
}

internal fun serveFrame(input: DataInputStream, output: DataOutputStream, session: Session) {
    val request = JSONObject(input.readFrame())
    val response = session.exchange(request)
    // A canceled caller may never consume a successful start. Wait for its
    // acknowledgement, without rolling back any pre-existing session.
    val started = request.opt("op") in listOf("start", "recover") && response.optBoolean("ok")
    var accepted = false
    try {
        output.writeFrame(response.toString())
        accepted = !started || input.read() == RECEIVED
    } finally {
        if (started && !accepted) session.exchange(JSONObject().put("op", "stop"))
    }
}
