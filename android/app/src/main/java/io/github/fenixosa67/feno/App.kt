// FenOsa · 2026-12-24 · GPL-3.0
package io.github.fenixosa67.feno

import android.annotation.SuppressLint
import android.annotation.TargetApi
import android.app.ActivityManager
import android.app.Application
import android.app.ApplicationExitInfo
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import io.github.fenixosa67.feno.core.mobile.Engine
import io.github.fenixosa67.feno.core.mobile.Mobile
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.Future

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        Core.open(this)
        Flags.load(this)
        Store.load(this)
        Endings.watch()
        Core.io.execute {
            runCatching { Updates.clean() }
            Endings.tell(this)
        }
        RefreshJob.plan(this)
        followNight(resources.configuration)
        // Later, because Android may be starting the service in this very moment.
        Core.main.postDelayed({ Tunnel.revive(this) }, 1500)
    }

    override fun onConfigurationChanged(now: Configuration) {
        super.onConfigurationChanged(now)
        followNight(now)
    }

    /**
     * The icon of the app is dark when the phone is. A launcher keeps the one that it has seen, though, until it hears that something about the app
     * has changed. So there is a part that does nothing but be on at night and off by day.
     */
    private fun followNight(now: Configuration) {
        if (Build.VERSION.SDK_INT < 26) return // the icon is an old one there, with one picture for all
        val isNight = now.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
        val wanted = if (isNight) PackageManager.COMPONENT_ENABLED_STATE_ENABLED else PackageManager.COMPONENT_ENABLED_STATE_DISABLED
        val part = ComponentName(this, Night::class.java)
        runCatching {
            if (packageManager.getComponentEnabledSetting(part) != wanted) packageManager.setComponentEnabledSetting(part, wanted, PackageManager.DONT_KILL_APP)
        }
    }
}

/** See [App.followNight]. */
class Night : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {}
}

/** Why Feno ended, for the journal: the user only sees that it is gone. */
object Endings {
    private val file get() = File(Core.app.filesDir, "ended.txt")

    /** Before Android 11 nobody else remembers a mistake of Feno itself. */
    fun watch() {
        val usual = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { thread, error ->
            runCatching {
                val causes = generateSequence(error) { it.cause }.take(3).joinToString(" ← ") { cause ->
                    "$cause " + cause.stackTrace.filter { "feno" in it.className }.take(3).joinToString(" ") { "${it.fileName}:${it.lineNumber}" }
                }
                file.writeText("${System.currentTimeMillis()} ${causes.replace('\n', ' ').take(900)}")
            }
            usual?.uncaughtException(thread, error)
        }
    }

    fun tell(context: Context) = runCatching {
        val clock = SimpleDateFormat("dd.MM HH:mm", Locale.ROOT)
        val mistake = file.takeIf { it.isFile }?.readText().orEmpty()
        file.delete()
        if (mistake.isNotEmpty()) {
            Core.engine.write("Feno закрылась из-за ошибки ${clock.format(Date(mistake.substringBefore(' ').toLongOrNull() ?: 0L))}: ${mistake.substringAfter(' ')}")
        }
        if (Build.VERSION.SDK_INT < 30) return@runCatching
        val manager = context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager
        val seen = System.currentTimeMillis() - 24 * 3600_000L
        for (end in manager.getHistoricalProcessExitReasons(null, 0, 5).filter { it.timestamp > seen }.reversed()) {
            val about = end.description.orEmpty().replace('\n', ' ').take(200)
            Core.engine.write("Feno закрывалась ${clock.format(Date(end.timestamp))}: ${reason(end)}${if (about.isEmpty()) "" else " ($about)"}")
        }
    }.let {}

    @TargetApi(30)
    private fun reason(end: ApplicationExitInfo) = when (end.reason) {
        ApplicationExitInfo.REASON_EXIT_SELF -> "сама, ${end.status}"
        ApplicationExitInfo.REASON_SIGNALED -> "её завершила система, сигнал ${end.status}"
        ApplicationExitInfo.REASON_LOW_MEMORY -> "телефону не хватило памяти"
        ApplicationExitInfo.REASON_CRASH, ApplicationExitInfo.REASON_CRASH_NATIVE, ApplicationExitInfo.REASON_INITIALIZATION_FAILURE -> "ошибка"
        ApplicationExitInfo.REASON_ANR -> "долго не отвечала"
        ApplicationExitInfo.REASON_PERMISSION_CHANGE -> "изменились разрешения"
        ApplicationExitInfo.REASON_USER_REQUESTED, ApplicationExitInfo.REASON_USER_STOPPED -> "её закрыли, обновили или остановили"
        else -> "система, причина ${end.reason}"
    }
}

/** What the parts of the app share: the engine and the threads. */
@SuppressLint("StaticFieldLeak")
object Core {
    lateinit var app: App
    val main = Handler(Looper.getMainLooper())
    val io: ExecutorService = Executors.newCachedThreadPool()
    private lateinit var ready: Future<Engine>

    /** The engine. Loading it takes a moment on an old phone, so the first call waits. */
    val engine: Engine get() = ready.get()

    /** The certificates of old phones have run out. */
    val mozilla = Build.VERSION.SDK_INT < 26

    const val TEST_ADDRESS = "http://cp.cloudflare.com/"

    fun open(app: App) {
        this.app = app
        Phone.open(app)
        ready = io.submit<Engine> {
            Mobile.setup(File(app.filesDir, "engine").path)
            Engine(Phone)
        }
    }

    /** Runs something in the background and hands the result to the main thread. */
    fun <T> background(work: () -> T, done: (Result<T>) -> Unit) = io.execute {
        val result = runCatching(work)
        main.post { done(result) }
    }

    /** A number for this phone alone, for providers that count devices. It does not give away the number of Android. */
    val deviceId: String by lazy {
        @SuppressLint("HardwareIds") val id = Settings.Secure.getString(app.contentResolver, Settings.Secure.ANDROID_ID).orEmpty()
        MessageDigest.getInstance("SHA-256").digest("Feno:$id".toByteArray()).take(16).joinToString("") { "%02x".format(it) }
    }

    fun headers(withDevice: Boolean): String = JSONObject().apply {
        put("User-Agent", "FenOsa/${BuildConfig.VERSION_NAME}")
        if (withDevice) {
            put("x-hwid", deviceId)
            put("x-device-os", "Android")
            put("x-ver-os", Build.VERSION.RELEASE)
            put("x-device-model", "${Build.MANUFACTURER} ${Build.MODEL}".filter { it in ' '..'~' })
        }
    }.toString()
}

/** A list of those who want to know. Calls come on the main thread. */
class News {
    private val listeners = LinkedHashSet<() -> Unit>()

    fun listen(listener: () -> Unit) {
        listeners += listener
    }

    fun forget(listener: () -> Unit) {
        listeners -= listener
    }

    fun tell() {
        for (listener in listeners.toList()) listener()
    }
}

/** 1 сервер, 2 сервера, 5 серверов. */
fun counted(count: Int, one: String, few: String, many: String): String {
    val word = when {
        count % 10 == 1 && count % 100 != 11 -> one
        count % 10 in 2..4 && count % 100 !in 12..14 -> few
        else -> many
    }
    return "$count $word"
}
