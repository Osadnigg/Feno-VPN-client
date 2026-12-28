// FenOsa · 2026-12-24 · GPL-3.0
package io.github.fenixosa67.feno

import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.view.View
import android.widget.TextView
import io.github.fenixosa67.feno.core.mobile.ProgressListener
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.atomic.AtomicReference

/**
 * Offers a new version from GitHub: when the user opens Feno, and every six hours while it stays open. With the VPN on and Feno out of sight
 * a notification does it. Up to Android 11 the system asks once more before it installs. It takes only a package with the same key; the data stay.
 *
 * Android may close Feno in the middle of it: always for the update itself, and since Android 11 also when the user allows Feno to install apps. So
 * the wish for the update and the loaded file stay, and Feno goes on when it is opened again.
 */
@SuppressLint("StaticFieldLeak") // the screen is forgotten as soon as it is out of sight
object Updates {
    const val PLACE = "fenixosa67/Feno-VPN-client"
    private const val PAUSE = 6 * 3600_000L // between two looks, and after "Позже"
    private const val SOON = 10 * 60_000L // before it offers again what did not work out
    private const val TRIES = 3 // how often it goes on by itself
    private const val NOTE = 2
    private var isBusy = false
    private var isAsked = false // the user waits for the answer
    private var screen: MainActivity? = null // the one in sight
    private var offered: Pair<Sheet, Found>? = null // on the screen now
    private var waiting: Found? = null // found, but nobody was there to see it
    private var failed = 0L
    private var isLoading = false
    private var questioned = 0L // when Android began to ask the user
    private var question: Intent? = null // what Android asks, until there is an answer
    private var progress: Sheet? = null // what the user sees of the update that is going on
    private var allowing: Found? = null // the user is in the settings of Android to allow it
    @Volatile private var session = 0 // the installation that Android has got from this process

    private enum class Step { Loading, Stopped, Given } // given to Android, and there is no way back

    private class Found(val version: String, val address: String, val sha: String)

    /** The package for the processor of this phone; the one with all processors is much larger. */
    private fun fileName(): String {
        val kinds = listOf("arm64-v8a", "armeabi-v7a", "x86_64", "x86")
        val mine = Build.SUPPORTED_ABIS.firstOrNull { it in kinds }
        return if (mine == null) "Feno-android.apk" else "Feno-android-$mine.apk"
    }

    private fun isNewer(version: String): Boolean {
        fun parts(text: String): List<Int>? = text.split('.').map(String::toIntOrNull).takeIf { null !in it }?.filterNotNull()
        val theirs = parts(version) ?: return false
        val mine = parts(BuildConfig.VERSION_NAME) ?: return false
        for (i in 0 until maxOf(theirs.size, mine.size)) {
            val difference = theirs.getOrElse(i) { 0 } - mine.getOrElse(i) { 0 }
            if (difference != 0) return difference > 0
        }
        return false
    }

    private fun find(): Found? {
        val lines = Core.engine.latest(BuildConfig.RELEASES, Core.mozilla).lines()
        val tag = lines.first()
        val version = tag.removePrefix("v")
        if (!isNewer(version)) return null
        val sums = lines.drop(1).map { it.trim().split(Regex("\\s+\\*?")) }.filter { it.size == 2 }.associate { it[1] to it[0] }
        val name = listOf(fileName(), "Feno-android.apk").firstOrNull { it in sums } ?: return null // a release for computers only
        return Found(version, "${BuildConfig.RELEASES}/download/$tag/$name", sums.getValue(name))
    }

    private fun since(moment: Long): Long {
        val passed = System.currentTimeMillis() - moment
        return if (passed < 0) Long.MAX_VALUE else passed // the clock has been set back
    }

    /** The user has opened Feno or come back to it. Those who go in and out do not ask GitHub each time. */
    fun entered(main: MainActivity) {
        screen = main
        notes.cancel(NOTE)
        if (Store.wantedUpdate == BuildConfig.VERSION_NAME) {
            Store.wantedUpdate = ""
            Store.save()
            main.say("Feno обновлена до ${BuildConfig.VERSION_NAME}")
        }
        val found = waiting
        val allowed = allowing
        allowing = null
        when {
            allowed != null -> allow(main, allowed)
            question != null -> Core.main.postDelayed(::remind, 2500) // the answer may be on its way
            found != null -> offer(main, found)
            isWanted() || since(Store.checkedUpdates) > 5 * 60_000L -> look(asked = false)
        }
        watch()
    }

    /** The user has agreed to an update that is still to come. */
    private fun isWanted() = isNewer(Store.wantedUpdate)

