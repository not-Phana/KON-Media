package com.konmedia.app.engine

import android.content.ContentResolver
import android.content.ContentUris
import android.content.Context
import android.media.MediaMetadataRetriever
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File
import java.util.Locale

object LocalLibrary {

    private val VIDEO_EXTS = setOf("mp4", "webm", "mkv", "mov", "avi", "3gp", "m4v")
    private val AUDIO_EXTS = setOf("mp3", "m4a", "wav", "ogg", "flac", "aac", "opus")
    private val MEDIA_EXTS = VIDEO_EXTS + AUDIO_EXTS

    suspend fun listMedia(context: Context, filter: String = "all"): List<LocalMediaItem> =
        withContext(Dispatchers.IO) {
            val items = mutableListOf<LocalMediaItem>()
            val seenKeys = mutableSetOf<String>()

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                scanMediaStoreDownloads(context, items, seenKeys)
            } else {
                val publicDir = File(
                    Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS),
                    MediaRepository.PUBLIC_FOLDER_NAME
                )
                scanDirectory(publicDir, items, seenKeys)
            }

            // Also include app-specific fallback folder if any files were placed there.
            val fallbackDir = File(
                context.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS),
                MediaRepository.PUBLIC_FOLDER_NAME
            )
            scanDirectory(fallbackDir, items, seenKeys)

            val normalizedFilter = filter.lowercase(Locale.US)
            items
                .filter { item ->
                    when (normalizedFilter) {
                        "video" -> item.isVideo
                        "audio" -> !item.isVideo
                        else -> true
                    }
                }
                .sortedByDescending { it.dateAddedSec }
        }

    suspend fun delete(context: Context, item: LocalMediaItem): Boolean = withContext(Dispatchers.IO) {
        try {
            when (item.uri.scheme) {
                ContentResolver.SCHEME_CONTENT -> {
                    context.contentResolver.delete(item.uri, null, null) > 0
                }
                ContentResolver.SCHEME_FILE -> {
                    val path = item.uri.path ?: return@withContext false
                    val file = File(path)
                    val deleted = !file.exists() || file.delete()
                    if (deleted) {
                        MediaScannerConnection.scanFile(
                            context.applicationContext,
                            arrayOf(path),
                            null,
                            null
                        )
                    }
                    deleted
                }
                else -> false
            }
        } catch (_: Throwable) {
            false
        }
    }

    fun getShareUri(context: Context, item: LocalMediaItem): Uri {
        return when (item.uri.scheme) {
            ContentResolver.SCHEME_CONTENT -> item.uri
            ContentResolver.SCHEME_FILE -> {
                val path = item.uri.path ?: return item.uri
                val file = File(path)
                runCatching {
                    FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
                }.getOrDefault(item.uri)
            }
            else -> item.uri
        }
    }

    private fun scanMediaStoreDownloads(
        context: Context,
        out: MutableList<LocalMediaItem>,
        seenKeys: MutableSet<String>
    ) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return

        val projection = arrayOf(
            MediaStore.Downloads._ID,
            MediaStore.Downloads.DISPLAY_NAME,
            MediaStore.Downloads.MIME_TYPE,
            MediaStore.Downloads.SIZE,
            MediaStore.Downloads.DATE_ADDED,
            MediaStore.Downloads.DURATION
        )
        val selection = "${MediaStore.Downloads.RELATIVE_PATH} LIKE ? AND ${MediaStore.Downloads.IS_PENDING} = 0"
        val selectionArgs = arrayOf("%${MediaRepository.PUBLIC_FOLDER_NAME}%")
        val sortOrder = "${MediaStore.Downloads.DATE_ADDED} DESC"

        runCatching {
            context.contentResolver.query(
                MediaStore.Downloads.EXTERNAL_CONTENT_URI,
                projection,
                selection,
                selectionArgs,
                sortOrder
            )?.use { cursor ->
                val idCol = cursor.getColumnIndexOrThrow(MediaStore.Downloads._ID)
                val nameCol = cursor.getColumnIndexOrThrow(MediaStore.Downloads.DISPLAY_NAME)
                val mimeCol = cursor.getColumnIndexOrThrow(MediaStore.Downloads.MIME_TYPE)
                val sizeCol = cursor.getColumnIndexOrThrow(MediaStore.Downloads.SIZE)
                val dateCol = cursor.getColumnIndexOrThrow(MediaStore.Downloads.DATE_ADDED)
                val durationCol = cursor.getColumnIndex(MediaStore.Downloads.DURATION)

                while (cursor.moveToNext()) {
                    val id = cursor.getLong(idCol)
                    val name = cursor.getString(nameCol) ?: continue
                    val mime = cursor.getString(mimeCol).orEmpty().lowercase(Locale.US)
                    val size = cursor.getLong(sizeCol)
                    val dateAdded = cursor.getLong(dateCol)
                    val durationMs = if (durationCol >= 0 && !cursor.isNull(durationCol)) {
                        cursor.getLong(durationCol).coerceAtLeast(0L)
                    } else {
                        0L
                    }

                    val ext = name.substringAfterLast('.', "").lowercase(Locale.US)
                    val isVideo = when {
                        mime.startsWith("video/") -> true
                        mime.startsWith("audio/") -> false
                        ext in VIDEO_EXTS -> true
                        ext in AUDIO_EXTS -> false
                        else -> continue
                    }

                    if (size <= 0L) continue
                    val dedupKey = "${name.lowercase(Locale.US)}:$size"
                    if (!seenKeys.add(dedupKey)) continue

                    val uri = ContentUris.withAppendedId(MediaStore.Downloads.EXTERNAL_CONTENT_URI, id)
                    out.add(
                        LocalMediaItem(
                            id = id.toString(),
                            name = name,
                            uri = uri,
                            isVideo = isVideo,
                            sizeBytes = size,
                            dateAddedSec = dateAdded,
                            durationMs = durationMs
                        )
                    )
                }
            }
        }
    }

    private fun scanDirectory(
        dir: File,
        out: MutableList<LocalMediaItem>,
        seenKeys: MutableSet<String>
    ) {
        if (!dir.exists() || !dir.isDirectory) return
        val files = dir.listFiles() ?: return

        for (file in files) {
            if (!file.isFile || file.length() <= 0L) continue
            val ext = file.extension.lowercase(Locale.US)
            if (ext !in MEDIA_EXTS) continue

            val size = file.length()
            val dedupKey = "${file.name.lowercase(Locale.US)}:$size"
            if (!seenKeys.add(dedupKey)) continue

            val isVideo = ext in VIDEO_EXTS
            val durationMs = readDurationMs(file.absolutePath)

            out.add(
                LocalMediaItem(
                    id = file.absolutePath.hashCode().toUInt().toString(16),
                    name = file.name,
                    uri = Uri.fromFile(file),
                    isVideo = isVideo,
                    sizeBytes = size,
                    dateAddedSec = file.lastModified() / 1000L,
                    durationMs = durationMs
                )
            )
        }
    }

    private fun readDurationMs(path: String): Long {
        val retriever = MediaMetadataRetriever()
        return try {
            retriever.setDataSource(path)
            retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)?.toLongOrNull() ?: 0L
        } catch (_: Throwable) {
            0L
        } finally {
            runCatching { retriever.release() }
        }
    }
}
