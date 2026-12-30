package com.konmedia.app.engine

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.LruCache
import android.widget.ImageView
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.util.WeakHashMap

object ImageCache {
    private const val MAX_CACHE_BYTES = 32 * 1024 * 1024
    private const val MAX_IMAGE_BYTES = 8 * 1024 * 1024
    private const val TARGET_MAX_DIMENSION = 640
    private const val TARGET_SAVER_DIMENSION = 320

    @Volatile
    var dataSaverEnabled: Boolean = false

    private val YT_IMG_REGEX = Regex("""/(maxresdefault|sddefault|hqdefault|hq720|0)\.(jpg|webp)(\?.*)?$""", RegexOption.IGNORE_CASE)
    private val GOOGLE_AVATAR_REGEX = Regex("""=s(800|512|400|240|176|160)(?=-|$)""", RegexOption.IGNORE_CASE)
    private val SC_ART_REGEX = Regex("""-(t500x500|t300x300|original|crop)\.""", RegexOption.IGNORE_CASE)

    fun optimizeThumbnailUrl(url: String, dataSaver: Boolean): String {
        if (!dataSaver) return url
        return when {
            url.contains("ytimg.com/vi", ignoreCase = true) ->
                url.replace(YT_IMG_REGEX, "/mqdefault.jpg")
            url.contains("yt3.ggpht.com", ignoreCase = true) ||
                url.contains("googleusercontent.com", ignoreCase = true) ->
                url.replace(GOOGLE_AVATAR_REGEX, "=s88")
            url.contains("sndcdn.com", ignoreCase = true) ->
                url.replace(SC_ART_REGEX, "-large.")
            else -> url
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val viewTags = WeakHashMap<ImageView, String>()

    private val memoryCache = object : LruCache<String, Bitmap>(MAX_CACHE_BYTES) {
        override fun sizeOf(key: String, value: Bitmap): Int = value.byteCount
    }

    fun load(imageView: ImageView, url: String?) {
        val rawUrl = url?.trim()?.takeIf { it.startsWith("http://") || it.startsWith("https://") }
        val cleanUrl = rawUrl?.let { optimizeThumbnailUrl(it, dataSaverEnabled) }
        synchronized(viewTags) {
            if (cleanUrl == null) {
                viewTags.remove(imageView)
            } else {
                viewTags[imageView] = cleanUrl
            }
        }

        imageView.animate().cancel()

        if (cleanUrl == null) {
            imageView.alpha = 1f
            imageView.setImageDrawable(null)
            return
        }

        val cached = memoryCache.get(cleanUrl)
        if (cached != null && !cached.isRecycled) {
            imageView.alpha = 1f
            imageView.setImageBitmap(cached)
            return
        }

        imageView.setImageDrawable(null)

        scope.launch {
            val bitmap = fetchBitmap(cleanUrl, if (dataSaverEnabled) TARGET_SAVER_DIMENSION else TARGET_MAX_DIMENSION)
            if (bitmap != null) {
                memoryCache.put(cleanUrl, bitmap)
            }
            withContext(Dispatchers.Main) {
                val expected = synchronized(viewTags) { viewTags[imageView] }
                if (expected == cleanUrl && bitmap != null && !bitmap.isRecycled) {
                    imageView.alpha = 0f
                    imageView.setImageBitmap(bitmap)
                    imageView.animate().alpha(1f).setDuration(120L).start()
                }
            }
        }
    }

    private fun fetchBitmap(urlString: String, maxDim: Int): Bitmap? {
        var connection: HttpURLConnection? = null
        return try {
            val conn = (URL(urlString).openConnection() as HttpURLConnection).apply {
                connectTimeout = 5_000
                readTimeout = 7_000
                instanceFollowRedirects = true
                setRequestProperty("User-Agent", "KON-Media-Android/1.24")
            }
            connection = conn
            if (conn.responseCode !in 200..299) return null

            val bytes = conn.inputStream.use { input ->
                val out = ByteArrayOutputStream()
                val buffer = ByteArray(16 * 1024)
                var total = 0
                while (true) {
                    val read = input.read(buffer)
                    if (read <= 0) break
                    total += read
                    if (total > MAX_IMAGE_BYTES) return null
                    out.write(buffer, 0, read)
                }
                out.toByteArray()
            }

            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            val sampleSize = computeInSampleSize(bounds.outWidth, bounds.outHeight, maxDim)

            val decodeOpts = BitmapFactory.Options().apply {
                inSampleSize = sampleSize
                inPreferredConfig = Bitmap.Config.RGB_565
            }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts)
        } catch (_: Throwable) {
            null
        } finally {
            connection?.disconnect()
        }
    }

    private fun computeInSampleSize(width: Int, height: Int, maxDim: Int): Int {
        if (width <= 0 || height <= 0) return 1
        var sample = 1
        val largest = maxOf(width, height)
        while (largest / sample > maxDim) {
            sample *= 2
        }
        return sample
    }
}
