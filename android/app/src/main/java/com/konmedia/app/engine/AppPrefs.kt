package com.konmedia.app.engine

import android.content.Context

class AppPrefs(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    var defaultQuality: String
        get() = prefs.getString(KEY_DEFAULT_QUALITY, DEFAULT_QUALITY) ?: DEFAULT_QUALITY
        set(value) {
            val normalized = if (value in VALID_QUALITIES) value else DEFAULT_QUALITY
            prefs.edit().putString(KEY_DEFAULT_QUALITY, normalized).apply()
        }

    var wifiOnly: Boolean
        get() = prefs.getBoolean(KEY_WIFI_ONLY, false)
        set(value) {
            prefs.edit().putBoolean(KEY_WIFI_ONLY, value).apply()
        }

    var dataSaver: Boolean
        get() = if (prefs.contains(KEY_DATA_SAVER)) {
            prefs.getBoolean(KEY_DATA_SAVER, false)
        } else {
            !MediaRepository.isOnWifi(appContext)
        }
        set(value) {
            prefs.edit().putBoolean(KEY_DATA_SAVER, value).apply()
        }

    private val appContext = context.applicationContext

    companion object {
        private const val PREFS_NAME = "kon_media_prefs"
        private const val KEY_DEFAULT_QUALITY = "default_quality"
        private const val KEY_WIFI_ONLY = "wifi_only"
        private const val KEY_DATA_SAVER = "data_saver"
        const val DEFAULT_QUALITY = "720"
        private val VALID_QUALITIES = setOf("720", "1080", "480", "360", "best", "audio_m4a", "audio_mp3")
    }
}
