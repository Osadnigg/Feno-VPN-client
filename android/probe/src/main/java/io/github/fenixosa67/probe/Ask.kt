// FenOsa · 2026-12-24 · GPL-3.0
package io.github.fenixosa67.probe

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.os.Bundle
import android.util.Log
import android.widget.TextView
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.HttpURLConnection
import java.net.InetSocketAddress
import java.net.URL
import kotlin.concurrent.thread

/** Opens the address of the intent and writes to the log how it went: "FenoProbe: <id> 200" or "FenoProbe: <id> no …". */
class Ask : Activity() {
    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        setContentView(TextView(this).apply { text = packageName })
        ask(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        ask(intent)
    }

    private fun ask(intent: Intent) {
        intent.getStringExtra("vpn")?.let { mark ->
            val isAllowed = VpnService.prepare(this) == null
            if (isAllowed) startService(Intent(this, Other::class.java))
            Log.i("FenoProbe", "$mark vpn " + if (isAllowed) "starts" else "is not allowed")
        }
        intent.getStringExtra("udp")?.let { mark -> thread { Log.i("FenoProbe", "$mark udp ${datagrams()}") } }
        val address = intent.getStringExtra("url") ?: return
        val id = intent.getStringExtra("id")
        thread {
            val answer = try {
                val connection = URL(address).openConnection() as HttpURLConnection
                connection.connectTimeout = 8000
                connection.readTimeout = 8000
                connection.useCaches = false
                connection.setRequestProperty("Connection", "close")
                connection.responseCode.toString()
            } catch (error: Exception) {
                "no $error"
            }
            Log.i("FenoProbe", "$id $answer")
        }
    }

    /** Sends 20 packets at once to where everything comes back, and counts those that do. */
    private fun datagrams(): Int = DatagramSocket().use { socket ->
        socket.soTimeout = 3000
        val there = InetSocketAddress("1.1.1.1", 7)
        var count = 0
        runCatching {
            repeat(20) { socket.send(DatagramPacket(ByteArray(600), 600, there)) }
            while (count < 20) {
                socket.receive(DatagramPacket(ByteArray(1500), 1500))
                count++
            }
        }
        count
    }
}