    /** What is left of older updates. */
    fun clean() {
        for (file in Core.app.cacheDir.listFiles().orEmpty()) {
            val name = file.name
            if (name.startsWith("update") && name.endsWith(".apk") && !isNewer(name.removeSurrounding("update-", ".apk"))) file.delete()
        }
    }

    private fun fileOf(version: String) = File(Core.app.cacheDir, "update-$version.apk")

    fun left(main: MainActivity) {
        if (screen === main) screen = null
    }

    /** The screen is gone for good, for instance to come back with other colours. */
    fun closed(main: MainActivity) {
        if (progress?.activity === main) show(null)
        val (sheet, found) = offered?.takeIf { it.first.activity === main } ?: return
        offered = null
        waiting = found
        sheet.setOnDismissListener(null)
        runCatching { sheet.dismiss() }
    }

    /** Looks at the clock while Feno is in sight or the VPN is on. */
    fun watch() {
        failed = 0L
        Core.main.removeCallbacks(tick)
        Core.main.postDelayed(tick, 60_000L)
    }

    private val tick = object : Runnable {
        override fun run() {
            if (screen == null && !Link.isUp) return
            if (since(Store.checkedUpdates) >= PAUSE && since(failed) >= 15 * 60_000L) look(asked = false)
            Core.main.postDelayed(this, 60_000L)
        }
    }

    /** Without being [asked] it does not speak of problems, and leaves the user alone for a while after "Позже". */
    fun look(asked: Boolean) {
        if (isLoading && asked) screen?.say("Обновление уже загружается.")
        if (offered != null || isLoading || question != null && !asked) return
        if (!asked && (since(questioned) < 2 * 60_000L || !isWanted() && since(Store.laterUpdates) < PAUSE)) return
        if (asked) {
            isAsked = true
            screen?.say("Проверяем…")
        }
        if (isBusy) return
        isBusy = true
        val goesOn = !asked && isWanted() && Store.updateTries < TRIES && screen != null
        if (goesOn) screen?.let { show(Sheet(it, "Обновление Feno продолжается").apply { say("Проверяем загруженный файл…") }) }
        Core.background(::find) { result ->
            isBusy = false
            if (goesOn) show(null)
            val isAnswer = isAsked
            isAsked = false
            val main = screen
            if (result.isFailure) {
                failed = System.currentTimeMillis()
                if (goesOn) tryLater()
                if (isAnswer || goesOn) main?.say("Не удалось проверить обновления. Проверьте интернет.")
                return@background
            }
            Store.checkedUpdates = System.currentTimeMillis()
            Store.save()
            val found = result.getOrNull()
            waiting = found
            when {
                found == null -> {
                    if (goesOn) tryLater()
                    if (isAnswer) main?.say("У вас последняя версия.")
                }
                main != null && isWanted() && Store.updateTries < TRIES && !main.isFinishing -> {
                    waiting = null
                    allow(main, found)
                }
                main != null -> offer(main, found)
                Link.isUp -> note("Доступна Feno ${found.version}", "Нажмите, чтобы обновить. Подписки и настройки сохранятся.")
            }
        }
    }

    private fun offer(main: MainActivity, found: Found) {
        if (offered != null || main.isFinishing) return
        waiting = null
        val sheet = Sheet(main, "Доступна Feno ${found.version}")
        offered = sheet to found
        sheet.say("Загрузить обновление с GitHub? Подписки и настройки сохранятся, соединение на время прервётся.")
        sheet.say("В конце Feno закроется, чтобы обновиться. Откройте её снова, и это будет уже новая версия.")
        var isYes = false
        sheet.answers("Обновить", "Позже") {
            isYes = true
            sheet.dismiss()
            Store.wantedUpdate = found.version
            Store.updateTries = 0
            allow(main, found)
        }
        sheet.setOnDismissListener {
            offered = null
            if (!isYes) putOff()
        }
        sheet.show()
    }

    private fun mayInstall() = Build.VERSION.SDK_INT < 26 || runCatching { Core.app.packageManager.canRequestPackageInstalls() }.getOrDefault(true)

