// FenOsa · 2026-12-24 · GPL-3.0
package io.github.fenixosa67.feno

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import android.os.SystemClock
import io.github.fenixosa67.feno.core.mobile.Mobile
import io.github.fenixosa67.feno.core.mobile.ServerTest
import io.github.fenixosa67.feno.core.mobile.TestListener
import org.json.JSONArray
import org.json.JSONObject

/** Loads subscriptions. */
object Refresh {
    val news = News()
    private val busy = HashSet<Int>()

    fun isBusy(item: Subscription) = item.id in busy

    /** [done] hears what is wrong, or nothing. [silent] are the keys of servers that do not answer, besides those that a check has found. */
    fun load(item: Subscription, silent: Set<String> = emptySet(), done: (String?) -> Unit = {}) {
        if (item.url.isEmpty() || !busy.add(item.id)) return done(null)
        news.tell()
        val address = item.url
        val headers = Core.headers(item.hwid && address.startsWith("https://", true))
        // Without a connection the core may go through one of them, in a box for this request alone. That is no VPN: nothing else goes there.
        val saved = JSONArray(savedServers().map { it.json }).toString()
        Core.background({ JSONObject(Core.engine.fetchSubscription(address, headers, saved, Core.mozilla)) }) { result ->
            busy -= item.id
            val answer = result.getOrNull()
            val problem = answer?.optString("error") ?: "Не удалось загрузить подписку. Проверьте сеть и ссылку."
            if (answer != null && item in Store.subscriptions) {
                if (problem.isEmpty()) {
                    val changed = take(item, answer, silent)
                    // A retry of silent servers belongs to the original check.
                    // Never start another full round from that internal fetch.
                    if (silent.isNotEmpty()) Measure.run(changed)
                    else if (Store.pingAfterRefresh) Measure.run(item.servers, afterRefresh = true)
                } else if (answer.optBoolean("hasNotes")) {
                    note(item, answer)
                    Store.save()
                }
            }
            news.tell()
            done(problem.ifEmpty { null })
        }
    }

    /**
     * The saved servers that may help to reach a provider, the likeliest first: the chosen one, then those that answered at the last check, those
     * that were never checked and the silent ones. The subscriptions take turns, because the servers of one provider often fail together.
     */
    private fun savedServers(): List<Server> {
        val chosen = Store.selectedServer()
        fun rank(server: Server) = Store.ms[server.key].let { if (it == null) 1 else if (it > 0) 0 else 2 }
        val inTurn = Store.subscriptions.flatMap { item ->
            item.servers.filter { it !== chosen }.sortedWith(compareBy<Server>({ rank(it) }, { Store.ms[it.key] ?: 0 })).withIndex()
        }
        return listOfNotNull(chosen) + inTurn.sortedWith(compareBy({ rank(it.value) }, { it.index })).map { it.value }.take(MOST_SAVED)
    }

    private const val MOST_SAVED = 12

    /** What the provider says about the subscription. It may come without servers: with the traffic used up, for instance. */
    private fun note(item: Subscription, answer: JSONObject) {
        val title = answer.optString("title")
        if (!item.isNamed && title.isNotEmpty()) item.name = title
        item.up = answer.optLong("up")
        item.down = answer.optLong("down")
        item.total = answer.optLong("total")
        item.expires = answer.optLong("expires")
        item.interval = answer.optInt("interval")
        item.site = answer.optString("site")
        item.support = answer.optString("support")
        item.announce = answer.optString("announce")
    }

    /** Returns the servers that come in other words now. */
    private fun take(item: Subscription, answer: JSONObject, silent: Set<String>): List<Server> {
        note(item, answer)
        item.updated = System.currentTimeMillis()
        item.readBy = BuildConfig.VERSION_NAME
        val rules = answer.optJSONObject("routing")
        val isChanged = rules?.toString() != item.routing?.toString()
        item.routing = rules
        val before = item.servers.associate { it.fullName to it.isInOtherWords }
        Store.replaceServers(item, Store.serversIn(words(item, answer, silent)))
        val changed = item.servers.filter { before[it.fullName].let { was -> was != null && was != it.isInOtherWords } }
        for (server in changed) {
            if (silent.isNotEmpty() || Store.pingAfterRefresh) begin(item, server)
            else Store.ms -= server.key
        }
        if (changed.isNotEmpty()) Store.save()
        // The connection takes over new rules of the provider as it does the lists of the user. One that works is not ended for new settings of
        // its server: they are for the next time.
        if (Link.from == item.id && (isChanged || Link.phase != Phase.On && isServerNew())) Tunnel.apply()
        return changed
    }

