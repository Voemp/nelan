package nelan.internal.mobile.androidvpn

// A nonpersistent, exclusively opened nelan0 owns all routes. Only the UID
// rules can outlive the descriptor. Record their precise selectors before
// adding them and decline to remove any ambiguous or changed rule.
internal interface RouteSystem {
    fun ip(vararg args: String): String
    fun readJournal(): List<String>
    fun writeJournal(ranges: List<String>)
    fun clearJournal()
}

internal class RootRoutes(private val system: RouteSystem) {
    private val table = "63991"
    private val first = 9991
    private val conflict get() = Failure("route_conflict", "root TUN 路由表或规则存在冲突，已保留已有设置")

    fun prepare(own: Int, target: Int?): List<String> {
        val min = own / 100000 * 100000 + 10000
        val max = min + 9999
        if (target != null && (target !in min..max || target == own))
            throw Failure("invalid_package", "root TUN 仅支持当前用户的其他普通应用")
        val ranges = when {
            target != null -> listOf("$target-$target")
            own !in min..max -> listOf("$min-$max")
            else -> listOfNotNull(
                if (min < own) "$min-${own - 1}" else null,
                if (own < max) "${own + 1}-$max" else null,
            )
        }
        if (system.readJournal().isNotEmpty()) throw conflict
        val rules = rules()
        if (rules.any { it.startsWith("$first:") || it.startsWith("${first + 1}:") ||
                " lookup $table " in "$it " }) throw conflict
        val routes = system.ip("-4", "route", "show", "table", "all").lineSequence()
        if (routes.any { " table $table " in "$it " || " dev nelan0 " in "$it " ||
                it.startsWith("198.18.0.0/30 ") || it.startsWith("local 198.18.0.1 ") }) throw conflict
        return ranges
    }

    fun activate(ranges: List<String>) {
        system.writeJournal(ranges)
        // No replace, flush, global DNS changes, default-table routes or
        // iptables. No package names or arbitrary input become arguments.
        system.ip("link", "set", "dev", "nelan0", "mtu", "1400", "up")
        system.ip("-4", "addr", "add", "198.18.0.1/30", "dev", "nelan0", "noprefixroute")
        system.ip("-4", "route", "add", "default", "dev", "nelan0", "table", table)
        ranges.forEachIndexed { i, range -> rule("add", first + i, range) }
    }

    private fun rules(): List<String> = system.ip("-4", "rule", "show").lineSequence()
        .map { it.trim().replace(Regex("\\s+"), " ") }.toList()

    private fun rule(action: String, priority: Int, range: String) {
        system.ip("-4", "rule", action, "priority", priority.toString(), "uidrange", range, "lookup", table)
    }

    fun restore() {
        val ranges = system.readJournal()
        if (ranges.isEmpty()) return
        if (ranges.size > 2 || ranges.any { !it.matches(Regex("[0-9]{5,10}-[0-9]{5,10}")) }) throw conflict
        val current = rules()
        val remove = mutableListOf<Pair<Int, String>>()
        for ((index, range) in ranges.withIndex()) {
            val priority = first + index
            val matches = current.filter { it.startsWith("$priority:") }
            if (matches.isEmpty()) continue
            if (matches.singleOrNull() != "$priority: from all uidrange $range lookup $table") throw conflict
            remove += priority to range
        }
        for ((priority, range) in remove) rule("del", priority, range)
        system.clearJournal()
    }
}
