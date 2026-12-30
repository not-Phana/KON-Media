package com.konmedia.app.engine

import android.content.ContentValues
import android.content.Context
import android.media.MediaScannerConnection
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import android.webkit.MimeTypeMap
import com.konmedia.app.KonMediaApp
import com.yausername.youtubedl_android.YoutubeDL
import com.yausername.youtubedl_android.YoutubeDLRequest
import com.yausername.youtubedl_android.mapper.VideoFormat
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.RandomAccessFile
import java.net.HttpURLConnection
import java.net.SocketTimeoutException
import java.net.URL
import java.net.URLDecoder
import java.net.UnknownHostException
import java.util.Collections
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicLong
import javax.net.ssl.SSLException

object MediaRepository {

    const val PUBLIC_FOLDER_NAME = "KON Media"

    private const val BEST_MP4_SELECTOR =
        "bestvideo[vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[ext=mp4]+bestaudio[ext=m4a]/bestvideo+bestaudio/best[ext=mp4]/best"

    private const val PARALLEL_HTTP_PARTS = 6
    private const val PARALLEL_HTTP_MIN_BYTES = 1L * 1024L * 1024L
    private const val STREAM_BUFFER_BYTES = 512 * 1024

    private val DIRECT_DOWNLOAD_EXTS = setOf(
        "mp4", "webm", "mkv", "mov", "mp3", "m4a", "wav", "ogg", "flac", "aac"
    )
    private val DIRECT_STREAM_EXTS = DIRECT_DOWNLOAD_EXTS + setOf("m3u8", "mpd")
    private val AUDIO_EXTS = setOf("mp3", "m4a", "wav", "ogg", "flac", "aac", "opus")
    private val IGNORED_EXTENSIONS = setOf("part", "ytdl", "temp", "tmp", "jpg", "jpeg", "png", "webp", "json", "description", "srt", "vtt")
    private val YOUTUBE_ID_REGEX = Regex("""^[A-Za-z0-9_-]{11}$""")
    private val SPEED_REGEX = Regex("""\bat\s+([0-9.]+\s*[KMGTP]?i?B/s)""", RegexOption.IGNORE_CASE)
    private val PROGRESS_PCT_REGEX = Regex("""(\d+(?:\.\d+)?)%""")
    private val ETA_REGEX = Regex("""\bETA\s+(\d+:\d+(?::\d+)?)""", RegexOption.IGNORE_CASE)
    private val UNSAFE_FILE_CHARS = Regex("""[\\/:*?"<>|\x00-\x1F]+""")

    const val WIFI_WAIT_LABEL = "Waiting for Wi-Fi"

    private val cancelledJobs: MutableSet<String> = Collections.newSetFromMap(ConcurrentHashMap())
    private val pausedJobs: MutableSet<String> = Collections.newSetFromMap(ConcurrentHashMap())
    private val wifiBlockedJobs: MutableSet<String> = Collections.newSetFromMap(ConcurrentHashMap())
    private val activeProcessIds = ConcurrentHashMap<String, String>()
    private val activeHttpConnections = ConcurrentHashMap<String, CopyOnWriteArrayList<HttpURLConnection>>()

    private const val SEARCH_CACHE_TTL_MS = 5 * 60 * 1000L
    private const val SEARCH_CACHE_MAX = 40
    private val searchCache = LinkedHashMap<String, Pair<Long, List<SearchResult>>>(32, 0.75f, true)

    fun instantMediaInfoFromResult(item: SearchResult): MediaInfo = MediaInfo(
        id = item.id,
        title = item.title,
        uploader = item.uploader,
        durationSec = item.durationSec,
        thumbnailUrl = item.thumbnailUrl,
        url = item.url,
        formats = defaultFormatOptions()
    )

    suspend fun search(context: Context, query: String, limit: Int = 12): List<SearchResult> =
        withContext(Dispatchers.IO) {
            val cleanQuery = query.trim()
            if (cleanQuery.isEmpty()) return@withContext emptyList()
            val clampedLimit = limit.coerceIn(1, 25)
            val cacheKey = "${cleanQuery.lowercase(Locale.US)}|$clampedLimit"

            // 1. Instant in-memory cache (0 ms)
            synchronized(searchCache) {
                val cached = searchCache[cacheKey]
                if (cached != null && System.currentTimeMillis() - cached.first < SEARCH_CACHE_TTL_MS) {
                    return@withContext cached.second
                }
            }

            // 2. Fast native YouTube InnerTube HTTP search (~300–700 ms, no Python/FFmpeg startup!)
            val fastResults = runCatching { searchInnerTube(cleanQuery, clampedLimit) }
                .getOrDefault(emptyList())
            if (fastResults.isNotEmpty()) {
                putSearchCache(cacheKey, fastResults)
                return@withContext fastResults
            }

            // 3. Fallback to on-device yt-dlp search if InnerTube is blocked/empty
            ensureReady(context)

            val request = YoutubeDLRequest("ytsearch${clampedLimit}:$cleanQuery").apply {
                addOption("--dump-json")
                addOption("--flat-playlist")
                addOption("--no-warnings")
            }

            val response = YoutubeDL.getInstance().execute(request)
            val output = response.out.orEmpty()
            val results = ArrayList<SearchResult>(clampedLimit)

            for (rawLine in output.lineSequence()) {
                val line = rawLine.trim()
                if (!line.startsWith("{")) continue
                val obj = runCatching { JSONObject(line) }.getOrNull() ?: continue
                val id = obj.optString("id").trim()
                if (id.isEmpty()) continue

                val title = obj.optString("title").trim().ifEmpty { "Untitled" }
                val uploader = obj.optString("uploader").trim()
                    .ifEmpty { obj.optString("channel").trim() }
                    .ifEmpty { obj.optString("uploader_id").trim() }

                val rawDuration = obj.optDouble("duration", 0.0)
                val durationSec = if (rawDuration.isFinite() && rawDuration > 0.0) rawDuration.toLong() else 0L

                val rawThumb = obj.optString("thumbnail").trim().ifEmpty {
                    val thumbs = obj.optJSONArray("thumbnails")
                    if (thumbs != null && thumbs.length() > 0) {
                        thumbs.optJSONObject(thumbs.length() - 1)?.optString("url")?.trim().orEmpty()
                    } else {
                        ""
                    }
                }
                val thumbUrl = normalizeThumbnail(rawThumb.ifEmpty { null }, id)

                val pageUrl = obj.optString("webpage_url").trim()
                    .ifEmpty { obj.optString("url").trim() }
                    .let { candidate ->
                        when {
                            candidate.startsWith("http://") || candidate.startsWith("https://") -> candidate
                            YOUTUBE_ID_REGEX.matches(id) -> "https://www.youtube.com/watch?v=$id"
                            else -> "https://www.youtube.com/watch?v=$id"
                        }
                    }

                results.add(
                    SearchResult(
                        id = id,
                        title = title,
                        uploader = uploader,
                        durationSec = durationSec,
                        thumbnailUrl = thumbUrl,
                        url = pageUrl
                    )
                )
            }

            if (results.isNotEmpty()) {
                putSearchCache(cacheKey, results)
            }
            results
        }

    private fun putSearchCache(key: String, results: List<SearchResult>) {
        synchronized(searchCache) {
            searchCache[key] = System.currentTimeMillis() to results
            while (searchCache.size > SEARCH_CACHE_MAX) {
                val oldestKey = searchCache.keys.firstOrNull() ?: break
                searchCache.remove(oldestKey)
            }
        }
    }

    private fun searchInnerTube(query: String, limit: Int): List<SearchResult> {
        val body = JSONObject().apply {
            put(
                "context",
                JSONObject().put(
                    "client",
                    JSONObject()
                        .put("clientName", "WEB")
                        .put("clientVersion", "2.20261201.00.00")
                        .put("hl", "en")
                        .put("gl", "US")
                )
            )
            put("query", query)
        }.toString().toByteArray(Charsets.UTF_8)

        val conn = (URL("https://www.youtube.com/youtubei/v1/search?prettyPrint=false").openConnection() as HttpURLConnection).apply {
            requestMethod = "POST"
            doOutput = true
            connectTimeout = 5_000
            readTimeout = 7_000
            setRequestProperty("Content-Type", "application/json; charset=UTF-8")
            setRequestProperty(
                "User-Agent",
                "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
            )
            setRequestProperty("Accept-Language", "en-US,en;q=0.9")
        }

        val jsonText = try {
            conn.outputStream.use { it.write(body) }
            if (conn.responseCode !in 200..299) return emptyList()
            conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
        } finally {
            conn.disconnect()
        }

        val root = JSONObject(jsonText)
        val out = ArrayList<SearchResult>(limit)
        val seenIds = HashSet<String>(limit)
        collectVideoRenderers(root, out, seenIds, limit)
        return out
    }

    private fun collectVideoRenderers(
        node: Any?,
        out: MutableList<SearchResult>,
        seenIds: MutableSet<String>,
        limit: Int
    ) {
        if (out.size >= limit || node == null) return
        when (node) {
            is JSONObject -> {
                val vr = node.optJSONObject("videoRenderer")
                if (vr != null) {
                    val id = vr.optString("videoId").trim()
                    if (id.isNotEmpty() && seenIds.add(id)) {
                        val title = extractRunsText(vr.optJSONObject("title")).ifEmpty { "Untitled" }
                        val uploader = extractRunsText(vr.optJSONObject("ownerText"))
                            .ifEmpty { extractRunsText(vr.optJSONObject("longBylineText")) }
                            .ifEmpty { extractRunsText(vr.optJSONObject("shortBylineText")) }
                        val durText = vr.optJSONObject("lengthText")?.optString("simpleText")?.trim().orEmpty()
                        val thumbs = vr.optJSONObject("thumbnail")?.optJSONArray("thumbnails")
                        val rawThumb = if (thumbs != null && thumbs.length() > 0) {
                            thumbs.optJSONObject(thumbs.length() - 1)?.optString("url")?.trim().orEmpty()
                        } else {
                            ""
                        }
                        var officialArtist = false
                        var verified = false
                        val badges = vr.optJSONArray("ownerBadges")
                        if (badges != null) {
                            for (bi in 0 until badges.length()) {
                                val tip = badges.optJSONObject(bi)
                                    ?.optJSONObject("metadataBadgeRenderer")
                                    ?.optString("tooltip")
                                    .orEmpty()
                                    .lowercase(Locale.US)
                                if ("official artist" in tip) officialArtist = true
                                if ("verified" in tip) verified = true
                            }
                        }
                        out.add(
                            SearchResult(
                                id = id,
                                title = title,
                                uploader = uploader,
                                durationSec = parseDurationText(durText),
                                thumbnailUrl = normalizeThumbnail(rawThumb.ifEmpty { null }, id),
                                url = "https://www.youtube.com/watch?v=$id",
                                officialArtist = officialArtist,
                                verified = verified
                            )
                        )
                    }
                    return
                }
                val keys = node.keys()
                while (keys.hasNext() && out.size < limit) {
                    val k = keys.next()
                    collectVideoRenderers(node.opt(k), out, seenIds, limit)
                }
            }
            is org.json.JSONArray -> {
                for (i in 0 until node.length()) {
                    if (out.size >= limit) break
                    collectVideoRenderers(node.opt(i), out, seenIds, limit)
                }
            }
        }
    }

