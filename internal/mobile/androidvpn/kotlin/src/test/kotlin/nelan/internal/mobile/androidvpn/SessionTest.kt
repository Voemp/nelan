package nelan.internal.mobile.androidvpn

import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.security.MessageDigest
import java.util.concurrent.CancellationException

private const val YAML = "# 原文 🚇\r\nmode: rule\r\n"
private fun digest(yaml: String) = MessageDigest.getInstance("SHA-256").digest(yaml.toByteArray()).toHexString()
private fun op(name: String) = JSONObject().put("op", name)
private fun start(yaml: String = YAML, name: String = "start") = op(name).put("yaml", yaml).put("revision", digest(yaml))

class SessionTest {
    private class Fixture : Platform, Core {
        val events = mutableListOf<String>()
        val requests = mutableListOf<JSONObject>()
        var marked = false
        var revision = ""
        var reject = ""
        var failActivate = false
        var failClose = false
        var revoked = false
        var owner = Any()
        var descriptor = 100
        override val home = "/private/kernel"
        override fun interrupted() = marked
        override fun markRunning(running: Boolean) { marked = running }

        override fun open(scope: Scope): Tunnel {
            events += "open"
            owner = Any()
            return object : Tunnel {
                override val owner = this@Fixture.owner
                override val fd = ++descriptor
                override val alive get() = !revoked
                override fun protect() { events += "protect" }
                override fun activate() {
                    events += "activate"
                    if (failActivate) throw Failure("route_conflict", "路由冲突")
                }
                override fun close() {
                    events += "close"
                    if (failClose) throw Failure("route_conflict", "已有其他规则")
                }
            }
        }

        override fun call(request: JSONObject): JSONObject {
            val op = request.getString("op")
            events += op
            requests += request
            if (op == reject) return JSONObject().put("ok", false).put("error", "已拒绝")
            val response = JSONObject().put("ok", true)
            when (op) {
                "review" -> return response.put("revision", digest(request.getString("yaml")))
                "start", "recover", "reload" -> revision = request.getString("revision")
                "stop" -> revision = ""
            }
            return response.put("running", revision.isNotEmpty()).put("revision", revision)
                .put("uploadTotal", 123456789012L)
        }
    }

    private val fixture = Fixture()
    private val session = Session(fixture, fixture)

    @Test fun reviewIsReadOnlyAndPreservesExactUnicode() {
        val result = session.exchange(op("review").put("yaml", YAML).put("fd", 555))
        assertEquals(digest(YAML), result.getString("revision"))
        assertEquals(YAML, fixture.requests.single().getString("yaml"))
        assertFalse(fixture.requests.single().has("fd"))
        assertFalse(result.getBoolean("running"))
        assertEquals(listOf("review"), fixture.events)
    }

    @Test fun startOwnsDescriptorAndCannotBeOverriddenByRequest() {
        val response = session.exchange(start().put("home", "/external").put("fd", 777)
            .put("mode", "tun").put("packageName", "com.example.browser"))
        assertTrue(response.getBoolean("running"))
        assertEquals("tun", response.getString("mode"))
        assertEquals("com.example.browser", response.getString("packageName"))
        val launch = fixture.requests.last()
        assertEquals("android", launch.getString("mode"))
        assertEquals(101, launch.getInt("fd"))
        assertEquals(fixture.home, launch.getString("home"))
        assertFalse(launch.has("packageName"))
        assertEquals(listOf("review", "open", "protect", "start", "activate"), fixture.events)
        assertTrue(fixture.marked)
        assertEquals("already_running", session.exchange(start()).getString("code"))
        assertEquals(123456789012L, session.exchange(op("snapshot")).getLong("uploadTotal"))
        assertTrue(session.exchange(op("select").put("group", "地区").put("node", "A")).getBoolean("ok"))
        assertEquals("A", fixture.requests.last().getString("node"))
        session.exchange(op("stop"))
        session.exchange(op("stop"))
        assertEquals(listOf("stop", "close"), fixture.events.takeLast(2))
        assertEquals(1, fixture.events.count { it == "stop" })
        assertFalse(fixture.marked)
    }

    @Test fun badScopeAndMissingRootGrantNeverCreateATunnel() {
        for (request in listOf(
            start().put("mode", "android"), start().put("mode", "root"),
            start().put("mode", "root").put("rootConfirmed", "true"),
            start().put("packageName", " "), start().put("packageName", 123),
            start().put("packageName", "a.b\n"), start().put("revision", digest(YAML.trim())),
        )) assertFalse(session.exchange(request).getBoolean("ok"))
        assertTrue(fixture.events.isEmpty())
        fixture.reject = "review"
        assertFalse(session.exchange(start()).getBoolean("ok"))
        assertEquals(listOf("review"), fixture.events)
    }

