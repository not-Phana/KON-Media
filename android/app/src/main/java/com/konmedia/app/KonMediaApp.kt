package com.konmedia.app

import android.app.Application
import android.content.Context
import android.util.Log
import com.yausername.ffmpeg.FFmpeg
import com.yausername.youtubedl_android.YoutubeDL
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

class KonMediaApp : Application() {

    override fun onCreate() {
        super.onCreate()
        instance = this
        appScope.launch {
            if (ensureEngineReady(this@KonMediaApp)) {
                updateEngineIfStale(this@KonMediaApp, force = false)
            }
        }
    }

    companion object {
        private const val TAG = "KonMediaApp"
        private const val PREFS_NAME = "kon_engine"
        private const val KEY_LAST_UPDATE_MS = "last_ytdlp_update_ms"
        private const val UPDATE_INTERVAL_MS = 24L * 60L * 60L * 1000L

        lateinit var instance: KonMediaApp
            private set

        private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val initLock = Any()
        private val updateLock = Any()

        @Volatile
        private var ytdlInitialized = false

        @Volatile
        private var ffmpegInitialized = false

        private val _engineReady = MutableStateFlow(false)
        val engineReady: StateFlow<Boolean> = _engineReady.asStateFlow()

        private val _engineError = MutableStateFlow<String?>(null)
        val engineError: StateFlow<String?> = _engineError.asStateFlow()

        fun ensureEngineReady(ctx: Context): Boolean {
            if (ytdlInitialized && ffmpegInitialized) return true
            val appCtx = ctx.applicationContext
            synchronized(initLock) {
                if (ytdlInitialized && ffmpegInitialized) return true

                var err: String? = null
                if (!ytdlInitialized) {
                    try {
                        YoutubeDL.getInstance().init(appCtx)
                        ytdlInitialized = true
                    } catch (e: Throwable) {
                        Log.e(TAG, "YoutubeDL init failed", e)
                        err = e.message?.take(120) ?: "Engine init failed"
                    }
                }

                if (ytdlInitialized && !ffmpegInitialized) {
                    try {
                        FFmpeg.getInstance().init(appCtx)
                        ffmpegInitialized = true
                    } catch (e: Throwable) {
                        Log.w(TAG, "FFmpeg init failed", e)
                        err = e.message?.take(120) ?: "FFmpeg init failed"
                    }
                }

                _engineError.value = err
                _engineReady.value = ytdlInitialized
                return ytdlInitialized
            }
        }

        /** Auto-update the bundled yt-dlp (2025.11.12 in AAR) in the background at most once per 24h. */
        fun updateEngineIfStale(ctx: Context, force: Boolean = false): YoutubeDL.UpdateStatus? {
            val appCtx = ctx.applicationContext
            if (!ensureEngineReady(appCtx)) return null
            val prefs = appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            val lastMs = prefs.getLong(KEY_LAST_UPDATE_MS, 0L)
            val now = System.currentTimeMillis()
            if (!force && lastMs > 0L && now - lastMs < UPDATE_INTERVAL_MS) {
                return null
            }
            synchronized(updateLock) {
                val recheck = prefs.getLong(KEY_LAST_UPDATE_MS, 0L)
                if (!force && recheck > 0L && System.currentTimeMillis() - recheck < UPDATE_INTERVAL_MS) {
                    return null
                }
                return try {
                    val status = YoutubeDL.getInstance()
                        .updateYoutubeDL(appCtx, YoutubeDL.UpdateChannel.STABLE)
                    prefs.edit().putLong(KEY_LAST_UPDATE_MS, System.currentTimeMillis()).apply()
                    Log.i(TAG, "yt-dlp auto-update status: $status")
                    status
                } catch (e: Throwable) {
                    Log.w(TAG, "yt-dlp auto-update failed: ${e.message}")
                    null
                }
            }
        }

        fun markEngineUpdated(ctx: Context) {
            ctx.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putLong(KEY_LAST_UPDATE_MS, System.currentTimeMillis())
                .apply()
        }
    }
}