    private fun extractRunsText(obj: JSONObject?): String {
        if (obj == null) return ""
        val runs = obj.optJSONArray("runs")
        if (runs != null && runs.length() > 0) {
            val sb = StringBuilder()
            for (i in 0 until runs.length()) {
                sb.append(runs.optJSONObject(i)?.optString("text").orEmpty())
            }
            val joined = sb.toString().trim()
            if (joined.isNotEmpty()) return joined
        }
        return obj.optString("simpleText").trim()
    }

    private fun parseDurationText(raw: String): Long {
        if (raw.isBlank()) return 0L
        val parts = raw.split(":").mapNotNull { it.trim().toLongOrNull() }
        return when (parts.size) {
            2 -> parts[0] * 60L + parts[1]
            3 -> parts[0] * 3600L + parts[1] * 60L + parts[2]
            else -> 0L
        }
    }

    private fun defaultFormatOptions(): List<FormatOption> = listOf(
        FormatOption("best", "Best MP4", "mp4", false, BEST_MP4_SELECTOR, 0),
        FormatOption("1080", "1080p MP4", "mp4", false, heightSelector(1080), 1080),
        FormatOption("720", "720p MP4", "mp4", false, heightSelector(720), 720),
        FormatOption("480", "480p MP4", "mp4", false, heightSelector(480), 480),
        FormatOption("360", "360p MP4", "mp4", false, heightSelector(360), 360),
        FormatOption("audio_mp3", "Audio MP3", "mp3", true, "bestaudio/best", 0),
        FormatOption("audio_m4a", "Audio M4A", "m4a", true, "bestaudio[ext=m4a]/bestaudio/best", 0)
    )

    private fun heightSelector(h: Int): String =
        "bestvideo[height<=${h}][vcodec^=avc1]+bestaudio[acodec^=mp4a]/" +
            "bestvideo[height<=${h}][ext=mp4]+bestaudio[ext=m4a]/" +
            "bestvideo[height<=${h}]+bestaudio/" +
            "best[height<=${h}][ext=mp4]/best[height<=${h}]/best"

    private fun fetchYouTubeOEmbed(url: String): MediaInfo? {
        val ytId = extractYouTubeId(url) ?: return null
        val encoded = java.net.URLEncoder.encode(url, "UTF-8")
        val conn = (URL("https://www.youtube.com/oembed?url=$encoded&format=json").openConnection() as HttpURLConnection).apply {
            connectTimeout = 3_000
            readTimeout = 4_000
            setRequestProperty("User-Agent", "Mozilla/5.0")
        }
        val text = try {
            if (conn.responseCode !in 200..299) return null
            conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
        } finally {
            conn.disconnect()
        }
        val obj = JSONObject(text)
        val title = obj.optString("title").trim().ifEmpty { return null }
        val uploader = obj.optString("author_name").trim()
        val thumb = obj.optString("thumbnail_url").trim().ifEmpty { null }
        return MediaInfo(
            id = ytId,
            title = title,
            uploader = uploader,
            durationSec = 0L,
            thumbnailUrl = normalizeThumbnail(thumb, ytId),
            url = url,
            formats = defaultFormatOptions()
        )
    }

    private fun extractYouTubeId(url: String): String? {
        val regex = Regex("""(?:youtu\.be/|youtube\.com/(?:watch\?.*v=|shorts/|embed/|live/)|music\.youtube\.com/watch\?.*v=)([A-Za-z0-9_-]{11})""")
        return regex.find(url)?.groupValues?.getOrNull(1)
    }

    fun audioMp3Format(): FormatOption =
        FormatOption("audio_mp3", "Audio MP3", "mp3", true, "bestaudio/best", 0)

    private fun spotifyAudioFormats(): List<FormatOption> = listOf(
        FormatOption("audio_mp3", "Audio MP3", "mp3", true, "bestaudio/best", 0),
        FormatOption("audio_m4a", "Audio M4A", "m4a", true, "bestaudio[ext=m4a]/bestaudio/best", 0)
    )

    suspend fun resolveSpotifyRef(url: String): SpotifyRef = withContext(Dispatchers.IO) {
        val cleanUrl = extractFirstUrl(url) ?: SpotifyResolver.normalizeSpotifyInput(url)
        SpotifyResolver.resolveSpotifyRef(cleanUrl)
    }

    suspend fun expandSpotifyCollection(url: String): SpotifyCollection = withContext(Dispatchers.IO) {
        val cleanUrl = extractFirstUrl(url) ?: SpotifyResolver.normalizeSpotifyInput(url)
        SpotifyResolver.fetchCollection(cleanUrl)
    }

    suspend fun analyze(context: Context, url: String): MediaInfo = withContext(Dispatchers.IO) {
        val cleanUrl = extractFirstUrl(url) ?: SpotifyResolver.normalizeSpotifyInput(url)
        requireHttpUrl(cleanUrl)

        if (SpotifyResolver.isSpotifyUrl(cleanUrl)) {
            val match = SpotifyResolver.matchTrack(cleanUrl, "") { q, lim ->
                search(context, q, lim)
            }
            val title = SpotifyResolver.formatDisplayTitle(match.track.artist, match.track.title)
                .ifBlank { match.matchedTitle }
            val canonUrl = SpotifyResolver.parseSpotifyRef(cleanUrl)?.canonicalUrl ?: cleanUrl
            return@withContext MediaInfo(
                id = match.track.id.ifBlank { match.matchedId },
                title = title,
                uploader = match.track.artist.ifBlank { match.uploader },
                durationSec = if (match.track.durationSec > 0L) match.track.durationSec else match.durationSec,
                thumbnailUrl = match.track.thumbnailUrl,
                url = canonUrl,
                formats = spotifyAudioFormats()
            )
        }

        val directExt = getUrlExtension(cleanUrl)
        if (directExt != null && directExt in DIRECT_DOWNLOAD_EXTS) {
            return@withContext buildDirectMediaInfo(cleanUrl, directExt)
        }

        // Fast path for YouTube URLs (~200 ms via oEmbed instead of ~10s Python startup!)
        val fastYt = runCatching { fetchYouTubeOEmbed(cleanUrl) }.getOrNull()
        if (fastYt != null) {
            return@withContext fastYt
        }

        ensureReady(context)

        val request = YoutubeDLRequest(cleanUrl).apply {
            addOption("--no-playlist")
            addOption("--no-warnings")
        }
        val info = YoutubeDL.getInstance().getInfo(request)

        val id = info.id?.takeIf { it.isNotBlank() } ?: Integer.toHexString(cleanUrl.hashCode())
        val title = info.title?.trim()?.takeIf { it.isNotEmpty() } ?: guessTitleFromUrl(cleanUrl)
        val uploader = info.uploader?.trim().orEmpty()
        val durationSec = info.duration.toLong().coerceAtLeast(0L)
        val thumbnailUrl = normalizeThumbnail(info.thumbnail, id)
        val formats = buildFormatOptions(info.formats.orEmpty())

        MediaInfo(
            id = id,
            title = title,
            uploader = uploader,
            durationSec = durationSec,
            thumbnailUrl = thumbnailUrl,
            url = cleanUrl,
            formats = formats
        )
    }

    suspend fun resolveStreamUrl(
        context: Context,
        url: String,
        isAudio: Boolean = false,
        dataSaver: Boolean = AppPrefs(context).dataSaver
    ): Pair<String, String> = withContext(Dispatchers.IO) {
        val rawClean = extractFirstUrl(url) ?: SpotifyResolver.normalizeSpotifyInput(url)
        requireHttpUrl(rawClean)

        var cleanUrl = rawClean
        var effectiveAudio = isAudio
        var overrideTitle: String? = null
        if (SpotifyResolver.isSpotifyUrl(rawClean)) {
            val match = SpotifyResolver.matchTrack(rawClean, "") { q, lim ->
                search(context, q, lim)
            }
            cleanUrl = match.matchedUrl
            effectiveAudio = true
            overrideTitle = SpotifyResolver.formatDisplayTitle(match.track.artist, match.track.title)
                .ifBlank { match.matchedTitle }
        }

        val directExt = getUrlExtension(cleanUrl)
        if (directExt != null && directExt in DIRECT_STREAM_EXTS) {
            return@withContext (overrideTitle ?: guessTitleFromUrl(cleanUrl)) to cleanUrl
        }

        ensureReady(context)

        val selector = when {
            effectiveAudio && dataSaver ->
                "worstaudio[abr>=48][ext=m4a]/bestaudio[abr<=64][ext=m4a]/bestaudio[abr<=70]/bestaudio/best"
            effectiveAudio ->
                "bestaudio[ext=m4a]/bestaudio/best"
            dataSaver ->
                "best[height<=360][ext=mp4][vcodec^=avc1]/best[height<=360][ext=mp4]/best[height<=480][ext=mp4]/best"
            else ->
                "best[ext=mp4][vcodec^=avc1]/best[ext=mp4]/best[protocol^=m3u8]/best"
        }

        val ytdlpCacheDir = File(context.applicationContext.cacheDir, "ytdlp_cache").apply { mkdirs() }
        val isYt = extractYouTubeId(cleanUrl) != null ||
            cleanUrl.contains("youtube.com", ignoreCase = true) ||
            cleanUrl.contains("youtu.be", ignoreCase = true)

        val request = YoutubeDLRequest(cleanUrl).apply {
            addOption("--no-playlist")
            addOption("--no-warnings")
            addOption("--cache-dir", ytdlpCacheDir.absolutePath)
            addOption("--socket-timeout", "10")
            if (isYt) {
                addOption("--extractor-args", "youtube:player_client=default,ios_producer,-visionos")
            }
            addOption("-f", selector)
        }

        val info = YoutubeDL.getInstance().getInfo(request)
        val title = overrideTitle ?: info.title?.trim()?.takeIf { it.isNotEmpty() } ?: "Stream"

        val directUrl = info.url?.trim()?.takeIf { it.startsWith("http") }
            ?: pickPlayableFormatUrl(info.formats.orEmpty(), effectiveAudio)
            ?: throw IllegalStateException("Stream unavailable")

        title to directUrl
    }

