package com.konmedia.app.engine

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

data class AppUpdateInfo(
    val currentVersionName: String,
    val currentVersionCode: Long,
    val remoteVersionName: String,
    val remoteVersionCode: Long,
    val downloadUrl: String,
    val fallbackUrl: String,
    val expectedSize: Long,
    val sha256: String,
    val notes: String,
    val isUpdateAvailable: Boolean
)

/**
 * Self-updater for KON Media APKs hosted on the `apk` branch.
 * Reads `version.json` directly from GitHub raw CDN (no api.github.com quota,
 * cache-busted so new releases show up immediately on Wi-Fi and mobile data).
 */
object AppUpdater {
    private val VERSION_URLS = listOf(
        "https://raw.githubusercontent.com/not-Phana/KON-Media/apk/version.json",
        "https://github.com/not-Phana/KON-Media/raw/apk/version.json"
    )
    private const val FALLBACK_ARM64_URL =
        "https://github.com/not-Phana/KON-Media/raw/apk/KON-Media-arm64.apk"
    private const val FALLBACK_ARMV7_URL =
        "https://github.com/not-Phana/KON-Media/raw/apk/KON-Media-armv7.apk"
    private const val MIN_APK_BYTES = 5L * 1024L * 1024L
    private const val MAX_REDIRECTS = 8
    private const val USER_AGENT = "KON-Media-Updater/1.8"

    @Volatile
    var latestInfo: AppUpdateInfo? = null
        private set

