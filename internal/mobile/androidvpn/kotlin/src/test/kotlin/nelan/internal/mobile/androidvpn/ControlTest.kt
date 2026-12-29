package nelan.internal.mobile.androidvpn

import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.EOFException

class ControlTest {
    @Test fun explicitStopInvalidatesDelayedPermissionResult() = runBlocking {
        val prompt = Consent()
        var answer: ((Boolean) -> Unit)? = null
        val result = async(start = CoroutineStart.UNDISPATCHED) { prompt.ask { answer = it } }
        prompt.cancel()
        answer!!(true)
        assertFalse(result.await())
        assertThrows(Failure::class.java) { prompt.requireCurrent() }
        Unit
    }

    @Test fun denialIsDistinctFromConsent() = runBlocking {
        assertFalse(Consent().ask { it(false) })
        assertTrue(Consent().ask { it(true) })
    }

    @Test fun socketFramePreservesMoreThanABinderTransaction() {
        val data = "节点 🚇\r\n".repeat(120_000)
        val out = ByteArrayOutputStream()
        DataOutputStream(out).writeFrame(data)
        assertTrue(out.size() > 1024 * 1024)
        assertEquals(data, DataInputStream(ByteArrayInputStream(out.toByteArray())).readFrame())
    }

    @Test fun frameBoundsAreCheckedBeforeAllocation() {
        for (size in listOf(-1, 0, Int.MAX_VALUE)) {
            val out = ByteArrayOutputStream()
            DataOutputStream(out).writeInt(size)
            assertThrows(Failure::class.java) {
                DataInputStream(ByteArrayInputStream(out.toByteArray())).readFrame()
            }
        }
        assertThrows(EOFException::class.java) {
            DataInputStream(ByteArrayInputStream(byteArrayOf(0, 0, 0, 4, 33))).readFrame()
        }
    }
}
