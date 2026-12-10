package io.github.lgldsilva.jackui.tv.platform

import android.content.Context
import android.os.Build
import android.provider.Settings

/** Human labels the server shows on the approve page and in Sessions (it trims/caps them too). */
object DeviceNames {
    fun name(context: Context): String =
        Settings.Global
            .getString(context.contentResolver, Settings.Global.DEVICE_NAME)
            ?.takeIf { it.isNotBlank() }
            ?: Build.MODEL

    fun model(): String = "${Build.MANUFACTURER} ${Build.MODEL}".trim()
}
