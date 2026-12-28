// FenOsa · 2026-12-28 · GPL-3.0
package io.github.fenixosa67.probe

import android.content.Intent
import android.net.VpnService
import android.os.ParcelFileDescriptor

/** The VPN of another app, which lets nothing through. It ends when the next VPN starts. */
class Other : VpnService() {
    private var tunnel: ParcelFileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, id: Int): Int {
        if (tunnel == null) tunnel = Builder().setSession("Other").addAddress("10.9.0.2", 32).addRoute("0.0.0.0", 0).establish()
        return START_NOT_STICKY
    }

    override fun onRevoke() = stopSelf()

    override fun onDestroy() {
        tunnel?.close()
        super.onDestroy()
    }
}