    @Test fun reloadChecksBaseAndLeavesPreviousRuntimeOnFailure() {
        session.exchange(start())
        val reload = start("mode: direct", "reload").put("base", "stale")
        assertEquals("base_mismatch", session.exchange(reload).getString("code"))
        assertFalse(fixture.events.contains("reload"))
        reload.put("base", digest(YAML))
        fixture.reject = "reload"
        assertFalse(session.exchange(reload).getBoolean("ok"))
        assertEquals(digest(YAML), session.exchange(op("snapshot")).getString("revision"))
        fixture.reject = ""
        assertEquals(digest("mode: direct"), session.exchange(reload).getString("revision"))
        assertEquals(1, fixture.events.count { it == "open" })
    }

    @Test fun partialStartAndRootRuleFailureRollBack() {
        fixture.reject = "start"
        assertFalse(session.exchange(start()).getBoolean("ok"))
        assertEquals(listOf("start", "stop", "close"), fixture.events.takeLast(3))
        fixture.reject = ""
        fixture.failActivate = true
        val response = session.exchange(start().put("mode", "root").put("rootConfirmed", true))
        assertEquals("route_conflict", response.getString("code"))
        assertEquals(listOf("activate", "stop", "close"), fixture.events.takeLast(3))
        assertFalse(fixture.marked)
    }

    @Test fun lateCallbacksCannotCloseRecoveredSession() {
        session.exchange(start())
        val first = fixture.owner
        session.lost(first, "revoked")
        assertEquals("revoked", session.exchange(op("snapshot")).getString("state"))
        session.exchange(start(name = "recover"))
        assertEquals("recover", fixture.requests.last().getString("op"))
        assertEquals(102, fixture.requests.last().getInt("fd"))
        session.lost(first, "interrupted")
        assertTrue(session.exchange(op("snapshot")).getBoolean("running"))
        session.lost(fixture.owner, "stopped")
        assertFalse(session.exchange(op("snapshot")).getBoolean("running"))
    }

    @Test fun interruptedStartupReportsStateWithoutAutomaticallyStarting() {
        fixture.marked = true
        val state = Session(fixture, fixture).exchange(op("snapshot"))
        assertEquals("interrupted", state.getString("state"))
        assertTrue(fixture.events.isEmpty())
    }

    @Test fun deadCoreAndLostGrantReleaseOwnedDescriptors() {
        session.exchange(start())
        fixture.revision = ""
        assertEquals("interrupted", session.exchange(op("snapshot")).getString("state"))
        assertEquals("close", fixture.events.last())
        fixture.revoked = true
        assertEquals("revoked", session.exchange(start()).getString("code"))
        assertEquals(listOf("open", "close"), fixture.events.takeLast(2))
    }

    @Test fun failuresNeverEchoInput() {
        val failing = Session(Core { error(YAML) }, fixture)
        val result = failing.exchange(start())
        assertFalse(result.getBoolean("ok"))
        assertFalse(result.toString().contains("原文"))
        val missing = Session(Core { throw UnsatisfiedLinkError() }, fixture)
        assertEquals("review_unavailable", missing.exchange(op("review").put("yaml", YAML)).getString("code"))
    }

    @Test fun asynchronousCoreFailureReleasesTheAndroidTunnelEvenWhenNotOK() {
        val broken = Session(Core { request ->
            if (request.opt("op") == "snapshot")
                JSONObject().put("ok", false).put("running", false).put("error", "数据通道关闭")
            else fixture.call(request)
        }, fixture)
        broken.exchange(start())
        val state = broken.exchange(op("snapshot"))
        assertFalse(state.getBoolean("running"))
        assertEquals("数据通道关闭", state.getString("error"))
        assertEquals("interrupted", state.getString("state"))
        assertEquals(listOf("stop", "close"), fixture.events.takeLast(2))
    }

    @Test fun revokedSessionSurfacesFailedCleanupAndAllowsRetry() {
        session.exchange(start())
        fixture.failClose = true
        session.lost(fixture.owner, "revoked")
        assertEquals("interrupted", session.exchange(op("snapshot")).getString("state"))
        assertTrue(session.exchange(op("snapshot")).getBoolean("cleanupPending"))
        assertTrue(fixture.marked)
        assertEquals("cleanup_pending", session.exchange(start()).getString("code"))
        fixture.failClose = false
        assertTrue(session.exchange(op("stop")).getBoolean("ok"))
        assertFalse(session.exchange(op("snapshot")).getBoolean("cleanupPending"))
        assertFalse(fixture.marked)
    }

