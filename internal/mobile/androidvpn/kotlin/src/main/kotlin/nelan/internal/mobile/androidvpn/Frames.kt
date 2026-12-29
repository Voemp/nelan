package nelan.internal.mobile.androidvpn

import java.io.DataInputStream
import java.io.DataOutputStream

private const val MAX_FRAME = 32 * 1024 * 1024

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
