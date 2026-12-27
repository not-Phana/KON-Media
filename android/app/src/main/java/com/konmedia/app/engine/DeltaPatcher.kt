package com.konmedia.app.engine

import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.DataInputStream
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.RandomAccessFile
import java.security.MessageDigest
import java.util.zip.GZIPInputStream

/**
 * Pure-Kotlin patcher for KONP v1 binary APK deltas.
 * Reconstructs the exact signed target APK by copying unchanged spans
 * directly from the installed `base.apk` (`applicationInfo.sourceDir`)
 * and splicing in only the newly downloaded bytes from the delta patch.
 */
object DeltaPatcher {

    private val MAGIC = byteArrayOf('K'.code.toByte(), 'O'.code.toByte(), 'N'.code.toByte(), 'P'.code.toByte())
    private const val VERSION = 1
    private const val OP_END = 0
    private const val OP_COPY = 1
    private const val OP_DATA = 2
    private const val IO_BUFFER_BYTES = 128 * 1024

    fun sha256Hex(file: File): String {
        val digest = MessageDigest.getInstance("SHA-256")
        BufferedInputStream(FileInputStream(file), IO_BUFFER_BYTES).use { input ->
            val buf = ByteArray(IO_BUFFER_BYTES)
            while (true) {
                val read = input.read(buf)
                if (read <= 0) break
                digest.update(buf, 0, read)
            }
        }
        return digest.digest().joinToString("") { "%02x".format(it) }
    }

    /**
     * Applies [deltaFile] against [baseApk] and writes the reconstructed APK to [outApk].
     * Verifies magic, version, opcode bounds, and exact output byte length.
     */
    fun apply(
        baseApk: File,
        deltaFile: File,
        outApk: File,
        onProgress: ((pct: Int) -> Unit)? = null
    ) {
        require(baseApk.exists() && baseApk.length() > 0L) { "Installed base APK unavailable" }
        require(deltaFile.exists() && deltaFile.length() > 0L) { "Delta patch missing" }

        val baseLen = baseApk.length()
        val buf = ByteArray(IO_BUFFER_BYTES)
        var written = 0L
        var lastPct = -1

        RandomAccessFile(baseApk, "r").use { baseRaf ->
            GZIPInputStream(BufferedInputStream(FileInputStream(deltaFile), IO_BUFFER_BYTES)).use { gz ->
                DataInputStream(gz).use { input ->
                    val magic = ByteArray(4)
                    input.readFully(magic)
                    if (!magic.contentEquals(MAGIC)) {
                        throw IllegalStateException("Invalid patch header")
                    }
                    val ver = input.readUnsignedByte()
                    if (ver != VERSION) {
                        throw IllegalStateException("Unsupported patch version $ver")
                    }
                    val targetSize = input.readLong()
                    if (targetSize <= 0L) {
                        throw IllegalStateException("Invalid patch target size")
                    }

                    BufferedOutputStream(FileOutputStream(outApk), IO_BUFFER_BYTES).use { output ->
                        while (true) {
                            val op = input.read()
                            if (op == -1 || op == OP_END) break

                            when (op) {
                                OP_COPY -> {
                                    val offset = input.readLong()
                                    val length = input.readInt()
                                    if (offset < 0L || length < 0 || offset > baseLen || length.toLong() > baseLen - offset) {
                                        throw IllegalStateException("Patch copy out of range")
                                    }
                                    baseRaf.seek(offset)
                                    var remaining = length
                                    while (remaining > 0) {
                                        val toRead = minOf(remaining, buf.size)
                                        val read = baseRaf.read(buf, 0, toRead)
                                        if (read <= 0) throw IllegalStateException("Unexpected EOF in base APK")
                                        output.write(buf, 0, read)
                                        remaining -= read
                                        written += read
                                    }
                                }

                                OP_DATA -> {
                                    val length = input.readInt()
                                    if (length < 0) throw IllegalStateException("Invalid patch data length")
                                    var remaining = length
                                    while (remaining > 0) {
                                        val toRead = minOf(remaining, buf.size)
                                        input.readFully(buf, 0, toRead)
                                        output.write(buf, 0, toRead)
                                        remaining -= toRead
                                        written += toRead
                                    }
                                }

                                else -> throw IllegalStateException("Unknown patch opcode $op")
                            }

                            if (onProgress != null && targetSize > 0L) {
                                val pct = ((written * 100L) / targetSize).toInt().coerceIn(0, 100)
                                if (pct != lastPct && (pct == 100 || pct - lastPct >= 2)) {
                                    lastPct = pct
                                    onProgress(pct)
                                }
                            }
                        }
                        output.flush()
                    }

                    if (written != targetSize) {
                        throw IllegalStateException("Patched APK size mismatch ($written vs $targetSize)")
                    }
                }
            }
        }
    }
}