    /** Whether the chosen server has other settings now than the connection. */
    fun isServerNew() = Store.selectedServer().let { it != null && it.json.toString() != Link.server?.json?.toString() }

    /**
     * A provider may describe a server to other apps in other words: with all addresses instead of one, or with a certificate of its own. The core
     * asks for them and puts them beside those for Feno. A server keeps the words that it had until it does not answer; then it gets the others.
     * If the provider does not tell them this time, what is known stays. The words not taken are kept as the spare ones.
     */
    private fun words(item: Subscription, answer: JSONObject, silent: Set<String>): JSONArray {
        val list = answer.optJSONArray("servers")?.objects() ?: emptyList()
        val isAlone = answer.optBoolean("isAlone")
        val saved = item.servers.groupBy { it.fullName }
        val fresh = list.groupBy { it.optString("name") }
        val spares = HashMap<String, JSONObject>()
        val chosen = list.map { server ->
            val other = server.remove("other") as? JSONObject
            val name = server.optString("name")
            if (fresh[name]?.size != 1) return@map server // nobody can tell which of them is meant
            val old = saved[name]?.singleOrNull()
            val choice = when {
                other == null -> if (isAlone && old != null && old.isInOtherWords) old.json else server
                // Not yet tried in other words: what comes first is the better choice.
                old == null -> server
                else -> {
                    // A previous failure only warrants a switch if the new
                    // configuration will actually be tested in this round.
                    val isSilent = old.key in silent || (silent.isEmpty() && Store.pingAfterRefresh && Store.ms[old.key] == 0)
                    if (!isSilent && !old.isInOtherWords) server
                    else listOf(server, other).first { it.optString("from").isNotEmpty() == (old.isInOtherWords != isSilent) }
                }
            }
            (if (choice === server) other else server)?.let { spares[name] = it }
            choice
        }
        if (!isAlone) item.spares = spares
        else if (spares.isNotEmpty()) item.spares = (item.spares ?: HashMap()).apply { putAll(spares) }
        return JSONArray(chosen)
    }

    // ---- servers that do not answer

    private val tried = HashMap<String, Long>()
    private val onTrial = HashSet<String>() // have got other words, and have not been measured with them yet

    private fun mark(item: Subscription, server: Server) = "${item.id}|${server.fullName}"

    private fun begin(item: Subscription, server: Server) {
        Store.ms -= server.key // measured in the words from before
        tried[mark(item, server)] = SystemClock.elapsedRealtime()
        onTrial += mark(item, server)
    }

    /** These servers do not answer: gives them the other words of the provider, which may have to be asked for them first. Each gets them once an hour. */
    fun tryOtherWords(item: Subscription, silent: List<Server>) {
        val now = SystemClock.elapsedRealtime()
        val waiting = silent.filter { now - (tried[mark(item, it)] ?: -HOUR) >= HOUR }
        if (waiting.isEmpty() || item.url.isEmpty() || isBusy(item) || !Phone.isOnline()) return
        for (server in waiting) tried[mark(item, server)] = now
        if (item.spares == null) {
            return load(item, waiting.map { it.key }.toSet()) { problem -> if (problem != null) for (server in waiting) tried -= mark(item, server) }
        }
        val changed = exchange(item, waiting)
        for (server in changed) begin(item, server)
        news.tell()
        Measure.run(changed)
    }

    /** Gives these servers the spare words, and keeps those that they had. Returns the servers that have changed. */
    private fun exchange(item: Subscription, servers: List<Server>): List<Server> {
        val spares = item.spares ?: return emptyList()
        val changed = ArrayList<Server>()
        val all = item.servers.map { server ->
            val other = (if (server in servers) spares[server.fullName] else null) ?: return@map server
            spares[server.fullName] = server.json
            Server(other).also { changed += it }
        }
        if (changed.isEmpty()) return changed
        Store.replaceServers(item, all)
        if (Link.from == item.id && Link.phase != Phase.On && isServerNew()) Tunnel.apply()
        return changed
    }

