package nelan.internal.mobile.androidvpn

import org.junit.Assert.*
import org.junit.Test

class RootRoutesTest {
    private class Fake : RouteSystem {
        val calls = mutableListOf<String>()
        var saved = emptyList<String>()
        val rules = mutableListOf("0: from all lookup local")
        var routes = ""
        var failSecond = false
        var failJournal = false
        var ignoreModifications = false

        override fun readJournal() = saved
        override fun writeJournal(ranges: List<String>) {
            if (failJournal) throw Failure("journal_error", "")
            calls += "journal"
            saved = ranges
        }

        override fun clearJournal() { saved = emptyList() }

        override fun ip(vararg args: String): String {
            val command = args.joinToString(" ")
            calls += command
            when (command) {
                "-4 route show table all" -> return routes
                "-4 rule show" -> return rules.joinToString("\n")
            }
            assertTrue("a mutation preceded its recovery journal", saved.isNotEmpty())
            if (args[1] == "rule") {
                if (ignoreModifications) return ""
                val line = "${args[4]}:\tfrom all uidrange ${args[6]} lookup ${args[8]}"
                if (args[2] == "del") {
                    assertTrue(rules.remove(line))
                } else {
                    if (failSecond && args[4] == "9992") throw Failure("route_denied", "")
                    rules += line
                }
            }
            return ""
        }
    }

    private val fake = Fake()
    private val root = RootRoutes(fake)

    @Test fun excludesThisAppAndRestrictsTheAndroidUser() {
        assertEquals(listOf("110000-110099", "110101-119999"), root.prepare(110100, null))
        assertEquals(listOf("10000-19999"), root.prepare(0, null))
        assertEquals(listOf("110000-110099", "110101-119999"), root.prepare(110100, null, serviceUid = 0))
        assertThrows(Failure::class.java) { root.prepare(10100, null, serviceUid = 10101) }
        assertEquals(listOf("10001-19999"), root.prepare(10000, null))
        assertEquals(listOf("10000-19998"), root.prepare(19999, null))
        assertEquals(listOf("12345-12345"), root.prepare(10100, 12345))
        for (uid in listOf(10100, 0, 112345)) {
            assertThrows(Failure::class.java) { root.prepare(10100, uid) }
        }
    }

    @Test fun noReplaceOrFlushAndCrashRecoveryOnlyRemovesExactRules() {
        root.activate(root.prepare(10100, null))
        assertEquals(3, fake.rules.size)
        assertTrue(fake.calls.any { it == "-4 route add default dev nelan0 table 63991" })
        assertFalse(fake.calls.any { it.contains("replace") || it.contains("flush") })
        RootRoutes(fake).restore()
        assertTrue(fake.saved.isEmpty())
        assertEquals(listOf("0: from all lookup local"), fake.rules)
        root.restore()
        assertEquals(2, fake.calls.count { it.startsWith("-4 rule del") })
    }

    @Test fun changedRulesAreNeverDeleted() {
        root.activate(root.prepare(10100, null))
        fake.rules[2] = "9992: from all lookup main"
        val previous = fake.rules.toList()
        assertThrows(Failure::class.java) { root.restore() }
        assertEquals(previous, fake.rules)
        assertTrue(fake.saved.isNotEmpty())
    }

    @Test fun thirdPartyRoutesAndRulesAreNeverReplaced() {
        for (rule in listOf("9991: from all lookup main", "123: from all lookup 63991")) {
            fake.rules += rule
            assertThrows(Failure::class.java) { root.prepare(10555, null) }
            fake.rules.remove(rule)
        }
        for (existing in listOf("default dev someone table 63991", "local 198.18.0.1 dev eth0", "default dev nelan0")) {
            fake.routes = existing
            assertThrows(Failure::class.java) { root.prepare(10555, null) }
        }
        assertTrue(fake.calls.all { it.contains("show") })
        assertTrue(fake.saved.isEmpty())
    }

    @Test fun partialInstallationRollsBackAndUnwritableJournalPreventsChanges() {
        fake.failSecond = true
        val ranges = root.prepare(11333, null)
        assertThrows(Failure::class.java) { root.activate(ranges) }
        assertEquals(2, fake.rules.size)
        root.restore()
        assertEquals(1, fake.rules.size)
        val before = fake.calls.count { !it.contains("show") }
        fake.failJournal = true
        assertThrows(Failure::class.java) { root.activate(ranges) }
        assertEquals(before, fake.calls.count { !it.contains("show") })
    }

    @Test fun newlyCreatedThirdPartyRuleAbortsBeforeAnyChange() {
        val ranges = root.prepare(10100, null)
        fake.rules += "9991: from all lookup main"
        assertThrows(Failure::class.java) { root.activate(ranges) }
        assertTrue(fake.calls.all { it.contains("show") })
        assertTrue(fake.saved.isEmpty())
    }

    @Test fun silentIpFailureNeverReportsConnectedOrClearsARequiredJournal() {
        val ranges = root.prepare(10100, null)
        fake.ignoreModifications = true
        assertThrows(Failure::class.java) { root.activate(ranges) }
        root.restore()
        fake.ignoreModifications = false
        root.activate(ranges)
        fake.ignoreModifications = true
        assertThrows(Failure::class.java) { root.restore() }
        assertEquals(ranges, fake.saved)
    }
}