    suspend fun download(
        context: Context,
        job: DownloadJob,
        onProgress: (DownloadJob) -> Unit
    ): DownloadJob = withContext(Dispatchers.IO) {
        val appCtx = context.applicationContext
        cancelledJobs.remove(job.id)
        pausedJobs.remove(job.id)
        wifiBlockedJobs.remove(job.id)
        val tmpDir = resolveJobTempDir(appCtx, job.id)
        var latestProgress = job.progress.coerceIn(0f, 99f)
        var finalStatus: DownloadStatus? = null
        fun pausedState(): DownloadJob = job.copy(
            status = DownloadStatus.PAUSED,
            progress = latestProgress,
            speedText = if (job.id in wifiBlockedJobs) WIFI_WAIT_LABEL else "",
            etaText = "",
            error = null
        )
        val emitProgress: (DownloadJob) -> Unit = { state ->
            if (state.status == DownloadStatus.DOWNLOADING || state.status == DownloadStatus.MERGING) {
                latestProgress = maxOf(latestProgress, state.progress.coerceIn(0f, 99.5f))
                if (!isStopped(job.id)) {
                    onProgress(state.copy(progress = latestProgress))
                }
            } else {
                onProgress(state)
            }
        }
        try {
            val isResume = job.progress > 0f && hasResumableTemp(appCtx, job.id)
            if (!isResume && tmpDir.exists()) {
                tmpDir.deleteRecursively()
            }
            tmpDir.mkdirs()

            if (checkWifiBlocked(appCtx, job.id)) {
                return@withContext pausedState()
            }
            if (isPaused(job.id)) {
                return@withContext pausedState()
            }
            if (isCancelled(job.id)) {
                return@withContext job.copy(
                    status = DownloadStatus.CANCELLED,
                    speedText = "",
                    etaText = "",
                    error = null
                )
            }

            var activeJob = job
            val startState = activeJob.copy(
                status = DownloadStatus.DOWNLOADING,
                progress = latestProgress,
                speedText = when {
                    isResume -> "Resuming…"
                    SpotifyResolver.isSpotifyUrl(activeJob.url) -> "Matching exact song…"
                    else -> ""
                },
                etaText = "",
                error = null
            )
            emitProgress(startState)

            // Lazily match Spotify tracks to ranked verified YouTube audio candidates (cache hit = 0ms)
            val spotifyBackups = mutableListOf<String>()
            if (SpotifyResolver.isSpotifyUrl(activeJob.url)) {
                val match = SpotifyResolver.matchTrack(activeJob.url, activeJob.title) { q, lim ->
                    search(appCtx, q, lim)
                }
                if (checkWifiBlocked(appCtx, job.id) || isPaused(job.id)) {
                    return@withContext pausedState()
                }
                if (isCancelled(job.id)) {
                    return@withContext job.copy(
                        status = DownloadStatus.CANCELLED,
                        speedText = "",
                        etaText = "",
                        error = null
                    )
                }
                val cleanTitle = SpotifyResolver.formatDisplayTitle(match.track.artist, match.track.title)
                    .ifBlank { activeJob.title }
                val effectiveFormat = if (activeJob.format.isAudio) activeJob.format else audioMp3Format()
                activeJob = activeJob.copy(
                    url = match.matchedUrl,
                    title = if (activeJob.title.startsWith("http", ignoreCase = true) || activeJob.title.startsWith("spotify:", ignoreCase = true) || activeJob.title.isBlank()) cleanTitle else activeJob.title,
                    format = effectiveFormat,
                    thumbnailUrl = activeJob.thumbnailUrl ?: match.track.thumbnailUrl
                )
                match.candidates.forEach { c ->
                    if (c.url.isNotBlank() && c.url != match.matchedUrl) {
                        spotifyBackups.add(c.url)
                    }
                }
                emitProgress(
                    job.copy(
                        title = activeJob.title,
                        format = activeJob.format,
                        thumbnailUrl = activeJob.thumbnailUrl,
                        status = DownloadStatus.DOWNLOADING,
                        progress = latestProgress,
                        speedText = "Fetching audio…",
                        etaText = "",
                        error = null
                    )
                )
            }

            val directExt = getUrlExtension(activeJob.url)
            val downloadedFile: File? = if (directExt != null && directExt in DIRECT_DOWNLOAD_EXTS) {
                downloadDirectHttp(appCtx, activeJob, tmpDir, directExt, isResume, emitProgress)
            } else {
                var resultFile: File? = null
                var lastErr: Throwable? = null
                val attemptUrls = (listOf(activeJob.url) + spotifyBackups).take(4)
                for ((idx, candUrl) in attemptUrls.withIndex()) {
                    if (checkWifiBlocked(appCtx, job.id) || isStopped(job.id)) break
                    if (idx > 0) {
                        latestProgress = 0f
                        tmpDir.listFiles()?.forEach { runCatching { it.deleteRecursively() } }
                        emitProgress(
                            job.copy(
                                title = activeJob.title,
                                format = activeJob.format,
                                thumbnailUrl = activeJob.thumbnailUrl,
                                status = DownloadStatus.DOWNLOADING,
                                progress = 0f,
                                speedText = "Trying backup match ${idx + 1}/${attemptUrls.size}…",
                                etaText = "",
                                error = null
                            )
                        )
                    }
                    try {
                        val candJob = activeJob.copy(url = candUrl)
                        resultFile = downloadWithYoutubeDl(appCtx, candJob, tmpDir, isResume && idx == 0, emitProgress)
                        if (resultFile != null) break
                    } catch (ce: CancellationException) {
                        throw ce
                    } catch (t: Throwable) {
                        if (checkWifiBlocked(appCtx, job.id) || isStopped(job.id) || t is YoutubeDL.CanceledException) throw t
                        lastErr = t
                        val msgLow = t.message.orEmpty().lowercase(Locale.US)
                        val isVideoSpecific = "unavailable" in msgLow ||
                            "not available" in msgLow ||
                            "private video" in msgLow ||
                            "removed" in msgLow ||
                            "deleted" in msgLow ||
                            "region" in msgLow ||
                            "copyright" in msgLow ||
                            "age" in msgLow ||
                            "drm" in msgLow ||
                            "403" in msgLow ||
                            "forbidden" in msgLow ||
                            "404" in msgLow ||
                            "sign in" in msgLow ||
                            "bot" in msgLow ||
                            "members-only" in msgLow ||
                            "requested format" in msgLow ||
                            "no video formats" in msgLow ||
                            "empty" in msgLow
                        if (!isVideoSpecific) break
                    }
                }
                if (resultFile == null && lastErr != null && !checkWifiBlocked(appCtx, job.id) && !isStopped(job.id)) {
                    throw lastErr
                }
                resultFile
            }

            currentCoroutineContext().ensureActive()
            if (checkWifiBlocked(appCtx, job.id) || isPaused(job.id)) {
                return@withContext pausedState()
            }
            if (isCancelled(job.id)) {
                return@withContext job.copy(
                    status = DownloadStatus.CANCELLED,
                    speedText = "",
                    etaText = "",
                    error = null
                )
            }

            if (downloadedFile == null || !downloadedFile.exists() || downloadedFile.length() <= 0L) {
                throw IllegalStateException("File missing after download")
            }

            val finalExt = downloadedFile.extension.lowercase(Locale.US).ifEmpty { activeJob.format.ext.lowercase(Locale.US) }
            val displayName = buildSafeFilename(activeJob.title, finalExt)
            val mimeType = resolveMimeType(finalExt, activeJob.format.isAudio)

            emitProgress(
                job.copy(
                    title = activeJob.title,
                    format = activeJob.format,
                    thumbnailUrl = activeJob.thumbnailUrl,
                    status = DownloadStatus.MERGING,
                    progress = maxOf(latestProgress, 99f),
                    speedText = "Saving to phone…",
                    etaText = "",
                    error = null
                )
            )
            val savedUri = saveToPublicDownloads(appCtx, downloadedFile, displayName, mimeType)

            val completed = job.copy(
                title = activeJob.title,
                format = activeJob.format,
                thumbnailUrl = activeJob.thumbnailUrl,
                status = DownloadStatus.COMPLETED,
                progress = 100f,
                speedText = "",
                etaText = "",
                outputUri = savedUri,
                outputName = displayName,
                error = null
            )
            finalStatus = DownloadStatus.COMPLETED
            clearLastError(appCtx)
            emitProgress(completed)
            completed
        } catch (ce: CancellationException) {
            when {
                isPaused(job.id) -> {
                    val state = pausedState()
                    finalStatus = state.status
                    emitProgress(state)
                    state
                }
                isCancelled(job.id) -> {
                    val cancelledState = job.copy(
                        status = DownloadStatus.CANCELLED,
                        speedText = "",
                        etaText = "",
                        error = null
                    )
                    finalStatus = cancelledState.status
                    emitProgress(cancelledState)
                    cancelledState
                }
                else -> throw ce
            }
        } catch (t: Throwable) {
            val state = when {
                isPaused(job.id) -> pausedState()
                isCancelled(job.id) || t is YoutubeDL.CanceledException -> job.copy(
                    status = DownloadStatus.CANCELLED,
                    speedText = "",
                    etaText = "",
                    error = null
                )
                else -> {
                    val engVer = KonMediaApp.getEngineVersion(appCtx) ?: "unknown"
                    val detail = buildString {
                        append("[yt-dlp ").append(engVer)
                        append(" | ffmpeg=").append(KonMediaApp.isFfmpegReady())
                        append("] ").append(t.javaClass.simpleName)
                        val m = t.message?.trim().orEmpty()
                        if (m.isNotEmpty()) append(": ").append(m)
                    }
                    saveLastError(appCtx, detail)
                    job.copy(
                        status = DownloadStatus.FAILED,
                        progress = latestProgress,
                        speedText = "",
                        etaText = "",
                        error = friendlyError(t)
                    )
                }
            }
            finalStatus = state.status
            emitProgress(state)
            state
        } finally {
            // Preserve partial downloads on PAUSED, FAILED, or unexpected interruption so Resume/Retry picks up right where it stopped.
            val shouldDeleteTemp = (finalStatus == DownloadStatus.COMPLETED || finalStatus == DownloadStatus.CANCELLED) && !isPaused(job.id)
            activeProcessIds.remove(job.id)
            activeHttpConnections.remove(job.id)?.forEach { runCatching { it.disconnect() } }
            cancelledJobs.remove(job.id)
            pausedJobs.remove(job.id)
            wifiBlockedJobs.remove(job.id)
            if (shouldDeleteTemp) {
                runCatching { tmpDir.deleteRecursively() }
            }
        }
    }