    /** After a check of these servers. One that is silent in the other words too gets back those that it had, and the other silent ones have their try. */
    fun measured(item: Subscription, servers: List<Server>, afterRefresh: Boolean) {
        val silent = servers.filter { Store.ms[it.key] == 0 }
        if (silent.isNotEmpty() && !Phone.isOnline()) return
        val tested = servers.filter { onTrial.remove(mark(item, it)) }
        val failed = tested.filter { it in silent && !(Link.from == item.id && Link.phase == Phase.On && Link.server?.json?.toString() == it.json.toString()) }
        val returned = exchange(item, failed)
        for (server in returned) Store.ms[server.key] = 0
        if (returned.isNotEmpty()) {
            Store.save()
            news.tell()
        }
        // A refresh gets one full pass. Only a manual check can start a retry.
        if (!afterRefresh) tryOtherWords(item, silent - failed.toSet())
    }

    private const val HOUR = 3600_000L

    fun isDue(item: Subscription) = item.url.isNotEmpty() && item.auto && Store.autoUpdate &&
        (item.readBy != BuildConfig.VERSION_NAME || System.currentTimeMillis() - item.updated > (if (item.interval in 1..720) item.interval else 12) * 3600_000L)

    /** Adds what the user has pasted: an address of a subscription, also inside a link of an app, or servers. [done] hears the subscription or the problem. */
    fun add(text: String, name: String, hwid: Boolean, done: (Subscription?, String?) -> Unit) =
        Core.background({ JSONObject(Mobile.openLink(text)) }) { result ->
            val link = result.getOrNull() ?: JSONObject()
            val address = link.optString("address")
            val problem = link.optString("problem")
            when {
                problem.isNotEmpty() -> done(null, problem)
                address.isEmpty() -> addServers(text, done)
                else -> subscribe(address, name, link.optString("name"), hwid, done)
            }
        }

    private fun addServers(text: String, done: (Subscription?, String?) -> Unit) =
        Core.background({ JSONObject(Mobile.readDocument(text.toByteArray())) }) { result ->
            val answer = result.getOrNull()
            val servers = Store.serversIn(answer?.optJSONArray("servers") ?: JSONArray())
            if (servers.isEmpty()) {
                val problem = answer?.optString("problem").orEmpty()
                return@background done(null, if (problem.isEmpty()) "Это не похоже на ссылку подписки или ключ сервера. Скопируйте её целиком." else "Не получилось прочитать: $problem")
            }
            val item = Store.byHand()
            val all = item.servers + servers.filter { new -> item.servers.none { it.key == new.key } }
            if (all.size == item.servers.size) return@background done(item, "Эти серверы уже есть в списке.")
            Store.replaceServers(item, all)
            Store.current = item.id
            Store.save()
            done(item, null)
        }

    /** [name] is what the user has written, [offered] stands in the link. */
    private fun subscribe(address: String, name: String, offered: String, hwid: Boolean, done: (Subscription?, String?) -> Unit) {
        val known = Store.subscriptions.firstOrNull { it.url == address }
        val item = known ?: Store.newSubscription().apply {
            url = address
            this.hwid = hwid
            this.name = name.ifEmpty { offered }.ifEmpty { hostOf(address) }
            isNamed = name.isNotEmpty()
        }
        load(item) { problem ->
            // A subscription that has never worked is not worth keeping.
            if (problem != null && known == null) Store.remove(item) else {
                Store.current = item.id
                Store.save()
            }
            RefreshJob.plan(Core.app)
            done(if (problem == null) item else null, problem)
        }
    }

    private fun hostOf(address: String) = address.substringAfter("://").substringBefore('/').substringBefore(':')
}

/** Updates the subscriptions in the background, when Android finds it convenient. */
class RefreshJob : JobService() {
    private var running: JobParameters? = null

    override fun onStartJob(parameters: JobParameters): Boolean {
        val due = Store.subscriptions.filter(Refresh::isDue)
        if (due.isEmpty()) return false
        running = parameters
        var left = due.size
        for (item in due) Refresh.load(item) {
            if (--left == 0) {
                val finish = {
                    if (running === parameters) {
                        running = null
                        jobFinished(parameters, false)
                    }
                }
                if (Store.pingAfterRefresh) Measure.whenIdle(finish) else finish()
            }
        }
        return true
    }