    @Test fun rollbackOfUnpublishedSessionMustConfirmCoreStopped() {
        fixture.failActivate = true
        fixture.reject = "stop"
        assertEquals("cleanup_pending", session.exchange(start()).getString("code"))
        val pending = session.exchange(op("snapshot"))
        assertTrue(pending.getBoolean("cleanupPending"))
        assertFalse(pending.getBoolean("running"))
        assertEquals("cleanup_pending", session.exchange(start(name = "recover")).getString("code"))
        assertEquals(1, fixture.events.count { it == "open" })
        fixture.failActivate = false
        fixture.reject = ""
        assertFalse(session.exchange(op("stop")).getBoolean("cleanupPending"))
        assertEquals(2, fixture.events.count { it == "stop" })
        assertEquals(1, fixture.events.count { it == "close" })
        assertTrue(session.exchange(start()).getBoolean("running"))
    }

    @Test fun contradictoryStopReplyDoesNotReleaseTheGate() {
        val inconsistent = Session(Core { input ->
            if (input.opt("op") == "stop") JSONObject().put("ok", true).put("running", true)
            else fixture.call(input)
        }, fixture)
        inconsistent.exchange(start())
        assertEquals("cleanup_pending", inconsistent.exchange(op("stop")).getString("code"))
        assertTrue(inconsistent.exchange(op("snapshot")).getBoolean("cleanupPending"))
        assertTrue(fixture.marked)
    }

    @Test fun selectionForwardsRuntimeIdentityWithoutAcceptingEmptyValues() {
        assertTrue(session.exchange(start()).getBoolean("ok"))
        val request = op("select").put("group", "地区").put("node", "A")
            .put("base", digest(YAML)).put("selectionID", "current")
        assertTrue(session.exchange(request).getBoolean("ok"))
        assertEquals("current", fixture.requests.last().getString("selectionID"))
        assertEquals(digest(YAML), fixture.requests.last().getString("base"))
        for (bad in listOf("", "   ", 1, JSONObject.NULL)) {
            val refused = session.exchange(request.put("selectionID", bad))
            assertEquals("invalid_request", refused.getString("code"))
            assertTrue(refused.getBoolean("running"))
        }
        assertEquals(1, fixture.events.count { it == "select" })
    }

    @Test fun selectionAndReloadCannotUseStaleScopeOrRevision() {
        session.exchange(start())
        val selection = op("select").put("group", "地区").put("node", "A").put("base", "old")
        assertEquals("base_mismatch", session.exchange(selection).getString("code"))
        val update = start("mode: direct", "reload").put("base", digest(YAML)).put("mode", "root")
        assertEquals("scope_change", session.exchange(update).getString("code"))
        assertFalse(fixture.events.contains("select"))
        assertFalse(fixture.events.contains("reload"))
    }

    @Test fun cancelledCallerRollsBackNewConnectionButNeverThePreviousOne() {
        // Exercise the same framed byte streams the two processes exchange.
        // The client sees a success and either acknowledges or is canceled.
        fun exchange(operation: String, cancel: Boolean): JSONObject {
            val success = ByteArrayOutputStream()
            DataOutputStream(success).writeFrame(JSONObject().put("ok", true).toString())
            val request = ByteArrayOutputStream()
            try {
                requestFrame(DataInputStream(ByteArrayInputStream(success.toByteArray())),
                    DataOutputStream(request), start(name = operation).toString(), true) {
                    if (cancel && request.size() > 0) throw CancellationException()
                }
                assertFalse(cancel)
            } catch (_: CancellationException) {
                assertTrue(cancel)
            }
            val result = ByteArrayOutputStream()
            serveFrame(DataInputStream(ByteArrayInputStream(request.toByteArray())), DataOutputStream(result), session)
            return JSONObject(DataInputStream(ByteArrayInputStream(result.toByteArray())).readFrame())
        }

        assertTrue(exchange("start", true).getBoolean("ok"))
        assertFalse(session.exchange(op("snapshot")).getBoolean("running"))
        assertEquals(listOf("stop", "close"), fixture.events.takeLast(2))
        assertTrue(exchange("recover", false).getBoolean("ok"))
        assertEquals("already_running", exchange("start", true).getString("code"))
        assertTrue(session.exchange(op("snapshot")).getBoolean("running"))
        assertEquals(1, fixture.events.count { it == "close" })
    }
}
