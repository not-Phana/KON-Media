package com.konmedia.app.ui

import android.content.res.ColorStateList
import android.graphics.Color
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import com.konmedia.app.R
import com.konmedia.app.databinding.ItemDownloadJobBinding
import com.konmedia.app.databinding.ItemLibraryMediaBinding
import com.konmedia.app.databinding.ItemSearchResultBinding
import com.konmedia.app.engine.DownloadJob
import com.konmedia.app.engine.DownloadStatus
import com.konmedia.app.engine.ImageCache
import com.konmedia.app.engine.LocalMediaItem
import com.konmedia.app.engine.SearchResult
import com.konmedia.app.engine.formatDuration
import com.konmedia.app.engine.formatSize
import java.util.Locale

private val COLOR_PRIMARY = Color.parseColor("#FAFAFA")
private val COLOR_ACCENT = Color.parseColor("#FF3B30")
private val COLOR_SUCCESS = Color.parseColor("#22C55E")
private val COLOR_DANGER = Color.parseColor("#EF4444")
private val COLOR_MUTED = Color.parseColor("#A1A1AA")
private val COLOR_STOPPED = Color.parseColor("#71717A")

class SearchResultAdapter(
    private val onWatch: (SearchResult) -> Unit,
    private val onGet: (SearchResult) -> Unit
) : ListAdapter<SearchResult, SearchResultAdapter.VH>(DIFF) {

    private var lastAnimatedPosition = -1

    class VH(val binding: ItemSearchResultBinding) : RecyclerView.ViewHolder(binding.root)

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): VH {
        val binding = ItemSearchResultBinding.inflate(
            LayoutInflater.from(parent.context), parent, false
        )
        KonMotion.attachPressBounce(binding.btnWatch, binding.btnGet, downScale = 0.93f)
        return VH(binding)
    }

    override fun onBindViewHolder(holder: VH, position: Int) {
        val item = getItem(position)
        val b = holder.binding

        b.tvTitle.text = item.title
        val durationText = if (item.durationSec > 0L) formatDuration(item.durationSec) else ""
        if (durationText.isNotEmpty()) {
            b.tvDuration.text = durationText
            b.tvDuration.visibility = View.VISIBLE
        } else {
            b.tvDuration.visibility = View.GONE
        }

        b.tvMeta.text = item.uploader.ifBlank { "" }
        b.tvMeta.visibility = if (item.uploader.isBlank()) View.GONE else View.VISIBLE

        ImageCache.load(b.ivThumb, item.thumbnailUrl)

        b.btnWatch.setOnClickListener { onWatch(item) }
        b.btnGet.setOnClickListener { onGet(item) }
        b.root.setOnClickListener { onGet(item) }

        if (position > lastAnimatedPosition) {
            KonMotion.animateCardIn(b.root, position, staggerBase = (lastAnimatedPosition + 1).coerceAtLeast(0))
            lastAnimatedPosition = position
        }
    }

    fun resetAnimations() {
        lastAnimatedPosition = -1
    }

    companion object {
        private val DIFF = object : DiffUtil.ItemCallback<SearchResult>() {
            override fun areItemsTheSame(oldItem: SearchResult, newItem: SearchResult): Boolean =
                oldItem.id == newItem.id && oldItem.url == newItem.url

            override fun areContentsTheSame(oldItem: SearchResult, newItem: SearchResult): Boolean =
                oldItem == newItem
        }
    }
}