    fun pause(jobId: String) {
        wifiBlockedJobs.remove(jobId)
        pausedJobs.add(jobId)
        val procId = activeProcessIds.remove(jobId) ?: jobId
        runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
        runCatching { YoutubeDL.getInstance().destroyProcessById(jobId) }
        activeHttpConnections.remove(jobId)?.forEach { runCatching { it.disconnect() } }
    }

    fun pauseForWifi(jobId: String) {
        wifiBlockedJobs.add(jobId)
        pausedJobs.add(jobId)
        val procId = activeProcessIds.remove(jobId) ?: jobId
        runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
        runCatching { YoutubeDL.getInstance().destroyProcessById(jobId) }
        activeHttpConnections.remove(jobId)?.forEach { runCatching { it.disconnect() } }
    }

    fun cancel(jobId: String) {
        cancelledJobs.add(jobId)
        pausedJobs.remove(jobId)
        wifiBlockedJobs.remove(jobId)
        val procId = activeProcessIds.remove(jobId) ?: jobId
        runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
        runCatching { YoutubeDL.getInstance().destroyProcessById(jobId) }
        activeHttpConnections.remove(jobId)?.forEach { runCatching { it.disconnect() } }
    }

    private fun resolveJobTempDir(context: Context, jobId: String): File {
        val appCtx = context.applicationContext
        val persistent = File(appCtx.filesDir, "kon_tmp/$jobId")
        if (persistent.exists()) return persistent
        val legacy = File(appCtx.cacheDir, "kon_tmp/$jobId")
        if (legacy.exists()) {
            // Migrate any pre-v1.21 paused partial file into persistent filesDir so cache pruning never wipes it.
            persistent.parentFile?.mkdirs()
            if (legacy.renameTo(persistent)) return persistent
            return legacy
        }
        return persistent
    }

    fun hasResumableTemp(context: Context, jobId: String): Boolean {
        return runCatching {
            val dir = resolveJobTempDir(context, jobId)
            dir.exists() && dir.listFiles()?.any { it.isFile && it.length() > 0L } == true
        }.getOrDefault(false)
    }

    fun discardTemp(context: Context, jobId: String) {
        runCatching {
            val appCtx = context.applicationContext
            val persistent = File(appCtx.filesDir, "kon_tmp/$jobId")
            if (persistent.exists()) persistent.deleteRecursively()
            val legacy = File(appCtx.cacheDir, "kon_tmp/$jobId")
            if (legacy.exists()) legacy.deleteRecursively()
        }
    }

    suspend fun updateEngine(context: Context): String = withContext(Dispatchers.IO) {
        KonMediaApp.updateEngineReliable(context)
    }

