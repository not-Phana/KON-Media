package com.konmedia.app

import android.app.Application
import android.content.Context
import android.util.Log
import com.yausername.ffmpeg.FFmpeg
import com.yausername.youtubedl_android.YoutubeDL
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URL

class KonMediaApp : Application() {

    override fun onCreate() {
        super.onCreate()
        instance = this
        com.konmedia.app.engine.ImageCache.dataSaverEnabled =
            com.konmedia.app.engine.AppPrefs(this).dataSaver
        appScope.launch {
            if (ensureEngineReady(this@KonMediaApp)) {
                // Brief delay so initial UI/search gets full CPU & network immediately
                delay(2_000L)
                updateEngineIfStale(this@KonMediaApp, force = false)
            }
        }
    }

    companion object {
        private const val TAG = "KonMediaApp"
        private const val PREFS_NAME = "kon_engine"
        private const val KEY_LAST_UPDATE_MS = "last_ytdlp_update_ms"
        private const val UPDATE_INTERVAL_MS = 24L * 60L * 60L * 1000L
        private const val FORCE_UPDATE_COOLDOWN_MS = 60L * 60L * 1000L
        private const val DIRECT_YTDLP_URL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp"
        private const val MIN_YTDLP_BYTES = 1_000_000L
        private val TAG_VERSION_REGEX = Regex("""/releases/download/([^/]+)/""")

        lateinit var instance: KonMediaApp
            private set

        private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val initLock = Any()
        private val updateLock = Any()
        private val activeDownloads = java.util.concurrent.atomic.AtomicInteger(0)

        @Volatile
        private var ytdlInitialized = false

        @Volatile
        private var ffmpegInitialized = false

        private val _engineReady = MutableStateFlow(false)
        val engineReady: StateFlow<Boolean> = _engineReady.asStateFlow()

        private val _engineError = MutableStateFlow<String?>(null)
        val engineError: StateFlow<String?> = _engineError.asStateFlow()

        fun beginEngineUse() {
            activeDownloads.incrementAndGet()
        }

        fun endEngineUse() {
            if (activeDownloads.decrementAndGet() < 0) {
                activeDownloads.set(0)
            }
        }

        fun isFfmpegReady(): Boolean = ffmpegInitialized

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

        fun getEngineVersion(ctx: Context): String? {
            return runCatching {
                val appCtx = ctx.applicationContext
                if (!ytdlInitialized) {
                    val prefs = appCtx.getSharedPreferences("youtubedl-android", Context.MODE_PRIVATE)
                    return@runCatching prefs.getString("dlpVersionName", null)
                        ?: prefs.getString("dlpVersion", null)
                }
                YoutubeDL.getInstance().version(appCtx)
                    ?: YoutubeDL.getInstance().versionName(appCtx)
            }.getOrNull()?.takeIf { it.isNotBlank() }
        }

        /** Auto-update yt-dlp safely without stalling active downloads, repeating recent checks, or using mobile data under Wi-Fi only / Data Saver. */
        fun updateEngineIfStale(ctx: Context, force: Boolean = false): String? {
            val appCtx = ctx.applicationContext
            val appPrefs = com.konmedia.app.engine.AppPrefs(appCtx)
            val onWifi = com.konmedia.app.engine.MediaRepository.isOnWifi(appCtx)
            if (appPrefs.wifiOnly && !onWifi) {
                return null
            }
            if (!force && appPrefs.dataSaver && !onWifi) {
                return null
            }
            if (!ensureEngineReady(appCtx)) return null
            if (!force && activeDownloads.get() > 0) return null
            val prefs = appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            val lastMs = prefs.getLong(KEY_LAST_UPDATE_MS, 0L)
            val elapsed = System.currentTimeMillis() - lastMs
            if (!force && lastMs > 0L && elapsed < UPDATE_INTERVAL_MS) return null
            if (force && lastMs > 0L && elapsed < FORCE_UPDATE_COOLDOWN_MS) return null
            return runCatching { updateEngineReliable(appCtx) }.getOrNull()
        }

        /**
         * Update yt-dlp reliably on both Wi-Fi and mobile data:
         * 1) Resolve direct release redirect (zero api.github.com 403 rate-limit wait).
         * 2) Atomic sibling-file swap so a running download never reads a half-written zipapp.
         */
        fun updateEngineReliable(ctx: Context): String {
            val appCtx = ctx.applicationContext
            if (com.konmedia.app.engine.AppPrefs(appCtx).wifiOnly &&
                !com.konmedia.app.engine.MediaRepository.isOnWifi(appCtx)
            ) {
                throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
            }
            if (!ensureEngineReady(appCtx)) {
                throw IllegalStateException("Engine not ready")
            }
            synchronized(updateLock) {
                val prefs = appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                val beforeVer = getEngineVersion(appCtx)

                // Attempt 1: Direct release redirect (instant, zero api.github.com 403 rate-limit wait on Wi-Fi/cellular)
                val directResult = runCatching {
                    downloadLatestYtdlpDirect(appCtx, beforeVer)
                }
                if (directResult.isSuccess) {
                    prefs.edit().putLong(KEY_LAST_UPDATE_MS, System.currentTimeMillis()).apply()
                    return directResult.getOrThrow()
                }

                if (com.konmedia.app.engine.AppPrefs(appCtx).wifiOnly &&
                    !com.konmedia.app.engine.MediaRepository.isOnWifi(appCtx)
                ) {
                    throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                }

                // Attempt 2: Built-in YoutubeDLUpdater fallback
                val builtInResult = runCatching {
                    YoutubeDL.getInstance().updateYoutubeDL(appCtx, YoutubeDL.UpdateChannel.STABLE)
                }.getOrNull()

                if (builtInResult == YoutubeDL.UpdateStatus.DONE) {
                    prefs.edit().putLong(KEY_LAST_UPDATE_MS, System.currentTimeMillis()).apply()
                    val afterVer = getEngineVersion(appCtx)
                    return if (!afterVer.isNullOrBlank()) "Updated · $afterVer" else "Updated"
                }
                if (builtInResult == YoutubeDL.UpdateStatus.ALREADY_UP_TO_DATE) {
                    prefs.edit().putLong(KEY_LAST_UPDATE_MS, System.currentTimeMillis()).apply()
                    return if (!beforeVer.isNullOrBlank()) "Up to date · $beforeVer" else "Up to date"
                }

                throw directResult.exceptionOrNull() ?: IllegalStateException("Engine update failed")
            }
        }

        private fun downloadLatestYtdlpDirect(ctx: Context, currentVersion: String?): String {
            var currentUrl = DIRECT_YTDLP_URL
            var resolvedTag: String? = null
            var redirects = 0
            var conn: HttpURLConnection? = null
            val tmpFile = File(ctx.cacheDir, "ytdlp_update_${System.currentTimeMillis()}.tmp")

            try {
                while (true) {
                    val nextConn = (URL(currentUrl).openConnection() as HttpURLConnection).apply {
                        connectTimeout = 8_000
                        readTimeout = 20_000
                        instanceFollowRedirects = false
                        useCaches = false
                        setRequestProperty("User-Agent", "KON-Media-Android/1.12")
                        setRequestProperty("Cache-Control", "no-cache")
                    }
                    conn = nextConn
                    val code = nextConn.responseCode
                    if (code in 300..399 && redirects < 6) {
                        val loc = nextConn.getHeaderField("Location")
                        nextConn.disconnect()
                        if (loc.isNullOrBlank()) throw IllegalStateException("Update redirect failed")
                        val nextUrl = URL(URL(currentUrl), loc).toString()
                        if (resolvedTag == null) {
                            resolvedTag = TAG_VERSION_REGEX.find(nextUrl)?.groupValues?.getOrNull(1)
                        }
                        currentUrl = nextUrl
                        redirects++
                        continue
                    }
                    if (code !in 200..299) {
                        throw IllegalStateException("Update HTTP $code")
                    }
                    break
                }

                // If GitHub already resolved the exact same tag as installed, skip re-downloading the binary
                if (!resolvedTag.isNullOrBlank() && resolvedTag == currentVersion) {
                    return "Up to date · $resolvedTag"
                }

                if (com.konmedia.app.engine.AppPrefs(ctx).wifiOnly &&
                    !com.konmedia.app.engine.MediaRepository.isOnWifi(ctx)
                ) {
                    throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                }

                conn!!.inputStream.use { input ->
                    FileOutputStream(tmpFile).use { output ->
                        val buffer = ByteArray(64 * 1024)
                        while (true) {
                            if (com.konmedia.app.engine.AppPrefs(ctx).wifiOnly &&
                                !com.konmedia.app.engine.MediaRepository.isOnWifi(ctx)
                            ) {
                                throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                            }
                            val read = input.read(buffer)
                            if (read <= 0) break
                            output.write(buffer, 0, read)
                        }
                        output.flush()
                    }
                }

                if (tmpFile.length() < MIN_YTDLP_BYTES) {
                    throw IllegalStateException("Update file incomplete")
                }

                // Verify zipapp magic bytes (PK\x03\x04) or shebang (#!)
                val magic = ByteArray(4)
                tmpFile.inputStream().use { it.read(magic) }
                val isZip = magic[0] == 'P'.code.toByte() && magic[1] == 'K'.code.toByte()
                val isShebang = magic[0] == '#'.code.toByte() && magic[1] == '!'.code.toByte()
                if (!isZip && !isShebang) {
                    throw IllegalStateException("Invalid update file")
                }

                val targetFile = locateYtdlpBinary(ctx)
                val parent = targetFile.parentFile?.apply { mkdirs() }
                    ?: throw IllegalStateException("Update directory unavailable")
                val stagedFile = File(parent, "${targetFile.name}.new")
                val backup = File(parent, "${targetFile.name}.bak")
                runCatching { stagedFile.delete() }
                tmpFile.copyTo(stagedFile, overwrite = true)
                stagedFile.setReadable(true, false)
                stagedFile.setExecutable(true, false)

                try {
                    if (targetFile.exists()) {
                        runCatching { backup.delete() }
                        targetFile.copyTo(backup, overwrite = true)
                    }
                    // Atomic POSIX rename replaces the directory entry cleanly so running processes keep old inode
                    if (!stagedFile.renameTo(targetFile)) {
                        stagedFile.copyTo(targetFile, overwrite = true)
                        stagedFile.delete()
                    }
                    runCatching { backup.delete() }
                } catch (e: Throwable) {
                    runCatching { stagedFile.delete() }
                    if (backup.exists()) {
                        runCatching { backup.renameTo(targetFile) }
                    }
                    throw e
                }

                if (!resolvedTag.isNullOrBlank()) {
                    ctx.getSharedPreferences("youtubedl-android", Context.MODE_PRIVATE)
                        .edit()
                        .putString("dlpVersion", resolvedTag)
                        .putString("dlpVersionName", resolvedTag)
                        .apply()
                }

                return when {
                    !resolvedTag.isNullOrBlank() && resolvedTag == currentVersion -> "Up to date · $resolvedTag"
                    !resolvedTag.isNullOrBlank() -> "Updated · $resolvedTag"
                    else -> "Updated"
                }
            } finally {
                runCatching { conn?.disconnect() }
                runCatching { tmpFile.delete() }
            }
        }

        private fun locateYtdlpBinary(ctx: Context): File {
            val baseNoBackup = File(ctx.noBackupFilesDir, "youtubedl-android/yt-dlp/yt-dlp")
            if (baseNoBackup.exists() || baseNoBackup.parentFile?.exists() == true) {
                return baseNoBackup
            }
            val baseFiles = File(ctx.filesDir, "youtubedl-android/yt-dlp/yt-dlp")
            if (baseFiles.exists() || baseFiles.parentFile?.exists() == true) {
                return baseFiles
            }
            return baseNoBackup
        }
    }
}