class DownloadJobAdapter(
    private val onCancel: (DownloadJob) -> Unit,
    private val onRetry: (DownloadJob) -> Unit,
    private val onWatch: (DownloadJob) -> Unit,
    private val onDismiss: (DownloadJob) -> Unit
) : ListAdapter<DownloadJob, DownloadJobAdapter.VH>(DIFF) {

    class VH(val binding: ItemDownloadJobBinding) : RecyclerView.ViewHolder(binding.root)

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): VH {
        val binding = ItemDownloadJobBinding.inflate(
            LayoutInflater.from(parent.context), parent, false
        )
        KonMotion.attachPressBounce(
            binding.btnJobCancel,
            binding.btnJobRetry,
            binding.btnJobWatch,
            binding.btnJobDismiss,
            downScale = 0.92f
        )
        return VH(binding)
    }

    override fun onBindViewHolder(holder: VH, position: Int) {
        val job = getItem(position)
        val b = holder.binding

        b.tvJobTitle.text = job.title
        b.tvJobFormat.text = shortFormatLabel(job.format.label, job.format.ext)

        if (!job.thumbnailUrl.isNullOrBlank()) {
            b.ivJobThumb.visibility = View.VISIBLE
            b.ivJobIcon.visibility = View.GONE
            ImageCache.load(b.ivJobThumb, job.thumbnailUrl)
        } else {
            b.ivJobThumb.setImageDrawable(null)
            b.ivJobThumb.visibility = View.GONE
            b.ivJobIcon.visibility = View.VISIBLE
            b.ivJobIcon.setImageResource(
                if (job.format.isAudio) R.drawable.ic_kon_audio else R.drawable.ic_kon_video
            )
            b.ivJobIcon.imageTintList = ColorStateList.valueOf(COLOR_MUTED)
        }

        val pct = job.progress.toInt().coerceIn(0, 100)
        when (job.status) {
            DownloadStatus.QUEUED -> {
                b.tvJobStatus.text = "Queued"
                b.tvJobStatus.setTextColor(COLOR_MUTED)
                b.progressJob.isIndeterminate = true
                b.progressJob.setIndicatorColor(COLOR_ACCENT)
                b.tvJobStats.text = "Waiting"
                showActions(b, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.DOWNLOADING -> {
                if (pct == 0) {
                    b.tvJobStatus.text = job.speedText.ifBlank { "Starting…" }
                    b.tvJobStatus.setTextColor(COLOR_MUTED)
                    if (!b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = true
                    b.progressJob.setIndicatorColor(COLOR_PRIMARY)
                    b.tvJobStats.text = ""
                } else {
                    b.tvJobStatus.text = "Downloading"
                    b.tvJobStatus.setTextColor(COLOR_PRIMARY)
                    if (b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = false
                    b.progressJob.setProgressCompat(pct, true)
                    b.progressJob.setIndicatorColor(COLOR_PRIMARY)
                    val stats = buildList {
                        add("$pct%")
                        if (job.speedText.isNotBlank() && !job.speedText.endsWith("…")) add(job.speedText)
                        if (job.etaText.isNotBlank()) add(job.etaText)
                    }.joinToString(" · ")
                    b.tvJobStats.text = stats
                }
                showActions(b, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.MERGING -> {
                b.tvJobStatus.text = "Merging"
                b.tvJobStatus.setTextColor(COLOR_ACCENT)
                b.progressJob.isIndeterminate = true
                b.progressJob.setIndicatorColor(COLOR_ACCENT)
                b.tvJobStats.text = "Finalizing"
                showActions(b, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.COMPLETED -> {
                b.tvJobStatus.text = "Saved"
                b.tvJobStatus.setTextColor(COLOR_SUCCESS)
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(100, false)
                b.progressJob.setIndicatorColor(COLOR_SUCCESS)
                b.tvJobStats.text = job.outputName ?: "100%"
                showActions(
                    b,
                    cancel = false,
                    retry = false,
                    watch = job.outputUri != null,
                    dismiss = true
                )
            }

            DownloadStatus.FAILED -> {
                b.tvJobStatus.text = "Failed"
                b.tvJobStatus.setTextColor(COLOR_DANGER)
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(pct, false)
                b.progressJob.setIndicatorColor(COLOR_DANGER)
                b.tvJobStats.text = job.error?.takeIf { it.isNotBlank() } ?: "Error"
                showActions(b, cancel = false, retry = true, watch = false, dismiss = true)
            }

            DownloadStatus.CANCELLED -> {
                b.tvJobStatus.text = "Cancelled"
                b.tvJobStatus.setTextColor(COLOR_STOPPED)
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(pct, false)
                b.progressJob.setIndicatorColor(COLOR_STOPPED)
                b.tvJobStats.text = ""
                showActions(b, cancel = false, retry = true, watch = false, dismiss = true)
            }
        }

        b.btnJobCancel.setOnClickListener { onCancel(job) }
        b.btnJobRetry.setOnClickListener { onRetry(job) }
        b.btnJobWatch.setOnClickListener { onWatch(job) }
        b.btnJobDismiss.setOnClickListener { onDismiss(job) }
    }

    private fun showActions(
        b: ItemDownloadJobBinding,
        cancel: Boolean,
        retry: Boolean,
        watch: Boolean,
        dismiss: Boolean
    ) {
        b.btnJobCancel.visibility = if (cancel) View.VISIBLE else View.GONE
        b.btnJobRetry.visibility = if (retry) View.VISIBLE else View.GONE
        b.btnJobWatch.visibility = if (watch) View.VISIBLE else View.GONE
        b.btnJobDismiss.visibility = if (dismiss) View.VISIBLE else View.GONE
    }

    private fun shortFormatLabel(label: String, ext: String): String {
        val clean = label.trim()
        return when {
            clean.contains("1080") -> "1080p"
            clean.contains("720") -> "720p"
            clean.contains("480") -> "480p"
            clean.contains("360") -> "360p"
            clean.equals("Audio MP3", ignoreCase = true) -> "MP3"
            clean.equals("Audio M4A", ignoreCase = true) -> "M4A"
            clean.isNotEmpty() -> clean
            else -> ext.uppercase(Locale.ROOT)
        }
    }

    companion object {
        private val DIFF = object : DiffUtil.ItemCallback<DownloadJob>() {
            override fun areItemsTheSame(oldItem: DownloadJob, newItem: DownloadJob): Boolean =
                oldItem.id == newItem.id

            override fun areContentsTheSame(oldItem: DownloadJob, newItem: DownloadJob): Boolean =
                oldItem == newItem
        }
    }
}

class LibraryMediaAdapter(
    private val onPlay: (LocalMediaItem) -> Unit,
    private val onShare: (LocalMediaItem) -> Unit,
    private val onDelete: (LocalMediaItem) -> Unit
) : ListAdapter<LocalMediaItem, LibraryMediaAdapter.VH>(DIFF) {

    private var lastAnimatedPosition = -1

    class VH(val binding: ItemLibraryMediaBinding) : RecyclerView.ViewHolder(binding.root)

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): VH {
        val binding = ItemLibraryMediaBinding.inflate(
            LayoutInflater.from(parent.context), parent, false
        )
        KonMotion.attachPressBounce(binding.btnShare, binding.btnDelete, downScale = 0.9f)
        return VH(binding)
    }

    override fun onBindViewHolder(holder: VH, position: Int) {
        val item = getItem(position)
        val b = holder.binding

        b.tvMediaName.text = item.name.substringBeforeLast('.')
        val ext = item.name.substringAfterLast('.', if (item.isVideo) "MP4" else "M4A")
            .uppercase(Locale.ROOT)
        val metaParts = buildList {
            add(ext)
            if (item.sizeBytes > 0L) add(formatSize(item.sizeBytes))
            val durSec = item.durationMs / 1000L
            if (durSec > 0L) add(formatDuration(durSec))
        }
        b.tvMediaMeta.text = metaParts.joinToString(" · ")

        b.ivMediaType.setImageResource(
            if (item.isVideo) R.drawable.ic_kon_video else R.drawable.ic_kon_audio
        )
        b.ivMediaType.imageTintList = ColorStateList.valueOf(COLOR_MUTED)

        b.root.setOnClickListener { onPlay(item) }
        b.btnShare.setOnClickListener { onShare(item) }
        b.btnDelete.setOnClickListener { onDelete(item) }

        if (position > lastAnimatedPosition) {
            KonMotion.animateCardIn(b.root, position, staggerBase = (lastAnimatedPosition + 1).coerceAtLeast(0))
            lastAnimatedPosition = position
        }
    }

    fun resetAnimations() {
        lastAnimatedPosition = -1
    }

    companion object {
        private val DIFF = object : DiffUtil.ItemCallback<LocalMediaItem>() {
            override fun areItemsTheSame(oldItem: LocalMediaItem, newItem: LocalMediaItem): Boolean =
                oldItem.id == newItem.id && oldItem.uri == newItem.uri

            override fun areContentsTheSame(oldItem: LocalMediaItem, newItem: LocalMediaItem): Boolean =
                oldItem == newItem
        }
    }
}
