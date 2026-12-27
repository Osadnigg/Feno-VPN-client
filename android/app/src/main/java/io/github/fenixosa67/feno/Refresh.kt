// FenOsa · 2026-12-24 · GPL-3.0
package io.github.fenixosa67.feno

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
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
        Core.background({ JSONObject(Core.engine.fetchSubscription(address, headers, Core.mozilla)) }) { result ->
            busy -= item.id
            val answer = result.getOrNull()
            val problem = answer?.optString("error") ?: "Не удалось загрузить подписку. Проверьте сеть и ссылку."
            var changed = emptyList<Server>()
            if (answer != null && item in Store.subscriptions) {
                if (problem.isEmpty()) changed = take(item, answer, silent) else if (answer.optBoolean("hasNotes")) {
                    note(item, answer)
                    Store.save()
                }
            }
            news.tell()
            done(problem.ifEmpty { null })
            Measure.run(changed)
        }
    }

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
        for (server in changed) Store.ms -= server.key // measured in the words from before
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
     * If the provider does not tell them this time, what is known stays.
     */
    private fun words(item: Subscription, answer: JSONObject, silent: Set<String>): JSONArray {
        val list = answer.optJSONArray("servers")?.objects() ?: emptyList()
        val isAlone = answer.optBoolean("isAlone")
        val saved = item.servers.groupBy { it.fullName }
        val fresh = list.groupBy { it.optString("name") }
        item.hasOtherWords = list.any { it.has("other") } || isAlone && item.hasOtherWords
        return JSONArray(list.map { server ->
            val other = server.remove("other") as? JSONObject
            val name = server.optString("name")
            val old = saved[name]?.singleOrNull()?.takeIf { fresh[name]?.size == 1 } ?: return@map server
            if (other == null) return@map if (isAlone && old.isInOtherWords) old.json else server
            val isSilent = old.key in silent || Store.ms[old.key] == 0
            // Not yet tried in other words: what comes first is the better choice.
            if (!isSilent && !old.isInOtherWords) return@map server
            listOf(server, other).first { it.optString("from").isNotEmpty() == (old.isInOtherWords != isSilent) }
        })
    }

    private val tried = HashMap<Int, Long>()

    /** Some servers do not answer: tries the other words for them, if there are any. Not more often than once an hour. */
    fun tryOtherWords(item: Subscription, silent: List<Server>) {
        val now = android.os.SystemClock.elapsedRealtime()
        if (silent.isEmpty() || !item.hasOtherWords || isBusy(item) || now - (tried[item.id] ?: -HOUR) < HOUR) return
        tried[item.id] = now
        load(item, silent.map { it.key }.toSet()) { problem -> if (problem != null) tried -= item.id }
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
    override fun onStartJob(parameters: JobParameters): Boolean {
        val due = Store.subscriptions.filter(Refresh::isDue)
        if (due.isEmpty()) return false
        var left = due.size
        for (item in due) Refresh.load(item) { if (--left == 0) jobFinished(parameters, false) }
        return true
    }

    override fun onStopJob(parameters: JobParameters) = true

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
    private var test: ServerTest? = null

    fun isWaiting(server: Server) = server.key in waiting

    fun cancel() {
        test?.cancel()
    }

    fun run(servers: List<Server>) {
        if (isRunning || servers.isEmpty()) return
        val mine = ServerTest()
        test = mine
        isRunning = true
        done = 0
        all = servers.size
        waiting += servers.map { it.key }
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
                    done++
                    if (!pending) {
                        pending = true
                        Core.main.postDelayed(redraw, 100)
                    }
                }
            }
        }
        Core.background({ mine.latency(Phone, list, Core.TEST_ADDRESS, 5000, Core.mozilla, listener) }) {
            Core.main.removeCallbacks(redraw)
            isRunning = false
            test = null
            waiting.clear()
            Store.save()
            news.tell()
            val measured = servers.map { it.key }.toSet()
            for (item in Store.subscriptions.toList()) Refresh.tryOtherWords(item, item.servers.filter { it.key in measured && Store.ms[it.key] == 0 })
        }
    }
}