    fun getInstalledVersion(ctx: Context): Pair<String, Long> {
        return runCatching {
            val info = ctx.packageManager.getPackageInfo(ctx.packageName, 0)
            val code = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                info.longVersionCode
            } else {
                @Suppress("DEPRECATION")
                info.versionCode.toLong()
            }
            (info.versionName ?: "1.0.0") to code
        }.getOrDefault("1.0.0" to 1L)
    }

    fun isArm64Device(): Boolean {
        return Build.SUPPORTED_ABIS.any { it.equals("arm64-v8a", ignoreCase = true) }
    }

    suspend fun checkForUpdate(ctx: Context): AppUpdateInfo = withContext(Dispatchers.IO) {
        val (localName, localCode) = getInstalledVersion(ctx)
        val arm64 = isArm64Device()
        var lastError: Throwable? = null
        val stamp = System.currentTimeMillis()

        for (baseUrl in VERSION_URLS) {
            var conn: HttpURLConnection? = null
            try {
                val url = "$baseUrl?t=$stamp"
                conn = openFollowingRedirects(url, connectTimeoutMs = 8_000, readTimeoutMs = 10_000)
                val body = conn.inputStream.bufferedReader().use { it.readText() }
                val json = JSONObject(body)

                val remoteCode = json.optLong("versionCode", 0L)
                val remoteName = json.optString("versionName", "").trim()
                if (remoteCode <= 0L && remoteName.isEmpty()) {
                    throw IllegalStateException("Invalid version manifest")
                }

                val primaryUrl = if (arm64) {
                    json.optString("arm64Url", FALLBACK_ARM64_URL).ifBlank { FALLBACK_ARM64_URL }
                } else {
                    json.optString("armv7Url", FALLBACK_ARMV7_URL).ifBlank { FALLBACK_ARMV7_URL }
                }
                val rawFallback = primaryUrl.replace(
                    "github.com/not-Phana/KON-Media/raw/apk/",
                    "raw.githubusercontent.com/not-Phana/KON-Media/apk/"
                )
                val expectedSize = if (arm64) {
                    json.optLong("arm64Size", 0L)
                } else {
                    json.optLong("armv7Size", 0L)
                }
                val sha256 = if (arm64) {
                    json.optString("arm64Sha256", "").trim().lowercase()
                } else {
                    json.optString("armv7Sha256", "").trim().lowercase()
                }
                val notes = json.optString("notes", "").trim()

                val isNewer = when {
                    remoteCode > localCode -> true
                    remoteCode == localCode && remoteName.isNotEmpty() -> compareVersions(remoteName, localName) > 0
                    remoteCode == 0L && remoteName.isNotEmpty() -> compareVersions(remoteName, localName) > 0
                    else -> false
                }

                val result = AppUpdateInfo(
                    currentVersionName = localName,
                    currentVersionCode = localCode,
                    remoteVersionName = remoteName.ifEmpty { "v$remoteCode" },
                    remoteVersionCode = remoteCode,
                    downloadUrl = primaryUrl,
                    fallbackUrl = if (rawFallback != primaryUrl) rawFallback else primaryUrl,
                    expectedSize = expectedSize,
                    sha256 = sha256,
                    notes = notes,
                    isUpdateAvailable = isNewer
                )
                latestInfo = result
                return@withContext result
            } catch (t: Throwable) {
                lastError = t
            } finally {
                runCatching { conn?.disconnect() }
            }
        }

        throw IllegalStateException(
            lastError?.message?.takeIf { it.isNotBlank() } ?: "Could not check for updates"
        )
    }

    suspend fun downloadUpdate(
        ctx: Context,
        info: AppUpdateInfo,
        onProgress: (pct: Int, downloadedBytes: Long, totalBytes: Long) -> Unit
    ): File = withContext(Dispatchers.IO) {
        val updatesDir = File(ctx.cacheDir, "updates").apply { mkdirs() }
        // Clean stale APKs from previous runs
        updatesDir.listFiles()?.forEach { runCatching { it.delete() } }

        val targetName = "kon-media-${info.remoteVersionName.replace(Regex("[^a-zA-Z0-9._-]"), "_")}.apk"
        val tmpFile = File(updatesDir, "$targetName.part")
        val finalFile = File(updatesDir, targetName)
        val urls = listOf(info.downloadUrl, info.fallbackUrl).distinct()
        var lastError: Throwable? = null

        for (url in urls) {
            var conn: HttpURLConnection? = null
            try {
                if (AppPrefs(ctx).wifiOnly && !MediaRepository.isOnWifi(ctx)) {
                    throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                }
                runCatching { tmpFile.delete() }
                conn = openFollowingRedirects(url, connectTimeoutMs = 12_000, readTimeoutMs = 45_000)
                val headerLength = conn.contentLengthLong
                val totalBytes = when {
                    headerLength > 0L -> headerLength
                    info.expectedSize > 0L -> info.expectedSize
                    else -> -1L
                }

                val digest = if (info.sha256.isNotEmpty()) MessageDigest.getInstance("SHA-256") else null
                var downloaded = 0L
                var lastEmitMs = 0L
                val buffer = ByteArray(128 * 1024)

                conn.inputStream.use { input ->
                    FileOutputStream(tmpFile).use { output ->
                        while (true) {
                            if (AppPrefs(ctx).wifiOnly && !MediaRepository.isOnWifi(ctx)) {
                                throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                            }
                            val read = input.read(buffer)
                            if (read <= 0) break
                            output.write(buffer, 0, read)
                            digest?.update(buffer, 0, read)
                            downloaded += read

                            val now = System.currentTimeMillis()
                            if (now - lastEmitMs >= 120L || (totalBytes > 0L && downloaded >= totalBytes)) {
                                lastEmitMs = now
                                val pct = if (totalBytes > 0L) {
                                    ((downloaded * 100L) / totalBytes).toInt().coerceIn(0, 100)
                                } else {
                                    -1
                                }
                                onProgress(pct, downloaded, totalBytes)
                            }
                        }
                        output.flush()
                    }
                }

                if (tmpFile.length() < MIN_APK_BYTES) {
                    throw IllegalStateException("Downloaded APK is incomplete (${tmpFile.length()} bytes)")
                }
                if (info.expectedSize > 0L && tmpFile.length() != info.expectedSize) {
                    throw IllegalStateException("APK size mismatch — please retry")
                }

                // Verify APK/ZIP header (PK\x03\x04)
                val magic = ByteArray(4)
                tmpFile.inputStream().use { it.read(magic) }
                if (magic[0] != 'P'.code.toByte() || magic[1] != 'K'.code.toByte()) {
                    throw IllegalStateException("Downloaded file is not a valid APK")
                }

                if (digest != null) {
                    val actualHash = digest.digest().joinToString("") { "%02x".format(it) }
                    if (!actualHash.equals(info.sha256, ignoreCase = true)) {
                        throw IllegalStateException("APK checksum mismatch — please retry")
                    }
                }

                if (finalFile.exists()) finalFile.delete()
                if (!tmpFile.renameTo(finalFile)) {
                    tmpFile.copyTo(finalFile, overwrite = true)
                    tmpFile.delete()
                }
                onProgress(100, finalFile.length(), finalFile.length())
                return@withContext finalFile
            } catch (t: Throwable) {
                lastError = t
                runCatching { tmpFile.delete() }
            } finally {
                runCatching { conn?.disconnect() }
            }
        }

        throw IllegalStateException(
            lastError?.message?.takeIf { it.isNotBlank() } ?: "Update download failed"
        )
    }

    /**
     * Launches Android's package installer for [apkFile].
     * Returns `true` if the installer started, or `false` if we first opened
     * the "Install unknown apps" permission screen for Android 8.0+.
     */
    fun installApk(activity: Activity, apkFile: File): Boolean {
        if (!apkFile.exists() || apkFile.length() < MIN_APK_BYTES) {
            throw IllegalStateException("Update file missing — please download again")
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O &&
            !activity.packageManager.canRequestPackageInstalls()
        ) {
            val settingsIntent = Intent(
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:${activity.packageName}")
            )
            activity.startActivity(settingsIntent)
            return false
        }

        val uri = FileProvider.getUriForFile(
            activity,
            "${activity.packageName}.fileprovider",
            apkFile
        )
        val installIntent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, "application/vnd.android.package-archive")
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        activity.startActivity(installIntent)
        return true
    }

    private fun openFollowingRedirects(
        startUrl: String,
        connectTimeoutMs: Int,
        readTimeoutMs: Int
    ): HttpURLConnection {
        var currentUrl = startUrl
        var redirects = 0
        while (true) {
            val conn = (URL(currentUrl).openConnection() as HttpURLConnection).apply {
                connectTimeout = connectTimeoutMs
                readTimeout = readTimeoutMs
                instanceFollowRedirects = false
                useCaches = false
                setRequestProperty("User-Agent", USER_AGENT)
                setRequestProperty("Cache-Control", "no-cache")
                setRequestProperty("Pragma", "no-cache")
            }
            val code = conn.responseCode
            if (code in 300..399 && redirects < MAX_REDIRECTS) {
                val loc = conn.getHeaderField("Location")
                conn.disconnect()
                if (loc.isNullOrBlank()) {
                    throw IllegalStateException("Redirect missing Location header")
                }
                currentUrl = URL(URL(currentUrl), loc).toString()
                redirects++
                continue
            }
            if (code !in 200..299) {
                conn.disconnect()
                throw IllegalStateException("Update server returned HTTP $code")
            }
            return conn
        }
    }

    private fun compareVersions(a: String, b: String): Int {
        val partsA = a.removePrefix("v").removePrefix("V").split('.', '-', '_').map { it.toIntOrNull() ?: 0 }
        val partsB = b.removePrefix("v").removePrefix("V").split('.', '-', '_').map { it.toIntOrNull() ?: 0 }
        val len = maxOf(partsA.size, partsB.size)
        for (i in 0 until len) {
            val va = partsA.getOrElse(i) { 0 }
            val vb = partsB.getOrElse(i) { 0 }
            if (va != vb) return va.compareTo(vb)
        }
        return 0
    }
}
