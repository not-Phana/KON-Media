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
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

data class AppDeltaInfo(
    val fromVersionCode: Long,
    val fromSha256: String,
    val url: String,
    val fallbackUrl: String,
    val size: Long,
    val sha256: String
)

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
    val isUpdateAvailable: Boolean,
    val matchedDelta: AppDeltaInfo? = null
) {
    val activeDownloadSize: Long
        get() = matchedDelta?.size?.takeIf { it > 0L } ?: expectedSize

    val isDeltaUpdate: Boolean
        get() = matchedDelta != null
}

/**
 * Self-updater for KON Media APKs hosted on the `apk` branch.
 *
 * When a matching KONP v1 binary delta patch exists for the currently installed APK,
 * downloads ONLY the changed bytes (~90%+ smaller than the full APK), reconstructs the
 * exact signed target APK locally from `applicationInfo.sourceDir`, verifies the full
 * SHA-256 checksum, and launches the standard Android installer.
 * Automatically falls back to the full APK if no matching delta exists or patching fails.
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
    private const val USER_AGENT = "KON-Media-Updater/1.20"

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
                val rawFallback = toRawFallbackUrl(primaryUrl)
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

                val matchedDelta = if (isNewer) {
                    val deltasJson = json.optJSONArray(if (arm64) "arm64Deltas" else "armv7Deltas")
                    findMatchingDelta(ctx, deltasJson, expectedSize)
                } else {
                    null
                }

                val result = AppUpdateInfo(
                    currentVersionName = localName,
                    currentVersionCode = localCode,
                    remoteVersionName = remoteName.ifEmpty { "v$remoteCode" },
                    remoteVersionCode = remoteCode,
                    downloadUrl = primaryUrl,
                    fallbackUrl = rawFallback,
                    expectedSize = expectedSize,
                    sha256 = sha256,
                    notes = notes,
                    isUpdateAvailable = isNewer,
                    matchedDelta = matchedDelta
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

    private fun findMatchingDelta(
        ctx: Context,
        deltasJson: JSONArray?,
        fullApkSize: Long
    ): AppDeltaInfo? {
        if (deltasJson == null || deltasJson.length() == 0) return null
        val baseApkPath = ctx.applicationInfo?.sourceDir ?: return null
        val baseApk = File(baseApkPath)
        if (!baseApk.exists() || !baseApk.canRead()) return null

        val installedHash = runCatching { DeltaPatcher.sha256Hex(baseApk).lowercase() }.getOrNull()
            ?: return null

        var best: AppDeltaInfo? = null
        for (i in 0 until deltasJson.length()) {
            val obj = deltasJson.optJSONObject(i) ?: continue
            val fromSha = obj.optString("fromSha256", "").trim().lowercase()
            val url = obj.optString("url", "").trim()
            val size = obj.optLong("size", 0L)
            val deltaSha = obj.optString("sha256", "").trim().lowercase()
            val fromCode = obj.optLong("fromVersionCode", 0L)

            if (fromSha.isEmpty() || url.isEmpty() || size <= 0L) continue
            if (fromSha != installedHash) continue
            // Only use a delta if it is meaningfully smaller than the full APK
            if (fullApkSize > 0L && size >= fullApkSize) continue

            val candidate = AppDeltaInfo(
                fromVersionCode = fromCode,
                fromSha256 = fromSha,
                url = url,
                fallbackUrl = toRawFallbackUrl(url),
                size = size,
                sha256 = deltaSha
            )
            if (best == null || candidate.size < best.size) {
                best = candidate
            }
        }
        return best
    }

    private fun toRawFallbackUrl(primaryUrl: String): String {
        val raw = primaryUrl.replace(
            "github.com/not-Phana/KON-Media/raw/apk/",
            "raw.githubusercontent.com/not-Phana/KON-Media/apk/"
        )
        return if (raw != primaryUrl) raw else primaryUrl
    }

    suspend fun downloadUpdate(
        ctx: Context,
        info: AppUpdateInfo,
        onProgress: (pct: Int, downloadedBytes: Long, totalBytes: Long) -> Unit,
        onStatus: ((String) -> Unit)? = null
    ): File = withContext(Dispatchers.IO) {
        val updatesDir = File(ctx.cacheDir, "updates").apply { mkdirs() }
        // Clean stale APKs and patches from previous runs
        updatesDir.listFiles()?.forEach { runCatching { it.delete() } }

        val safeVer = info.remoteVersionName.replace(Regex("[^a-zA-Z0-9._-]"), "_")
        val targetName = "kon-media-$safeVer.apk"
        val tmpApk = File(updatesDir, "$targetName.part")
        val finalApk = File(updatesDir, targetName)

        // 1. Try compact binary delta patch first when available for this installed APK
        val delta = info.matchedDelta
        if (delta != null) {
            val deltaFile = File(updatesDir, "kon-media-$safeVer.delta")
            try {
                val baseApk = File(ctx.applicationInfo.sourceDir)
                downloadFileVerified(
                    ctx = ctx,
                    urls = listOf(delta.url, delta.fallbackUrl).distinct(),
                    destFile = deltaFile,
                    expectedSize = delta.size,
                    expectedSha256 = delta.sha256,
                    onProgress = onProgress
                )
                onStatus?.invoke("Applying patch…")
                onProgress(-1, deltaFile.length(), deltaFile.length())
                runCatching { tmpApk.delete() }
                DeltaPatcher.apply(baseApk, deltaFile, tmpApk) { patchPct ->
                    onProgress(patchPct, tmpApk.length(), info.expectedSize)
                }
                verifyApkFile(tmpApk, info.expectedSize, info.sha256)
                finalizeFile(tmpApk, finalApk)
                runCatching { deltaFile.delete() }
                onProgress(100, finalApk.length(), finalApk.length())
                return@withContext finalApk
            } catch (t: Throwable) {
                runCatching { deltaFile.delete() }
                runCatching { tmpApk.delete() }
                // Never bypass Wi-Fi-only by falling back
                if (t.message?.contains("Wi-Fi only", ignoreCase = true) == true) {
                    throw t
                }
                onStatus?.invoke("Switching to full update…")
            }
        }

        // 2. Full APK download (fallback when no delta matches or patch verification fails)
        downloadFileVerified(
            ctx = ctx,
            urls = listOf(info.downloadUrl, info.fallbackUrl).distinct(),
            destFile = tmpApk,
            expectedSize = info.expectedSize,
            expectedSha256 = info.sha256,
            onProgress = onProgress
        )
        verifyApkFile(tmpApk, info.expectedSize, info.sha256)
        finalizeFile(tmpApk, finalApk)
        onProgress(100, finalApk.length(), finalApk.length())
        finalApk
    }

    private fun downloadFileVerified(
        ctx: Context,
        urls: List<String>,
        destFile: File,
        expectedSize: Long,
        expectedSha256: String,
        onProgress: (pct: Int, downloadedBytes: Long, totalBytes: Long) -> Unit
    ) {
        var lastError: Throwable? = null
        for (url in urls) {
            var conn: HttpURLConnection? = null
            try {
                if (AppPrefs(ctx).wifiOnly && !MediaRepository.isOnWifi(ctx)) {
                    throw IllegalStateException("Wi-Fi only — connect to Wi-Fi")
                }
                runCatching { destFile.delete() }
                conn = openFollowingRedirects(url, connectTimeoutMs = 12_000, readTimeoutMs = 45_000)
                val headerLength = conn.contentLengthLong
                val totalBytes = when {
                    headerLength > 0L -> headerLength
                    expectedSize > 0L -> expectedSize
                    else -> -1L
                }

                val digest = if (expectedSha256.isNotEmpty()) MessageDigest.getInstance("SHA-256") else null
                var downloaded = 0L
                var lastEmitMs = 0L
                val buffer = ByteArray(128 * 1024)

                conn.inputStream.use { input ->
                    FileOutputStream(destFile).use { output ->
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

                if (expectedSize > 0L && destFile.length() != expectedSize) {
                    throw IllegalStateException("Update size mismatch — please retry")
                }
                if (digest != null) {
                    val actualHash = digest.digest().joinToString("") { "%02x".format(it) }
                    if (!actualHash.equals(expectedSha256, ignoreCase = true)) {
                        throw IllegalStateException("Update checksum mismatch — please retry")
                    }
                }
                return
            } catch (t: Throwable) {
                lastError = t
                runCatching { destFile.delete() }
                if (t.message?.contains("Wi-Fi only", ignoreCase = true) == true) {
                    throw t
                }
            } finally {
                runCatching { conn?.disconnect() }
            }
        }

        throw IllegalStateException(
            lastError?.message?.takeIf { it.isNotBlank() } ?: "Update download failed"
        )
    }

    private fun verifyApkFile(apkFile: File, expectedSize: Long, expectedSha256: String) {
        if (apkFile.length() < MIN_APK_BYTES) {
            throw IllegalStateException("Downloaded APK is incomplete (${apkFile.length()} bytes)")
        }
        if (expectedSize > 0L && apkFile.length() != expectedSize) {
            throw IllegalStateException("APK size mismatch — please retry")
        }
        val magic = ByteArray(4)
        apkFile.inputStream().use { it.read(magic) }
        if (magic[0] != 'P'.code.toByte() || magic[1] != 'K'.code.toByte()) {
            throw IllegalStateException("Downloaded file is not a valid APK")
        }
        if (expectedSha256.isNotEmpty()) {
            val actualHash = DeltaPatcher.sha256Hex(apkFile)
            if (!actualHash.equals(expectedSha256, ignoreCase = true)) {
                throw IllegalStateException("APK checksum mismatch — please retry")
            }
        }
    }

    private fun finalizeFile(tmpFile: File, finalFile: File) {
        if (finalFile.exists()) finalFile.delete()
        if (!tmpFile.renameTo(finalFile)) {
            tmpFile.copyTo(finalFile, overwrite = true)
            tmpFile.delete()
        }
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