    /**
     * Strict Wi-Fi-only check (fail-closed):
     * requires internet capability on Wi-Fi or Ethernet, rejects cellular,
     * and requires unmetered status so mobile hotspots cannot drain data plans.
     */
    fun isOnWifi(context: Context): Boolean {
        val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
            ?: return false
        val network = cm.activeNetwork ?: return false
        val caps = cm.getNetworkCapabilities(network) ?: return false
        if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)) return false
        if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)) return false
        val isWifiOrEth = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
            caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
        if (!isWifiOrEth) return false
        return caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
    }

    private fun checkWifiBlocked(context: Context, jobId: String): Boolean {
        if (AppPrefs(context).wifiOnly && !isOnWifi(context)) {
            wifiBlockedJobs.add(jobId)
            pausedJobs.add(jobId)
            val procId = activeProcessIds.remove(jobId) ?: jobId
            runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
            runCatching { YoutubeDL.getInstance().destroyProcessById(jobId) }
            activeHttpConnections.remove(jobId)?.forEach { runCatching { it.disconnect() } }
            return true
        }
        return false
    }

    private const val LAST_ERROR_FILE = "last_download_error.txt"

    fun saveLastError(context: Context, detail: String) {
        runCatching {
            val cleaned = detail.trim().take(600)
            if (cleaned.isNotEmpty()) {
                File(context.applicationContext.filesDir, LAST_ERROR_FILE).writeText(cleaned, Charsets.UTF_8)
            }
        }
    }

    fun clearLastError(context: Context) {
        runCatching {
            File(context.applicationContext.filesDir, LAST_ERROR_FILE).delete()
        }
    }

    fun readLastError(context: Context): String? {
        return runCatching {
            val f = File(context.applicationContext.filesDir, LAST_ERROR_FILE)
            if (f.exists()) f.readText(Charsets.UTF_8).trim().takeIf { it.isNotEmpty() } else null
        }.getOrNull()
    }

    fun friendlyError(t: Throwable): String {
        if (t is YoutubeDL.CanceledException || t is CancellationException) return "Cancelled"

        val msg = t.message.orEmpty()
        val lower = msg.lowercase(Locale.US)

        return when {
            t is SocketTimeoutException || "timed out" in lower || "timeout" in lower || "no progress" in lower ->
                "Timed out — tap Retry"
            t is UnknownHostException || "unable to resolve host" in lower || "network is unreachable" in lower ->
                "No internet connection"
            t is SSLException || "certificate" in lower ->
                "Secure connection failed"
            "enospc" in lower || "no space left" in lower ->
                "Storage full"
            "process id already exists" in lower ->
                "Busy — tap Retry"
            "engine not ready" in lower || "not initialized" in lower -> {
                val detail = msg.substringAfter("Engine not ready:", "").trim()
                if (detail.isNotEmpty()) "Engine: ${detail.take(64)}" else "Engine not ready"
            }
            "unsupported url" in lower || "invalid link" in lower ->
                "Unsupported link"
            "private video" in lower || "video unavailable" in lower || "removed" in lower || "deleted" in lower ->
                "Video unavailable"
            "geo" in lower && "restrict" in lower || "not available in your country" in lower ->
                "Region restricted"
            "members-only" in lower || "sign in" in lower || "login" in lower || "cookies" in lower ->
                "Needs sign-in on site"
            "403" in lower ->
                "Blocked (403) — update engine"
            "requested format is not available" in lower || "no video formats" in lower ->
                "Format unavailable — retry"
            "404" in lower ->
                "Link not found"
            "http error 429" in lower || "too many requests" in lower ->
                "Rate limited — try shortly"
            "cancel" in lower || "destroy" in lower ->
                "Cancelled"
            "ffmpeg" in lower ->
                "Processing failed"
            "stream unavailable" in lower ->
                "Stream unavailable"
            "quickjs" in lower || "jsc" in lower ->
                "JS solver failed — retry"
            "permission denied" in lower ->
                "Permission denied"
            "no such file" in lower ->
                "File missing — retry"
            else -> {
                val lines = msg.lineSequence().map { it.trim() }.filter { it.isNotEmpty() }.toList()
                val meaningful = lines.lastOrNull {
                    it.startsWith("ERROR:", ignoreCase = true) ||
                        it.contains("Error:", ignoreCase = true) ||
                        it.contains("Errno", ignoreCase = true)
                } ?: lines.firstOrNull {
                    !it.startsWith("Traceback") && !it.startsWith("File \"") && !it.startsWith("at ")
                }
                val clean = meaningful
                    ?.replace(Regex("""^ERROR:\s*(?:\[[^]]+]\s*[^:]*:\s*)?""", RegexOption.IGNORE_CASE), "")
                    ?.replace(Regex("""https?://\S+"""), "")
                    ?.replace(Regex("""\s+"""), " ")
                    ?.trim()
                if (!clean.isNullOrEmpty()) {
                    clean.take(96)
                } else {
                    t.javaClass.simpleName.takeIf { it.isNotBlank() }?.let { "Failed ($it)" }
                        ?: "Download failed — tap Retry"
                }
            }
        }
    }

    private suspend fun downloadWithYoutubeDl(
        context: Context,
        job: DownloadJob,
        tmpDir: File,
        isResume: Boolean,
        onProgress: (DownloadJob) -> Unit
    ): File? {
        val resumePct = job.progress.coerceIn(0f, 99f)
        onProgress(
            job.copy(
                status = DownloadStatus.DOWNLOADING,
                progress = resumePct,
                speedText = if (isResume) "Resuming…" else "Starting engine…",
                etaText = "",
                error = null
            )
        )
        ensureReady(context)
        if (checkWifiBlocked(context, job.id) || isStopped(job.id)) return null

        val ytdlpCacheDir = File(context.cacheDir, "ytdlp_cache").apply { mkdirs() }
        var lastError: Throwable? = null
        var needRemoteEjs = false
        var forceIpv4 = false
        var disableJsRuntime = false

        KonMediaApp.beginEngineUse()
        try {
            var attempt = 0
            while (attempt <= 2) {
                if (checkWifiBlocked(context, job.id) || isStopped(job.id)) return null
                if (attempt >= 1) {
                    val errLower = lastError?.message.orEmpty().lowercase(Locale.US)
                    val engineVer = KonMediaApp.getEngineVersion(context).orEmpty()
                    val engineOutdated = engineVer.isBlank() || engineVer.startsWith("2024.") || engineVer.startsWith("2025.")
                    // Only block mid-download for an engine update when yt-dlp is genuinely old (<2026) and error warrants it.
                    if (attempt == 1 && engineOutdated && ("403" in errLower || "unable to extract" in errLower || "nsig" in errLower || "n challenge" in errLower || "ejs" in errLower)) {
                        onProgress(
                            job.copy(
                                status = DownloadStatus.DOWNLOADING,
                                progress = resumePct,
                                speedText = "Updating engine…",
                                etaText = "",
                                error = null
                            )
                        )
                        KonMediaApp.updateEngineIfStale(context, force = true)
                    } else {
                        onProgress(
                            job.copy(
                                status = DownloadStatus.DOWNLOADING,
                                progress = resumePct,
                                speedText = if (attempt == 1) "Switching route…" else "Trying backup route…",
                                etaText = "",
                                error = null
                            )
                        )
                    }
                    if (checkWifiBlocked(context, job.id) || isStopped(job.id)) return null
                    val needCacheReset = "403" in errLower ||
                        "forbidden" in errLower ||
                        "nsig" in errLower ||
                        "signature" in errLower ||
                        "unable to extract" in errLower ||
                        "sabr" in errLower
                    if (needCacheReset) {
                        ytdlpCacheDir.listFiles()?.forEach { runCatching { it.deleteRecursively() } }
                    }
                    // Delete incompatible .part only when switching away from a broken format/403/416 stream.
                    // Plain timeouts keep .part intact so resume picks up at 50%.
                    val needCleanPart = "403" in errLower ||
                        "forbidden" in errLower ||
                        "requested format" in errLower ||
                        "no video formats" in errLower ||
                        "416" in errLower ||
                        "range not satisfiable" in errLower ||
                        "downloaded file is empty" in errLower ||
                        "nsig" in errLower ||
                        "signature" in errLower
                    if (!isPaused(job.id) && needCleanPart) {
                        tmpDir.listFiles()?.forEach { runCatching { it.deleteRecursively() } }
                    }
                }

                try {
                    val prevErrLower = lastError?.message.orEmpty().lowercase(Locale.US)
                    val switchingFormat = attempt >= 1 && (
                        "403" in prevErrLower ||
                            "forbidden" in prevErrLower ||
                            "requested format" in prevErrLower ||
                            "no video formats" in prevErrLower ||
                            "sabr" in prevErrLower ||
                            "empty" in prevErrLower
                        )
                    return runYoutubeDlOnce(
                        context = context,
                        job = job,
                        tmpDir = tmpDir,
                        cacheDir = ytdlpCacheDir,
                        useIpv4 = forceIpv4 || attempt >= 1,
                        useFallbackFormat = switchingFormat,
                        enableRemoteEjs = needRemoteEjs,
                        disableJsRuntime = disableJsRuntime,
                        attempt = attempt,
                        isResume = isResume && attempt == 0,
                        onProgress = onProgress
                    )
                } catch (ce: CancellationException) {
                    throw ce
                } catch (t: Throwable) {
                    if (checkWifiBlocked(context, job.id) || isStopped(job.id) || t is YoutubeDL.CanceledException) throw t
                    lastError = t
                    val lower = t.message.orEmpty().lowercase(Locale.US)
                    needRemoteEjs = "ejs" in lower || "challenge" in lower || "nsig" in lower || "signature" in lower
                    if ("quickjs" in lower || "error running quickjs" in lower || "jsc" in lower) {
                        disableJsRuntime = true
                    }
                    if (isOnWifi(context) && ("timed out" in lower || "timeout" in lower || "no progress" in lower || "unreachable" in lower)) {
                        forceIpv4 = true
                    }
                    val isPermanent = "private video" in lower ||
                        "removed" in lower ||
                        "deleted" in lower ||
                        "copyright" in lower ||
                        "members-only" in lower
                    val retryable = !isPermanent && attempt < 2 && (
                        "403" in lower ||
                            "forbidden" in lower ||
                            "429" in lower ||
                            "503" in lower ||
                            "sabr" in lower ||
                            "quickjs" in lower ||
                            "jsc" in lower ||
                            "n challenge" in lower ||
                            "nsig" in lower ||
                            "ejs" in lower ||
                            "signature" in lower ||
                            "no video formats" in lower ||
                            "requested format" in lower ||
                            "no player clients" in lower ||
                            "unable to extract" in lower ||
                            "downloaded file is empty" in lower ||
                            "empty" in lower ||
                            "unavailable" in lower ||
                            "not available" in lower ||
                            "sign in" in lower ||
                            "bot" in lower ||
                            "process id already exists" in lower ||
                            "timed out" in lower ||
                            "timeout" in lower ||
                            "no progress" in lower ||
                            "connection reset" in lower ||
                            "broken pipe" in lower ||
                            "incomplete read" in lower ||
                            "network is unreachable" in lower ||
                            "file missing" in lower
                        )
                    if (!retryable) throw t
                    // Skip retrying identical default,ios_producer,-visionos client on unavailability/bot/missing-client errors.
                    val jumpToBackupClient = attempt == 0 && !disableJsRuntime && (
                        "unavailable" in lower ||
                            "not available" in lower ||
                            "sign in" in lower ||
                            "bot" in lower ||
                            "no player clients" in lower
                        )
                    attempt = if (jumpToBackupClient) 2 else attempt + 1
                }
            }
        } finally {
            KonMediaApp.endEngineUse()
        }

        throw lastError ?: IllegalStateException("Download failed")
    }

    private suspend fun runYoutubeDlOnce(
        context: Context,
        job: DownloadJob,
        tmpDir: File,
        cacheDir: File,
        useIpv4: Boolean,
        useFallbackFormat: Boolean,
        enableRemoteEjs: Boolean,
        disableJsRuntime: Boolean,
        attempt: Int,
        isResume: Boolean,
        onProgress: (DownloadJob) -> Unit
    ): File? = coroutineScope {
        val ffmpegReady = KonMediaApp.isFfmpegReady()
        val formatSelector = when {
            (useFallbackFormat || !ffmpegReady) && job.format.isAudio ->
                "bestaudio[ext=m4a]/bestaudio/best"
            useFallbackFormat || !ffmpegReady ->
                // Single-file progressive MP4 avoids dual-stream 403/SABR stalls and works without FFmpeg merge.
                "best[ext=mp4]/best[vcodec!=none][acodec!=none]/best"
            else ->
                job.format.formatSelector
        }

        val isYt = extractYouTubeId(job.url) != null ||
            job.url.contains("youtube.com", ignoreCase = true) ||
            job.url.contains("youtu.be", ignoreCase = true)

        val request = YoutubeDLRequest(job.url).apply {
            addOption("-o", File(tmpDir, "%(title).100B [%(id)s].%(ext)s").absolutePath)
            addOption("-f", formatSelector)
            // Crucial: prevents youtubedl-android from injecting --no-cache-dir on every run
            addOption("--cache-dir", cacheDir.absolutePath)
            addOption("--continue")
            addOption("--no-playlist")
            addOption("--no-mtime")
            addOption("--no-check-formats")
            addOption("--newline")
            addOption("--progress")
            // Proven stable settings: avoid --http-chunk-size / 12-thread storms that trigger YouTube 403 retry loops!
            addOption("--concurrent-fragments", if (attempt == 0) "4" else "1")
            addOption("--socket-timeout", "10")
            addOption("--retries", "1")
            addOption("--fragment-retries", "1")
            addOption("--extractor-retries", "1")
            if (isYt) {
                // Upstream yt-dlp#18323: visionos intermittently throws HTTP 403; use QuickJS (tv_samsung) + ios_producer first, then tv_simply,default only as last resort.
                val clientArg = when (attempt) {
                    0, 1 -> "youtube:player_client=default,ios_producer,-visionos"
                    else -> "youtube:player_client=tv_simply,default"
                }
                addOption("--extractor-args", clientArg)
            }
            if (disableJsRuntime) {
                addOption("--no-js-runtimes")
            }
            if (enableRemoteEjs && !disableJsRuntime) {
                addOption("--remote-components", "ejs:github")
            }
            if (useIpv4) {
                addOption("--force-ipv4")
            }
            if (job.format.isAudio) {
                if (ffmpegReady) {
                    addOption("-x")
                    addOption("--audio-format", job.format.ext.lowercase(Locale.US))
                    addOption("--audio-quality", "0")
                }
            } else if (ffmpegReady) {
                addOption("--merge-output-format", "mp4")
            }
        }

        // Unique per-invocation ID prevents YoutubeDLException("Process ID already exists") on rapid Retry or fallback.
        val procId = "${job.id}_a${attempt}_${System.nanoTime()}"
        activeProcessIds[job.id] = procId

        val initialPct = if (attempt == 0 || !useFallbackFormat) job.progress.coerceIn(0f, 99f) else 0f
        val initialStatusText = when {
            isResume -> "Resuming…"
            attempt == 0 -> "Connecting…"
            attempt == 1 -> "Switching route…"
            else -> "Trying backup route…"
        }

        onProgress(
            job.copy(
                status = DownloadStatus.DOWNLOADING,
                progress = initialPct,
                speedText = initialStatusText,
                etaText = "",
                error = null
            )
        )

        val lastActivityMs = AtomicLong(System.currentTimeMillis())
        val startedMs = System.currentTimeMillis()
        val watchdogTripped = java.util.concurrent.atomic.AtomicBoolean(false)
        val errorLoopCount = java.util.concurrent.atomic.AtomicInteger(0)
        val errorLoopAborted = java.util.concurrent.atomic.AtomicBoolean(false)
        val sawRealProgress = java.util.concurrent.atomic.AtomicBoolean(false)
        val capturedErrors = java.util.Collections.synchronizedList(ArrayList<String>())

        // Kill hung yt-dlp processes fast — error/retry spam does NOT reset the watchdog!
        val watchdog = async(Dispatchers.IO) {
            while (true) {
                kotlinx.coroutines.delay(500L)
                if (checkWifiBlocked(context, job.id) || isStopped(job.id)) break
                val now = System.currentTimeMillis()
                val idleMs = now - lastActivityMs.get()
                val totalMs = now - startedMs
                val stuckStarting = !sawRealProgress.get() && totalMs >= 45_000L
                val stuckMidDownload = sawRealProgress.get() && idleMs >= 25_000L
                if (stuckStarting || stuckMidDownload) {
                    if (!isStopped(job.id)) {
                        watchdogTripped.set(true)
                        runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
                    }
                    break
                }
            }
        }

        var lastEmitMs = 0L
        var lastStatus = DownloadStatus.DOWNLOADING
        var lastSpeed = initialStatusText
        var lastEta = ""
        var lastPercent = initialPct

        try {
            // redirectErrorStream = true so live errors, retries, and stages appear in real time instead of disappearing silently
            YoutubeDL.getInstance().execute(request, procId, true) { progress, etaInSeconds, line ->
                if (checkWifiBlocked(context, job.id) || isStopped(job.id)) return@execute
                val text = line.orEmpty().trim()
                val lower = text.lowercase(Locale.US)

                val isDiagnosticLine = text.startsWith("ERROR:", ignoreCase = true) ||
                    "syntaxerror" in lower ||
                    "importerror" in lower ||
                    "modulenotfounderror" in lower ||
                    "oserror" in lower ||
                    "permissionerror" in lower ||
                    "filenotfounderror" in lower ||
                    "errno " in lower ||
                    "unrecognized arguments" in lower ||
                    "error running quickjs" in lower ||
                    "no such file" in lower
                val isErrorOrRetryLine = isDiagnosticLine ||
                    "got error" in lower ||
                    "retrying fragment" in lower ||
                    "retrying (" in lower ||
                    "http error 403" in lower ||
                    "http error 429" in lower ||
                    "http error 503" in lower ||
                    "timed out" in lower

                if (isErrorOrRetryLine) {
                    if (capturedErrors.size < 10) capturedErrors.add(text)
                    val loops = errorLoopCount.incrementAndGet()
                    // Allow a single simultaneous hiccup across 4 concurrent fragment threads; abort genuine retry loops quickly.
                    if (loops >= 6 && !isStopped(job.id)) {
                        errorLoopAborted.set(true)
                        runCatching { YoutubeDL.getInstance().destroyProcessById(procId) }
                        return@execute
                    }
                }

                val merging = isMergingLine(text)
                val status = if (merging) DownloadStatus.MERGING else DownloadStatus.DOWNLOADING

                val speedMatch = SPEED_REGEX.find(text)
                if (speedMatch != null && !isErrorOrRetryLine) {
                    lastSpeed = speedMatch.groupValues[1].replace(" ", "")
                    sawRealProgress.set(true)
                    errorLoopCount.set(0)
                    lastActivityMs.set(System.currentTimeMillis())
                } else if (lastPercent <= 0f && text.isNotEmpty() && !isErrorOrRetryLine) {
                    lastSpeed = when {
                        "extracting" in lower || "downloading webpage" in lower -> "Finding video…"
                        "downloading player" in lower || "solving" in lower || "jsc" in lower || "javascript" in lower -> "Preparing stream…"
                        "downloading m3u8" in lower || "downloading api" in lower -> "Loading quality…"
                        "downloading" in lower && "ejs" in lower -> "Preparing solver…"
                        "destination:" in lower -> "Starting download…"
                        else -> lastSpeed
                    }
                } else if (isResume && text.isNotEmpty() && lastSpeed == "Resuming…" && !isErrorOrRetryLine) {
                    lastSpeed = when {
                        "destination:" in lower || "resuming" in lower -> "Resuming…"
                        else -> lastSpeed
                    }
                }

                val parsedPct = if (text.contains("[download]", ignoreCase = true) && !isErrorOrRetryLine) {
                    PROGRESS_PCT_REGEX.find(text)?.groupValues?.getOrNull(1)?.toFloatOrNull()
                } else {
                    null
                }

                val candidatePct = when {
                    merging -> maxOf(lastPercent, 98f)
                    progress >= 0f -> progress.coerceIn(0f, 99.5f)
                    parsedPct != null -> parsedPct.coerceIn(0f, 99.5f)
                    else -> -1f
                }
                if (candidatePct > lastPercent || merging) {
                    sawRealProgress.set(true)
                    errorLoopCount.set(0)
                    lastActivityMs.set(System.currentTimeMillis())
                }
                val pct = if (candidatePct >= 0f) maxOf(lastPercent, candidatePct) else lastPercent
                lastPercent = pct

                val etaText = when {
                    merging -> ""
                    etaInSeconds > 0L -> formatEta(etaInSeconds)
                    else -> ETA_REGEX.find(text)?.groupValues?.getOrNull(1)?.takeIf { it.isNotBlank() } ?: lastEta
                }
                lastEta = etaText

                val now = System.currentTimeMillis()
                if (status != lastStatus || now - lastEmitMs >= 120L || pct >= 99f) {
                    lastEmitMs = now
                    lastStatus = status
                    onProgress(
                        job.copy(
                            status = status,
                            progress = pct,
                            speedText = if (merging) "" else lastSpeed,
                            etaText = etaText,
                            error = null
                        )
                    )
                }
            }
        } catch (t: Throwable) {
            if (errorLoopAborted.get() && !isStopped(job.id)) {
                throw IllegalStateException(capturedErrors.lastOrNull() ?: "HTTP Error 403: Forbidden")
            }
            if (watchdogTripped.get() && !isStopped(job.id)) {
                val hint = capturedErrors.lastOrNull()?.let { "Timed out: $it" } ?: "Timed out — no progress"
                throw SocketTimeoutException(hint)
            }
            if (t !is YoutubeDL.CanceledException && t.message.isNullOrBlank() && capturedErrors.isNotEmpty()) {
                throw IllegalStateException(capturedErrors.joinToString("\n"))
            }
            throw t
        } finally {
            watchdog.cancel()
            activeProcessIds.remove(job.id, procId)
        }

        if (errorLoopAborted.get() && !isStopped(job.id)) {
            throw IllegalStateException(capturedErrors.lastOrNull() ?: "HTTP Error 403: Forbidden")
        }
        if (watchdogTripped.get() && !isStopped(job.id)) {
            throw SocketTimeoutException("Timed out — no progress")
        }

        return@coroutineScope pickOutputFile(tmpDir, job.format.ext.lowercase(Locale.US))
    }

    private fun openFollowedConnection(
        context: Context,
        jobId: String,
        initialUrl: String,
        method: String = "GET",
        rangeHeader: String? = null
    ): Pair<String, HttpURLConnection> {
        var currentUrl = initialUrl
        var redirects = 0
        val conns = activeHttpConnections.computeIfAbsent(jobId) { CopyOnWriteArrayList() }

        while (true) {
            if (checkWifiBlocked(context, jobId) || isStopped(jobId)) {
                throw CancellationException("Stopped")
            }
            val nextConn = (URL(currentUrl).openConnection() as HttpURLConnection).apply {
                requestMethod = method
                connectTimeout = 12_000
                readTimeout = 25_000
                instanceFollowRedirects = false
                setRequestProperty("User-Agent", "KON-Media-Android/1.3")
                setRequestProperty("Accept-Encoding", "identity")
                if (rangeHeader != null) {
                    setRequestProperty("Range", rangeHeader)
                }
            }
            conns.add(nextConn)

            val code = nextConn.responseCode
            if (code in 300..399 && redirects < 6) {
                val location = nextConn.getHeaderField("Location")
                conns.remove(nextConn)
                runCatching { nextConn.disconnect() }
                if (location.isNullOrBlank()) throw IllegalStateException("Redirect failed")
                currentUrl = URL(URL(currentUrl), location).toString()
                redirects++
                continue
            }
            return currentUrl to nextConn
        }
    }

    private suspend fun downloadDirectHttp(
        context: Context,
        job: DownloadJob,
        tmpDir: File,
        ext: String,
        isResume: Boolean,
        onProgress: (DownloadJob) -> Unit
    ): File {
        val outFile = File(tmpDir, "direct_${job.id}.$ext")
        val stateFile = File(tmpDir, "direct_${job.id}.state")
        if (!isResume) {
            runCatching { stateFile.delete() }
        }
        try {
            // Probe final URL, file size, and HTTP Range support
            val (resolvedUrl, supportsRange, totalBytes) = try {
                val (finalUrl, probeConn) = openFollowedConnection(context, job.id, job.url, method = "HEAD")
                try {
                    if (probeConn.responseCode in 200..299) {
                        val acceptRanges = probeConn.getHeaderField("Accept-Ranges").orEmpty()
                        Triple(finalUrl, acceptRanges.contains("bytes", ignoreCase = true), probeConn.contentLengthLong)
                    } else {
                        Triple(finalUrl, false, -1L)
                    }
                } finally {
                    activeHttpConnections[job.id]?.remove(probeConn)
                    runCatching { probeConn.disconnect() }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (_: Throwable) {
                Triple(job.url, false, -1L)
            }

            if (checkWifiBlocked(context, job.id) || isStopped(job.id)) {
                throw CancellationException("Stopped")
            }

            if (supportsRange && totalBytes >= PARALLEL_HTTP_MIN_BYTES) {
                return try {
                    downloadDirectParallel(context, job, resolvedUrl, totalBytes, outFile, stateFile, isResume, onProgress)
                } catch (ce: CancellationException) {
                    throw ce
                } catch (t: Throwable) {
                    if (checkWifiBlocked(context, job.id) || isStopped(job.id)) throw t
                    runCatching { outFile.delete() }
                    runCatching { stateFile.delete() }
                    downloadDirectSingle(context, job, resolvedUrl, outFile, onProgress)
                }
            }

            // Never attempt single-stream Range resume against a pre-allocated sparse parallel file
            if (stateFile.exists()) {
                val savedState = readParallelState(stateFile)
                if (savedState != null && outFile.exists() && outFile.length() == savedState.first) {
                    return try {
                        downloadDirectParallel(context, job, resolvedUrl, savedState.first, outFile, stateFile, true, onProgress)
                    } catch (ce: CancellationException) {
                        throw ce
                    } catch (t: Throwable) {
                        if (checkWifiBlocked(context, job.id) || isStopped(job.id)) throw t
                        runCatching { outFile.delete() }
                        runCatching { stateFile.delete() }
                        downloadDirectSingle(context, job, resolvedUrl, outFile, onProgress)
                    }
                }
                runCatching { outFile.delete() }
                runCatching { stateFile.delete() }
            }

            return downloadDirectSingle(context, job, resolvedUrl, outFile, onProgress)
        } finally {
            activeHttpConnections.remove(job.id)?.forEach { runCatching { it.disconnect() } }
        }
    }

    private fun readParallelState(stateFile: File): Triple<Long, Int, LongArray>? {
        return runCatching {
            val lines = stateFile.readLines()
            if (lines.size < 3) return null
            val savedTotal = lines[0].trim().toLong()
            val savedParts = lines[1].trim().toInt()
            val offsets = lines[2].split(',').map { it.trim().toLong() }.toLongArray()
            if (savedTotal <= 0L || savedParts <= 0 || offsets.size != savedParts) return null
            Triple(savedTotal, savedParts, offsets)
        }.getOrNull()
    }

    private fun writeParallelState(stateFile: File, totalBytes: Long, offsets: java.util.concurrent.atomic.AtomicLongArray) {
        runCatching {
            val parts = offsets.length()
            val sb = StringBuilder()
            sb.append(totalBytes).append('\n')
            sb.append(parts).append('\n')
            for (i in 0 until parts) {
                if (i > 0) sb.append(',')
                sb.append(offsets.get(i))
            }
            val tmp = File(stateFile.parentFile, "${stateFile.name}.tmp")
            tmp.writeText(sb.toString())
            if (!tmp.renameTo(stateFile)) {
                stateFile.writeText(sb.toString())
                tmp.delete()
            }
        }
    }

    private suspend fun downloadDirectParallel(
        context: Context,
        job: DownloadJob,
        url: String,
        totalBytes: Long,
        outFile: File,
        stateFile: File,
        isResume: Boolean,
        onProgress: (DownloadJob) -> Unit
    ): File = coroutineScope {
        val maxParts = if (AppPrefs(context).dataSaver && !isOnWifi(context)) 2 else PARALLEL_HTTP_PARTS
        val partCount = maxParts.coerceAtMost(((totalBytes / (512L * 1024L)).toInt()).coerceAtLeast(1))
        val chunkSize = (totalBytes + partCount - 1L) / partCount
        val initialOffsets = LongArray(partCount) { 0L }
        var resumedCleanly = false

        if (isResume && stateFile.exists() && outFile.exists() && outFile.length() == totalBytes) {
            val saved = readParallelState(stateFile)
            if (saved != null && saved.first == totalBytes && saved.second == partCount) {
                val offsetsValid = (0 until partCount).all { idx ->
                    val start = idx * chunkSize
                    val end = ((idx + 1) * chunkSize - 1L).coerceAtMost(totalBytes - 1L)
                    val partSize = (end - start + 1L).coerceAtLeast(0L)
                    saved.third[idx] in 0L..partSize
                }
                if (offsetsValid) {
                    saved.third.copyInto(initialOffsets)
                    resumedCleanly = true
                }
            }
        }

        if (!resumedCleanly) {
            runCatching { stateFile.delete() }
            RandomAccessFile(outFile, "rw").use { raf -> raf.setLength(totalBytes) }
        }

        val partOffsets = java.util.concurrent.atomic.AtomicLongArray(initialOffsets)
        val initialDone = initialOffsets.sum()
        val downloaded = AtomicLong(initialDone)
        val sessionDownloaded = AtomicLong(0L)
        val lastEmitMs = AtomicLong(0L)
        val lastStateSaveMs = AtomicLong(0L)
        val startMs = System.currentTimeMillis()
        var completedAll = false

        try {
            val tasks = (0 until partCount).map { idx ->
                val start = idx * chunkSize
                val end = ((idx + 1) * chunkSize - 1L).coerceAtMost(totalBytes - 1L)
                async(Dispatchers.IO) {
                    var partDone = partOffsets.get(idx)
                    val resumeStart = start + partDone
                    if (resumeStart > end) return@async
                    val (_, partConn) = openFollowedConnection(context, job.id, url, rangeHeader = "bytes=$resumeStart-$end")
                    try {
                        if (partConn.responseCode != HttpURLConnection.HTTP_PARTIAL) {
                            throw IllegalStateException("Range unsupported (${partConn.responseCode})")
                        }
                        partConn.inputStream.use { input ->
                            RandomAccessFile(outFile, "rw").use { raf ->
                                raf.seek(resumeStart)
                                val buffer = ByteArray(STREAM_BUFFER_BYTES)
                                while (true) {
                                    currentCoroutineContext().ensureActive()
                                    if (checkWifiBlocked(context, job.id) || isStopped(job.id)) {
                                        throw CancellationException("Stopped")
                                    }
                                    val read = input.read(buffer)
                                    if (read <= 0) break
                                    raf.write(buffer, 0, read)
                                    partDone += read.toLong()
                                    partOffsets.set(idx, partDone)
                                    val done = downloaded.addAndGet(read.toLong())
                                    val sDone = sessionDownloaded.addAndGet(read.toLong())

                                    val now = System.currentTimeMillis()
                                    val prevSave = lastStateSaveMs.get()
                                    if (now - prevSave >= 500L && lastStateSaveMs.compareAndSet(prevSave, now)) {
                                        writeParallelState(stateFile, totalBytes, partOffsets)
                                    }

                                    val prev = lastEmitMs.get()
                                    if (now - prev >= 90L && lastEmitMs.compareAndSet(prev, now)) {
                                        val elapsedSec = ((now - startMs) / 1000.0).coerceAtLeast(0.1)
                                        val bps = (sDone / elapsedSec).toLong()
                                        val pct = ((done * 100.0) / totalBytes).toFloat().coerceIn(0f, 99f)
                                        val etaSec = if (bps > 0L) ((totalBytes - done) / bps).coerceAtLeast(0L) else 0L
                                        onProgress(
                                            job.copy(
                                                status = DownloadStatus.DOWNLOADING,
                                                progress = pct,
                                                speedText = "${formatSize(bps)}/s",
                                                etaText = formatEta(etaSec),
                                                error = null
                                            )
                                        )
                                    }
                                }
                            }
                        }
                    } finally {
                        activeHttpConnections[job.id]?.remove(partConn)
                        runCatching { partConn.disconnect() }
                    }
                }
            }
            tasks.awaitAll()
            completedAll = true
            runCatching { stateFile.delete() }
            outFile
        } finally {
            if (!completedAll && isPaused(job.id)) {
                writeParallelState(stateFile, totalBytes, partOffsets)
            }
        }
    }

    private fun parseContentRangeTotal(header: String?): Long {
        if (header.isNullOrBlank()) return -1L
        val totalPart = header.substringAfter('/', "").trim()
        return if (totalPart == "*" || totalPart.isEmpty()) -1L else totalPart.toLongOrNull() ?: -1L
    }

    private suspend fun downloadDirectSingle(
        context: Context,
        job: DownloadJob,
        url: String,
        outFile: File,
        onProgress: (DownloadJob) -> Unit
    ): File {
        var existingBytes = if (outFile.exists()) outFile.length() else 0L
        var (_, conn) = openFollowedConnection(
            context = context,
            jobId = job.id,
            initialUrl = url,
            rangeHeader = if (existingBytes > 0L) "bytes=$existingBytes-" else null
        )
        try {
            if (conn.responseCode == 416 && existingBytes > 0L) {
                activeHttpConnections[job.id]?.remove(conn)
                runCatching { conn.disconnect() }
                runCatching { outFile.delete() }
                existingBytes = 0L
                val fresh = openFollowedConnection(context = context, jobId = job.id, initialUrl = url)
                conn = fresh.second
            }

            if (conn.responseCode !in 200..299) {
                throw IllegalStateException("HTTP error ${conn.responseCode}")
            }

            val isPartial = conn.responseCode == HttpURLConnection.HTTP_PARTIAL && existingBytes > 0L
            val contentLen = conn.contentLengthLong
            val totalBytes = if (isPartial) {
                val rangeTotal = parseContentRangeTotal(conn.getHeaderField("Content-Range"))
                when {
                    rangeTotal > 0L -> rangeTotal
                    contentLen > 0L -> existingBytes + contentLen
                    else -> -1L
                }
            } else {
                contentLen
            }

            var downloaded = if (isPartial) existingBytes else 0L
            var sessionDownloaded = 0L
            val startMs = System.currentTimeMillis()
            var lastEmitMs = 0L

            conn.inputStream.use { input ->
                FileOutputStream(outFile, isPartial).use { output ->
                    val buffer = ByteArray(STREAM_BUFFER_BYTES)
                    while (true) {
                        currentCoroutineContext().ensureActive()
                        if (checkWifiBlocked(context, job.id) || isStopped(job.id)) {
                            throw CancellationException("Stopped")
                        }
                        val read = input.read(buffer)
                        if (read <= 0) break
                        output.write(buffer, 0, read)
                        downloaded += read
                        sessionDownloaded += read

                        val now = System.currentTimeMillis()
                        if (now - lastEmitMs >= 90L) {
                            lastEmitMs = now
                            val elapsedSec = ((now - startMs) / 1000.0).coerceAtLeast(0.1)
                            val bps = (sessionDownloaded / elapsedSec).toLong()
                            val pct = if (totalBytes > 0L) {
                                ((downloaded * 100.0) / totalBytes).toFloat().coerceIn(0f, 99f)
                            } else {
                                0f
                            }
                            val etaSec = if (totalBytes > 0L && bps > 0L) {
                                ((totalBytes - downloaded) / bps).coerceAtLeast(0L)
                            } else {
                                0L
                            }
                            onProgress(
                                job.copy(
                                    status = DownloadStatus.DOWNLOADING,
                                    progress = pct,
                                    speedText = "${formatSize(bps)}/s",
                                    etaText = formatEta(etaSec),
                                    error = null
                                )
                            )
                        }
                    }
                    output.flush()
                }
            }
            return outFile
        } finally {
            activeHttpConnections[job.id]?.remove(conn)
            runCatching { conn.disconnect() }
        }
    }

    private fun saveToPublicDownloads(
        context: Context,
        sourceFile: File,
        displayName: String,
        mimeType: String
    ): Uri {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val resolver = context.contentResolver
            val values = ContentValues().apply {
                put(MediaStore.Downloads.DISPLAY_NAME, displayName)
                put(MediaStore.Downloads.MIME_TYPE, mimeType)
                put(MediaStore.Downloads.RELATIVE_PATH, "${Environment.DIRECTORY_DOWNLOADS}/$PUBLIC_FOLDER_NAME/")
                put(MediaStore.Downloads.IS_PENDING, 1)
            }
            val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                ?: throw IllegalStateException("Cannot save file")

            try {
                val out = resolver.openOutputStream(uri)
                    ?: throw IllegalStateException("Cannot open output")
                out.use { output ->
                    FileInputStream(sourceFile).use { input ->
                        input.copyTo(output, bufferSize = STREAM_BUFFER_BYTES)
                    }
                }
                val doneValues = ContentValues().apply {
                    put(MediaStore.Downloads.IS_PENDING, 0)
                }
                resolver.update(uri, doneValues, null, null)
                uri
            } catch (t: Throwable) {
                runCatching { resolver.delete(uri, null, null) }
                throw t
            }
        } else {
            val publicDir = File(
                Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS),
                PUBLIC_FOLDER_NAME
            )
            val targetDir = if (publicDir.exists() || publicDir.mkdirs()) {
                publicDir
            } else {
                File(context.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), PUBLIC_FOLDER_NAME).apply {
                    mkdirs()
                }
            }
            val destFile = resolveUniqueFile(targetDir, displayName)
            FileInputStream(sourceFile).use { input ->
                FileOutputStream(destFile).use { output ->
                    input.copyTo(output, bufferSize = STREAM_BUFFER_BYTES)
                }
            }
            MediaScannerConnection.scanFile(
                context.applicationContext,
                arrayOf(destFile.absolutePath),
                arrayOf(mimeType),
                null
            )
            Uri.fromFile(destFile)
        }
    }

    private fun resolveUniqueFile(dir: File, desiredName: String): File {
        val candidate = File(dir, desiredName)
        if (!candidate.exists()) return candidate
        val dot = desiredName.lastIndexOf('.')
        val base = if (dot > 0) desiredName.substring(0, dot) else desiredName
        val ext = if (dot > 0) desiredName.substring(dot) else ""
        var index = 1
        while (index < 1000) {
            val numbered = File(dir, "$base ($index)$ext")
            if (!numbered.exists()) return numbered
            index++
        }
        return File(dir, "${base}_${System.currentTimeMillis()}$ext")
    }

    private fun pickOutputFile(tmpDir: File, preferredExt: String): File? {
        val candidates = tmpDir.listFiles()?.filter { file ->
            file.isFile &&
                file.length() > 0L &&
                file.extension.lowercase(Locale.US) !in IGNORED_EXTENSIONS
        }.orEmpty()

        return candidates.firstOrNull { it.extension.equals(preferredExt, ignoreCase = true) }
            ?: candidates.maxByOrNull { it.length() }
    }

    private fun buildDirectMediaInfo(url: String, ext: String): MediaInfo {
        val isAudio = ext in AUDIO_EXTS
        val title = guessTitleFromUrl(url)
        val format = FormatOption(
            id = if (isAudio) "audio_$ext" else "direct_$ext",
            label = if (isAudio) "Audio ${ext.uppercase(Locale.US)}" else "Direct ${ext.uppercase(Locale.US)}",
            ext = ext,
            isAudio = isAudio,
            formatSelector = "best",
            height = 0,
            filesizeBytes = 0L
        )
        return MediaInfo(
            id = Integer.toHexString(url.hashCode()),
            title = title,
            uploader = runCatching { Uri.parse(url).host.orEmpty() }.getOrDefault(""),
            durationSec = 0L,
            thumbnailUrl = null,
            url = url,
            formats = listOf(format)
        )
    }

    private fun buildFormatOptions(rawFormats: List<VideoFormat>): List<FormatOption> {
        val maxHeight = rawFormats.maxOfOrNull { it.height } ?: 0
        val bestAudioSize = rawFormats
            .filter { isAudioOnly(it) }
            .maxOfOrNull { formatBytes(it) } ?: 0L

        val options = mutableListOf<FormatOption>()

        val bestVideoSize = rawFormats
            .filter { it.height > 0 && it.vcodec != "none" }
            .maxByOrNull { it.height }
            ?.let { formatBytes(it) + if (it.acodec == "none") bestAudioSize else 0L } ?: 0L

        options.add(
            FormatOption(
                id = "best",
                label = "Best MP4",
                ext = "mp4",
                isAudio = false,
                formatSelector = BEST_MP4_SELECTOR,
                height = maxHeight,
                filesizeBytes = bestVideoSize
            )
        )

        val candidateHeights = listOf(1080, 720, 480, 360)
        for (h in candidateHeights) {
            if (maxHeight > 0 && maxHeight < h) continue
            if (maxHeight == 0 && h == 1080) continue
            val estSize = rawFormats
                .filter { it.height in 1..h && it.vcodec != "none" }
                .maxByOrNull { it.height }
                ?.let { formatBytes(it) + if (it.acodec == "none") bestAudioSize else 0L } ?: 0L

            options.add(
                FormatOption(
                    id = "$h",
                    label = "${h}p MP4",
                    ext = "mp4",
                    isAudio = false,
                    formatSelector = "bestvideo[height<=$h][vcodec^=avc1]+bestaudio[acodec^=mp4a]/" +
                        "bestvideo[height<=$h][ext=mp4]+bestaudio[ext=m4a]/" +
                        "bestvideo[height<=$h]+bestaudio/" +
                        "best[height<=$h][ext=mp4]/best[height<=$h]/best",
                    height = h,
                    filesizeBytes = estSize
                )
            )
        }

        options.add(
            FormatOption(
                id = "audio_mp3",
                label = "Audio MP3",
                ext = "mp3",
                isAudio = true,
                formatSelector = "bestaudio/best",
                height = 0,
                filesizeBytes = bestAudioSize
            )
        )
        options.add(
            FormatOption(
                id = "audio_m4a",
                label = "Audio M4A",
                ext = "m4a",
                isAudio = true,
                formatSelector = "bestaudio[ext=m4a]/bestaudio/best",
                height = 0,
                filesizeBytes = rawFormats
                    .filter { isAudioOnly(it) && it.ext.equals("m4a", ignoreCase = true) }
                    .maxOfOrNull { formatBytes(it) } ?: bestAudioSize
            )
        )

        return options
    }

    private fun pickPlayableFormatUrl(formats: List<VideoFormat>, isAudio: Boolean): String? {
        val withUrl = formats.filter { !it.url.isNullOrBlank() && it.url!!.startsWith("http") }
        if (withUrl.isEmpty()) return null

        return if (isAudio) {
            withUrl
                .filter { isAudioOnly(it) }
                .sortedByDescending { if (it.ext.equals("m4a", true)) 1 else 0 }
                .firstOrNull()?.url
                ?: withUrl.firstOrNull { it.acodec != "none" }?.url
                ?: withUrl.first().url
        } else {
            val progressive = withUrl.filter { it.vcodec != "none" && it.acodec != "none" }
            val mp4Prog = progressive.filter { it.ext.equals("mp4", true) }
            mp4Prog.filter { it.height <= 1080 }.maxByOrNull { it.height }?.url
                ?: progressive.maxByOrNull { it.height }?.url
                ?: withUrl.firstOrNull { it.url!!.contains(".m3u8", ignoreCase = true) }?.url
                ?: withUrl.firstOrNull()?.url
        }
    }

    private fun isAudioOnly(format: VideoFormat): Boolean {
        val vcodec = format.vcodec?.lowercase(Locale.US).orEmpty()
        val acodec = format.acodec?.lowercase(Locale.US).orEmpty()
        return (vcodec == "none" || format.height <= 0) && acodec != "none" && acodec.isNotEmpty()
    }

    private fun formatBytes(format: VideoFormat): Long {
        if (format.fileSize > 0L) return format.fileSize
        if (format.fileSizeApproximate > 0L) return format.fileSizeApproximate
        return 0L
    }

    private fun isMergingLine(line: String): Boolean {
        val lower = line.lowercase(Locale.US)
        return "[merger]" in lower ||
            "[extractaudio]" in lower ||
            "[videoremuxer]" in lower ||
            "merging formats" in lower ||
            "[ffmpeg]" in lower
    }

    private fun formatEta(etaSeconds: Long): String {
        if (etaSeconds <= 0L || etaSeconds > 86_400L) return ""
        return if (etaSeconds >= 3600L) {
            "${etaSeconds / 3600L}h ${(etaSeconds % 3600L) / 60L}m"
        } else if (etaSeconds >= 60L) {
            "${etaSeconds / 60L}m ${etaSeconds % 60L}s"
        } else {
            "${etaSeconds}s"
        }
    }

    private fun buildSafeFilename(rawTitle: String, ext: String): String {
        val clean = rawTitle
            .replace(UNSAFE_FILE_CHARS, " ")
            .replace(Regex("""\s+"""), " ")
            .trim()
            .trimEnd('.')
            .take(96)
            .ifEmpty { "KON_Media_${System.currentTimeMillis()}" }
        return if (ext.isNotEmpty() && !clean.lowercase(Locale.US).endsWith(".$ext")) {
            "$clean.$ext"
        } else {
            clean
        }
    }

    private fun resolveMimeType(ext: String, isAudio: Boolean): String {
        return when (ext.lowercase(Locale.US)) {
            "mp4" -> if (isAudio) "audio/mp4" else "video/mp4"
            "webm" -> if (isAudio) "audio/webm" else "video/webm"
            "mkv" -> "video/x-matroska"
            "mov" -> "video/quicktime"
            "mp3" -> "audio/mpeg"
            "m4a" -> "audio/mp4"
            "wav" -> "audio/wav"
            "ogg" -> "audio/ogg"
            "flac" -> "audio/flac"
            "aac" -> "audio/aac"
            else -> MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext.lowercase(Locale.US))
                ?: if (isAudio) "audio/*" else "video/*"
        }
    }

    private fun getUrlExtension(url: String): String? {
        val path = runCatching { Uri.parse(url).path }.getOrNull() ?: return null
        val last = path.substringAfterLast('/', "")
        val dot = last.lastIndexOf('.')
        if (dot <= 0 || dot == last.length - 1) return null
        return last.substring(dot + 1).lowercase(Locale.US)
    }

    private fun guessTitleFromUrl(url: String): String {
        val rawName = runCatching { Uri.parse(url).lastPathSegment }.getOrNull().orEmpty()
        val decoded = runCatching { URLDecoder.decode(rawName, "UTF-8") }.getOrDefault(rawName)
        val withoutExt = decoded.substringBeforeLast('.', decoded).replace('_', ' ').replace('-', ' ').trim()
        return withoutExt.ifEmpty { "Media" }
    }

    private fun normalizeThumbnail(raw: String?, id: String): String? {
        val candidate = raw?.trim()?.takeIf { it.isNotEmpty() }
        if (candidate != null) {
            return if (candidate.startsWith("http://i.ytimg.com")) {
                candidate.replaceFirst("http://", "https://")
            } else {
                candidate
            }
        }
        return if (YOUTUBE_ID_REGEX.matches(id)) {
            "https://i.ytimg.com/vi/$id/hqdefault.jpg"
        } else {
            null
        }
    }

    private fun requireHttpUrl(url: String) {
        if (!url.startsWith("http://", ignoreCase = true) && !url.startsWith("https://", ignoreCase = true)) {
            throw IllegalArgumentException("Invalid link")
        }
    }

    private fun ensureReady(context: Context) {
        val ready = KonMediaApp.ensureEngineReady(context.applicationContext)
        if (!ready) {
            val detail = KonMediaApp.engineError.value?.takeIf { it.isNotBlank() }
            throw IllegalStateException(
                if (detail != null) "Engine not ready: $detail" else "Engine not ready"
            )
        }
    }

    private fun isCancelled(jobId: String): Boolean = jobId in cancelledJobs

    private fun isPaused(jobId: String): Boolean = jobId in pausedJobs

    private fun isStopped(jobId: String): Boolean = isCancelled(jobId) || isPaused(jobId)
}
