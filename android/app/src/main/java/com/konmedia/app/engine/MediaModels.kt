package com.konmedia.app.engine

import android.net.Uri
import java.util.Locale
import kotlin.math.abs

data class SearchResult(
    val id: String,
    val title: String,
    val uploader: String,
    val durationSec: Long,
    val thumbnailUrl: String?,
    val url: String,
    val officialArtist: Boolean = false,
    val verified: Boolean = false
)

data class FormatOption(
    val id: String,
    val label: String,
    val ext: String,
    val isAudio: Boolean,
    val formatSelector: String,
    val height: Int = 0,
    val filesizeBytes: Long = 0L
)

data class MediaInfo(
    val id: String,
    val title: String,
    val uploader: String,
    val durationSec: Long,
    val thumbnailUrl: String?,
    val url: String,
    val formats: List<FormatOption>
)

enum class DownloadStatus {
    QUEUED,
    DOWNLOADING,
    PAUSED,
    MERGING,
    COMPLETED,
    FAILED,
    CANCELLED
}

data class DownloadJob(
    val id: String,
    val url: String,
    val title: String,
    val format: FormatOption,
    val thumbnailUrl: String?,
    val status: DownloadStatus = DownloadStatus.QUEUED,
    val progress: Float = 0f,
    val speedText: String = "",
    val etaText: String = "",
    val outputUri: Uri? = null,
    val outputName: String? = null,
    val error: String? = null
)

data class LocalMediaItem(
    val id: String,
    val name: String,
    val uri: Uri,
    val isVideo: Boolean,
    val sizeBytes: Long,
    val dateAddedSec: Long,
    val durationMs: Long = 0L
)

private val URL_REGEX = Regex("""https?://[^\s<>'"\]]+""", RegexOption.IGNORE_CASE)

fun formatDuration(sec: Long): String {
    if (sec <= 0L) return "00:00"
    val total = abs(sec)
    val hours = total / 3600L
    val minutes = (total % 3600L) / 60L
    val seconds = total % 60L
    return if (hours > 0L) {
        String.format(Locale.US, "%d:%02d:%02d", hours, minutes, seconds)
    } else {
        String.format(Locale.US, "%02d:%02d", minutes, seconds)
    }
}

fun formatSize(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val kb = bytes / 1024.0
    if (kb < 1.0) return "$bytes B"
    val mb = kb / 1024.0
    if (mb < 1.0) return String.format(Locale.US, "%.0f KB", kb)
    val gb = mb / 1024.0
    if (gb < 1.0) return String.format(Locale.US, "%.1f MB", mb)
    return String.format(Locale.US, "%.2f GB", gb)
}

fun extractFirstUrl(text: String): String? {
    val match = URL_REGEX.find(text)
    if (match != null) {
        val raw = match.value.trimEnd('.', ',', ';', ':', '!', '?', ')', ']', '}', '"', '\'')
        if (raw.startsWith("http://", ignoreCase = true) || raw.startsWith("https://", ignoreCase = true)) {
            return raw
        }
    }
    return SpotifyResolver.extractSpotifyUriAsUrl(text)
}
