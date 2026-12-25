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
    private const val MAX_CACHE_BYTES = 24 * 1024 * 1024
    private const val MAX_IMAGE_BYTES = 8 * 1024 * 1024
    private const val TARGET_MAX_DIMENSION = 640

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val viewTags = WeakHashMap<ImageView, String>()

    private val memoryCache = object : LruCache<String, Bitmap>(MAX_CACHE_BYTES) {
        override fun sizeOf(key: String, value: Bitmap): Int = value.byteCount
    }

    fun load(imageView: ImageView, url: String?) {
        val cleanUrl = url?.trim()?.takeIf { it.startsWith("http://") || it.startsWith("https://") }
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
            val bitmap = fetchBitmap(cleanUrl)
            if (bitmap != null) {
                memoryCache.put(cleanUrl, bitmap)
            }
            withContext(Dispatchers.Main) {
                val expected = synchronized(viewTags) { viewTags[imageView] }
                if (expected == cleanUrl && bitmap != null && !bitmap.isRecycled) {
                    imageView.alpha = 0f
                    imageView.setImageBitmap(bitmap)
                    imageView.animate().alpha(1f).setDuration(180L).start()
                }
            }
        }
    }

    private fun fetchBitmap(urlString: String): Bitmap? {
        var connection: HttpURLConnection? = null
        return try {
            val conn = (URL(urlString).openConnection() as HttpURLConnection).apply {
                connectTimeout = 8_000
                readTimeout = 10_000
                instanceFollowRedirects = true
                setRequestProperty("User-Agent", "KON-Media-Android/1.0")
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
            val sampleSize = computeInSampleSize(bounds.outWidth, bounds.outHeight, TARGET_MAX_DIMENSION)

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