    override fun onStopJob(parameters: JobParameters): Boolean {
        running = null
        return true
    }

    companion object {
        fun plan(context: Context) {
            val scheduler = context.getSystemService(Context.JOB_SCHEDULER_SERVICE) as JobScheduler
            if (!Store.autoUpdate || Store.subscriptions.none { it.url.isNotEmpty() && it.auto }) return scheduler.cancel(1)
            if (scheduler.allPendingJobs.any { it.id == 1 }) return
            runCatching {
                scheduler.schedule(
                    JobInfo.Builder(1, ComponentName(context, RefreshJob::class.java)).setPeriodic(3600_000L)
                        .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).build(),
                )
            }
        }
    }
}

/** Measures servers. One test runs at a time. */
object Measure {
    val news = News()
    var isRunning = false
        private set
    var done = 0
        private set
    var all = 0
        private set
    private val waiting = HashSet<String>()
    private class Check(val servers: List<Server>, val afterRefresh: Boolean)
    private val later = ArrayDeque<Check>()
    private val onIdle = ArrayList<() -> Unit>()
    private var test: ServerTest? = null

    fun isWaiting(server: Server) = server.key in waiting

    fun cancel() {
        later.clear()
        test?.cancel()
        test = null
    }

    /** A scheduled Android job must stay alive until its last queued check finishes. */
    fun whenIdle(done: () -> Unit) {
        if (isRunning) onIdle += done else done()
    }

    private fun next() {
        if (isRunning) return
        if (later.isNotEmpty()) {
            // A newer refresh can have replaced an entire queued list, even
            // with identical keys but different connection settings.
            val current = Store.subscriptions.flatMap { it.servers }.toHashSet()
            while (later.isNotEmpty()) {
                val check = later.removeFirst()
                val servers = check.servers.filter { it in current }
                if (servers.isNotEmpty()) return run(servers, check.afterRefresh)
            }
        }
        val finished = onIdle.toList()
        onIdle.clear()
        finished.forEach { it() }
    }

    /** The user wants to know. Behind the VPN of another app the servers may be silent, or seem slower than they are. */
    fun ask(main: MainActivity, servers: List<Server>) {
        if (servers.isNotEmpty() && Phone.isBehindOther()) main.say("Проверка идёт через другой VPN. Выключите его.")
        run(servers)
    }

    fun run(servers: List<Server>, afterRefresh: Boolean = false) {
        if (servers.isEmpty()) return
        if (isRunning) {
            later.addLast(Check(servers, afterRefresh))
            return
        }
        val mine = ServerTest()
        test = mine
        isRunning = true
        done = 0
        all = servers.size
        waiting += servers.map { it.key }
        val heard = HashSet<Server>()
        news.tell()
        val list = JSONArray(servers.map { it.json }).toString()
        // Many latency results can arrive within a single frame. Store each one immediately,
        // but only sort and redraw the list once per interval.
        var pending = false
        val redraw = Runnable {
            pending = false
            news.tell()
        }
        val listener = object : TestListener {
            override fun measured(index: Int, ms: Int) {
                Core.main.post {
                    if (test !== mine) return@post
                    val key = servers[index].key
                    Store.ms[key] = ms
                    waiting -= key
                    heard += servers[index]
                    done++
                    if (!pending) {
                        pending = true
                        Core.main.postDelayed(redraw, 100)
                    }
                }
            }
        }
        Core.background({
            mine.logTo(Core.engine)
            if (Phone.isBehindOther()) Core.engine.write("Включён VPN другого приложения, проверка задержки идёт через него")
            mine.latency(Phone, list, Core.TEST_ADDRESS, 5000, Core.mozilla, listener)
        }) { result ->
            Core.main.removeCallbacks(redraw)
            val completed = result.isSuccess && test === mine
            isRunning = false
            test = null
            waiting.clear()
            Store.save()
            news.tell()
            if (completed) {
                for (item in Store.subscriptions.toList()) Refresh.measured(item, item.servers.filter { it in heard }, afterRefresh)
            }
            next()
        }
    }
}
