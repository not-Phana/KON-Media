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
            ensureEngineReady(this@KonMediaApp)
        }
    }

    companion object {
        private const val TAG = "KonMediaApp"

        lateinit var instance: KonMediaApp
            private set

        private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val initLock = Any()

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
    }
}