    /** Before the first update the user has to let Feno install apps. It is better to say so than to let Android stop half way. */
    private fun allow(main: MainActivity, found: Found) {
        Store.updateTries++
        Store.save()
        Core.io.execute { Core.engine.write("Обновление до ${found.version}, попытка ${Store.updateTries}") }
        if (mayInstall()) return load(main, found)
        val page = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${main.packageName}"))
        if (page.resolveActivity(main.packageManager) == null) return load(main, found) // Android asks by itself
        val sheet = Sheet(main, "Разрешите Feno обновляться")
        sheet.say("Откроются настройки Android. Включите там установку приложений для Feno и вернитесь назад.")
        sheet.say("Android может при этом закрыть Feno. Просто откройте её снова, и обновление продолжится само.")
        var isGoing = false
        sheet.answers("Открыть настройки", "Позже") {
            isGoing = true
            sheet.dismiss()
            allowing = found
            if (runCatching { main.startActivity(page) }.isFailure) {
                allowing = null
                load(main, found)
            }
        }
        sheet.setOnDismissListener { if (!isGoing) putOff() }
        sheet.show()
    }

    /** The user does not want it now. */
    private fun putOff() {
        Store.wantedUpdate = ""
        later(System.currentTimeMillis())
    }

    /** It did not work out. Feno offers it again soon, but not at once. */
    private fun tryLater() {
        Store.wantedUpdate = ""
        later(System.currentTimeMillis() - PAUSE + SOON)
    }

    private fun later(moment: Long) {
        Store.laterUpdates = moment
        Store.save()
    }

    private val notes get() = Core.app.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager

    private fun note(title: String, text: String, action: PendingIntent = Tunnel.window(Core.app)) {
        val builder = if (Build.VERSION.SDK_INT >= 26) {
            notes.createNotificationChannel(NotificationChannel("updates", "Обновления", NotificationManager.IMPORTANCE_DEFAULT))
            Notification.Builder(Core.app, "updates")
        } else {
            @Suppress("DEPRECATION") Notification.Builder(Core.app)
        }
        builder.setSmallIcon(R.drawable.ic_feno).setColor(0xff114fda.toInt()).setContentTitle(title).setContentText(text)
            .setStyle(Notification.BigTextStyle().bigText(text)).setContentIntent(action).setAutoCancel(true)
        runCatching { notes.notify(NOTE, builder.build()) }
    }

    /** Android wants to ask the user. Its question may come up only while Feno is in sight; otherwise a notification leads there. */
    fun ask(question: Intent) {
        show(null)
        questioned = System.currentTimeMillis()
        this.question = question
        val main = screen
        if (main != null && runCatching { main.startActivity(question) }.isSuccess) return
        val flags = PendingIntent.FLAG_UPDATE_CURRENT or if (Build.VERSION.SDK_INT >= 23) PendingIntent.FLAG_IMMUTABLE else 0
        val action = PendingIntent.getActivity(Core.app, 3, Intent(question).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK), flags)
        note("Обновление Feno загружено", "Нажмите, чтобы установить.", action)
    }

    /** The user has opened Feno anew instead of answering Android. Its question has left the screen then, but still waits. */
    private fun remind() {
        val main = screen ?: return
        val left = question ?: return
        if (progress != null || offered != null || isLoading || main.isFinishing) return
        val installer = Core.app.packageManager.packageInstaller
        if (runCatching { installer.getSessionInfo(session) }.getOrNull() == null) {
            question = null
            return
        }
        val sheet = Sheet(main, "Обновление Feno ждёт вашего согласия")
        sheet.say("Новая версия уже загружена. Нажмите «Продолжить», и Android спросит ещё раз, обновить ли Feno.")
        sheet.answers("Продолжить", "Позже") { ask(left) }
        sheet.setOnDismissListener {
            progress = null
            question = null
            val id = session
            session = -1
            runCatching { installer.abandonSession(id) }
            putOff()
        }
        show(sheet)
    }

    /** Android closes an app to update it, and does not open it again. */
    fun installed() = note("Feno обновлена до ${BuildConfig.VERSION_NAME}", "Подписки и настройки на месте. Нажмите, чтобы открыть.")

    /** One window for the whole update, whatever it is doing. */
    private fun show(sheet: Sheet?) {
        progress?.let {
            it.setOnDismissListener(null)
            runCatching { it.dismiss() } // its screen may be gone
        }
        progress = sheet
        sheet?.show()
    }

    private fun load(main: MainActivity, found: Found) {
        isLoading = true
        question = null
        val step = AtomicReference(Step.Loading)
        val sheet = Sheet(main, "Загрузка Feno ${found.version}…")
        val status: TextView = sheet.say("0 МБ")
        val cancel = Kit(main).button("Отмена") { sheet.dismiss() }
        sheet.finish(cancel.at(top = 10))
        sheet.setOnDismissListener { step.compareAndSet(Step.Loading, Step.Stopped) }
        show(sheet)
        val file = fileOf(found.version)
        var told = 0L
        val listener = ProgressListener { done, all ->
            val now = System.currentTimeMillis()
            if (now - told > 200) {
                told = now
                Core.main.post { status.text = String.format(russian, "%.0f из %.0f МБ", done / 1e6, all / 1e6) }
            }
            step.get() != Step.Stopped
        }
        Core.background({
            if (!isWhole(file, found.sha)) Core.engine.download(found.address, file.path, found.sha, Core.mozilla, listener)
            if (step.compareAndSet(Step.Loading, Step.Given)) {
                Core.main.post {
                    sheet.name("Устанавливаем Feno ${found.version}")
                    status.text = if (Build.VERSION.SDK_INT >= 31) "Сейчас Feno закроется и обновится. Откройте её через несколько секунд, и это будет уже новая версия."
                    else "Android спросит, обновить ли Feno. Согласитесь, и она закроется и обновится. Потом откройте её снова."
                    cancel.visibility = View.GONE
                }
                Thread.sleep(3000) // time to read it
                install(main.applicationContext, file)
            }
        }) { result ->
            isLoading = false
            if (step.get() == Step.Stopped) {
                show(null)
                putOff()
            } else if (result.isSuccess) {
                questioned = System.currentTimeMillis() // Android has the file and closes Feno, or asks
            } else {
                show(null)
                tryLater()
                val problem = result.exceptionOrNull()?.message.orEmpty()
                Core.io.execute { Core.engine.write("Обновление: $problem") }
                screen?.let { Sheet.tell(it, "Не удалось обновить Feno", "Проверьте интернет и свободное место. Текущая версия сохранена.") }
            }
        }
    }

    private fun isWhole(file: File, sha: String): Boolean {
        if (!file.isFile) return false
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val buffer = ByteArray(128 shl 10)
            while (true) {
                val count = input.read(buffer)
                if (count < 0) break
                digest.update(buffer, 0, count)
            }
        }
        return digest.digest().joinToString("") { "%02x".format(it) }.equals(sha, ignoreCase = true)
    }

    private fun install(context: Context, file: File) {
        val installer = context.packageManager.packageInstaller
        session = -1
        for (old in installer.mySessions) runCatching { installer.abandonSession(old.sessionId) } // of an update that Android never finished
        val settings = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply { setAppPackageName(context.packageName) }
        if (Build.VERSION.SDK_INT >= 31) settings.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        val id = installer.createSession(settings)
        session = id
        installer.openSession(id).use { session ->
            session.openWrite("feno", 0, file.length()).use { out ->
                file.inputStream().use { it.copyTo(out) }
                session.fsync(out)
            }
            val answer = Intent(context, InstallResult::class.java)
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0
            session.commit(PendingIntent.getBroadcast(context, id, answer, flags).intentSender)
        }
    }

    /** How the installation [id] went, when it is not the new version that hears of it. */
    fun ended(id: Int, status: Int, about: String) {
        if (session != 0 && id != session) return // an older one that has made room for this
        question = null
        show(null)
        if (status == PackageInstaller.STATUS_FAILURE_ABORTED) return tryLater() // the user, or the phone for them
        if (status == PackageInstaller.STATUS_SUCCESS) return
        val reason = when (status) {
            PackageInstaller.STATUS_FAILURE_STORAGE -> "На телефоне не хватает места."
            PackageInstaller.STATUS_FAILURE_BLOCKED -> "Установку запретила защита телефона."
            PackageInstaller.STATUS_FAILURE_CONFLICT, PackageInstaller.STATUS_FAILURE_INCOMPATIBLE, PackageInstaller.STATUS_FAILURE_INVALID -> "Телефон не принял файл обновления."
            else -> "Android не объяснил причину."
        }
        fileOf(Store.wantedUpdate).delete()
        tryLater()
        Core.io.execute { Core.engine.write("Обновление: Android не установил его, $status $about") }
        val main = screen ?: return
        Sheet(main, "Android не установил обновление").apply {
            say("$reason Текущая версия работает как раньше. Новую можно скачать с GitHub и установить самому, подписки и настройки сохранятся.")
            answers("Открыть GitHub", "Закрыть") {
                dismiss()
                main.browse("https://github.com/$PLACE/releases/latest")
            }
            show()
        }
    }
}

/** Android answers here: first that it wants to ask the user, then how it went. */
class InstallResult : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val question = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT) ?: return
                Updates.ask(question)
            }
            else -> Updates.ended(intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, 0), status, intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE).orEmpty())
        }
    }
}
