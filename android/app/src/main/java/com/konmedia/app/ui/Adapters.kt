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
import com.konmedia.app.engine.MediaRepository
import com.konmedia.app.engine.SearchResult
import com.konmedia.app.engine.formatDuration
import com.konmedia.app.engine.formatSize
import java.util.Locale

private val COLOR_PRIMARY = Color.parseColor("#F4F1EA")
private val COLOR_ACCENT = Color.parseColor("#E04032")
private val COLOR_SUCCESS = Color.parseColor("#5CB87A")
private val COLOR_WARNING = Color.parseColor("#D99B38")
private val COLOR_DANGER = Color.parseColor("#E05A4E")
private val COLOR_MUTED = Color.parseColor("#A6A197")
private val COLOR_STOPPED = Color.parseColor("#706C64")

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
    private val onPause: (DownloadJob) -> Unit,
    private val onResume: (DownloadJob) -> Unit,
    private val onCancel: (DownloadJob) -> Unit,
    private val onRetry: (DownloadJob) -> Unit,
    private val onWatch: (DownloadJob) -> Unit,
    private val onDismiss: (DownloadJob) -> Unit
) : ListAdapter<DownloadJob, DownloadJobAdapter.VH>(DIFF) {

    private val seenJobIds = mutableSetOf<String>()
    private val celebratedJobIds = mutableSetOf<String>()

    class VH(val binding: ItemDownloadJobBinding) : RecyclerView.ViewHolder(binding.root)

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): VH {
        val binding = ItemDownloadJobBinding.inflate(
            LayoutInflater.from(parent.context), parent, false
        )
        KonMotion.attachPressBounce(
            binding.btnJobPause,
            binding.btnJobResume,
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

        bindProgressState(b, job, animateBar = false)

        if (seenJobIds.add(job.id)) {
            KonMotion.animateCardIn(b.root, position, staggerBase = position)
        }
    }

    override fun onBindViewHolder(holder: VH, position: Int, payloads: MutableList<Any>) {
        if (payloads.contains(PAYLOAD_PROGRESS)) {
            bindProgressState(holder.binding, getItem(position), animateBar = true)
        } else {
            super.onBindViewHolder(holder, position, payloads)
        }
    }

    private fun bindProgressState(b: ItemDownloadJobBinding, job: DownloadJob, animateBar: Boolean) {
        val pctFloat = job.progress.coerceIn(0f, 100f)
        val pctInt = pctFloat.toInt()
        val barValue = (pctFloat * 10f).toInt().coerceIn(0, 1000)

        when (job.status) {
            DownloadStatus.QUEUED -> {
                val resuming = job.speedText.isNotBlank() && pctFloat >= 0.2f
                b.tvJobStatus.text = if (job.speedText.isNotBlank()) job.speedText else "Queued"
                b.tvJobStatus.setTextColor(if (resuming) COLOR_PRIMARY else COLOR_MUTED)
                if (resuming) {
                    b.tvJobPercent.text = "$pctInt%"
                    b.tvJobPercent.setTextColor(COLOR_PRIMARY)
                    b.tvJobPercent.visibility = View.VISIBLE
                    b.progressJob.isIndeterminate = false
                    b.progressJob.setProgressCompat(barValue, false)
                    b.progressJob.setIndicatorColor(COLOR_PRIMARY)
                    b.tvJobStats.text = "Picking up where it left off"
                } else {
                    b.tvJobPercent.visibility = View.GONE
                    if (!b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = true
                    b.progressJob.setIndicatorColor(COLOR_ACCENT)
                    b.tvJobStats.text = "Up next"
                }
                b.tvJobSpeed.visibility = View.GONE
                showActions(b, pause = false, resume = false, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.DOWNLOADING -> {
                if (pctFloat < 0.2f) {
                    val stage = job.speedText.takeIf { it.isNotBlank() } ?: "Connecting…"
                    b.tvJobStatus.text = stage
                    b.tvJobStatus.setTextColor(COLOR_PRIMARY)
                    b.tvJobPercent.visibility = View.GONE
                    b.tvJobSpeed.visibility = View.GONE
                    if (!b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = true
                    b.progressJob.setIndicatorColor(COLOR_ACCENT)
                    b.tvJobStats.text = "Getting fastest link"
                } else {
                    val isResuming = job.speedText == "Resuming…"
                    b.tvJobStatus.text = if (isResuming) "Resuming…" else "Downloading"
                    b.tvJobStatus.setTextColor(COLOR_PRIMARY)
                    b.tvJobPercent.text = if (pctFloat < 10f && pctFloat % 1f != 0f) {
                        String.format(Locale.US, "%.1f%%", pctFloat)
                    } else {
                        "$pctInt%"
                    }
                    b.tvJobPercent.setTextColor(COLOR_PRIMARY)
                    b.tvJobPercent.visibility = View.VISIBLE

                    if (b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = false
                    b.progressJob.setProgressCompat(barValue, animateBar)
                    b.progressJob.setIndicatorColor(COLOR_PRIMARY)

                    val speedClean = job.speedText.takeIf { it.isNotBlank() && !it.endsWith("…") }
                    if (speedClean != null) {
                        b.tvJobSpeed.text = speedClean
                        b.tvJobSpeed.visibility = View.VISIBLE
                    } else {
                        b.tvJobSpeed.visibility = View.GONE
                    }
                    b.tvJobStats.text = when {
                        job.etaText.isNotBlank() -> "${job.etaText} left"
                        isResuming -> "Picking up where it left off"
                        else -> "Moving…"
                    }
                }
                showActions(b, pause = true, resume = false, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.PAUSED -> {
                val waitingForWifi = job.speedText == MediaRepository.WIFI_WAIT_LABEL
                b.tvJobStatus.text = if (waitingForWifi) MediaRepository.WIFI_WAIT_LABEL else "Paused"
                b.tvJobStatus.setTextColor(COLOR_WARNING)
                if (pctFloat >= 0.2f) {
                    b.tvJobPercent.text = "$pctInt%"
                    b.tvJobPercent.setTextColor(COLOR_WARNING)
                    b.tvJobPercent.visibility = View.VISIBLE
                } else {
                    b.tvJobPercent.visibility = View.GONE
                }
                b.tvJobSpeed.visibility = View.GONE
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(barValue, false)
                b.progressJob.setIndicatorColor(COLOR_WARNING)
                b.tvJobStats.text = if (waitingForWifi) "Saved · resumes on Wi-Fi" else "Saved · tap Resume to continue"
                showActions(b, pause = false, resume = true, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.MERGING -> {
                b.tvJobStatus.text = "Almost done"
                b.tvJobStatus.setTextColor(COLOR_SUCCESS)
                b.tvJobPercent.text = "99%"
                b.tvJobPercent.setTextColor(COLOR_SUCCESS)
                b.tvJobPercent.visibility = View.VISIBLE
                b.tvJobSpeed.visibility = View.GONE
                if (!b.progressJob.isIndeterminate) b.progressJob.isIndeterminate = true
                b.progressJob.setIndicatorColor(COLOR_SUCCESS)
                b.tvJobStats.text = if (job.speedText.isNotBlank()) job.speedText else "Saving video…"
                showActions(b, pause = false, resume = false, cancel = true, retry = false, watch = false, dismiss = false)
            }

            DownloadStatus.COMPLETED -> {
                b.tvJobStatus.text = "Saved"
                b.tvJobStatus.setTextColor(COLOR_SUCCESS)
                b.tvJobPercent.text = "100%"
                b.tvJobPercent.setTextColor(COLOR_SUCCESS)
                b.tvJobPercent.visibility = View.VISIBLE
                b.tvJobSpeed.visibility = View.GONE
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(1000, animateBar)
                b.progressJob.setIndicatorColor(COLOR_SUCCESS)
                b.tvJobStats.text = job.outputName ?: "Ready to watch"
                val canWatch = job.outputUri != null
                showActions(
                    b,
                    pause = false,
                    resume = false,
                    cancel = false,
                    retry = false,
                    watch = canWatch,
                    dismiss = true
                )
                if (canWatch && celebratedJobIds.add(job.id)) {
                    b.btnJobWatch.alpha = 0f
                    b.btnJobWatch.animate()
                        .alpha(1f)
                        .setDuration(180L)
                        .setInterpolator(android.view.animation.PathInterpolator(0.2f, 0f, 0f, 1f))
                        .start()
                }
            }

            DownloadStatus.FAILED -> {
                b.tvJobStatus.text = if (pctFloat >= 0.2f) "Stopped" else "Failed"
                b.tvJobStatus.setTextColor(COLOR_DANGER)
                if (pctFloat >= 0.2f) {
                    b.tvJobPercent.text = "$pctInt%"
                    b.tvJobPercent.setTextColor(COLOR_DANGER)
                    b.tvJobPercent.visibility = View.VISIBLE
                } else {
                    b.tvJobPercent.visibility = View.GONE
                }
                b.tvJobSpeed.visibility = View.GONE
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(barValue, false)
                b.progressJob.setIndicatorColor(COLOR_DANGER)
                val errText = job.error?.takeIf { it.isNotBlank() } ?: "Error"
                b.tvJobStats.text = if (pctFloat >= 0.2f) "$errText · progress saved" else errText
                showActions(b, pause = false, resume = false, cancel = false, retry = true, watch = false, dismiss = true)
            }

            DownloadStatus.CANCELLED -> {
                b.tvJobStatus.text = "Cancelled"
                b.tvJobStatus.setTextColor(COLOR_STOPPED)
                b.tvJobPercent.visibility = View.GONE
                b.tvJobSpeed.visibility = View.GONE
                b.progressJob.isIndeterminate = false
                b.progressJob.setProgressCompat(barValue, false)
                b.progressJob.setIndicatorColor(COLOR_STOPPED)
                b.tvJobStats.text = ""
                showActions(b, pause = false, resume = false, cancel = false, retry = true, watch = false, dismiss = true)
            }
        }

        b.btnJobPause.setOnClickListener { onPause(job) }
        b.btnJobResume.setOnClickListener { onResume(job) }
        b.btnJobCancel.setOnClickListener { onCancel(job) }
        b.btnJobRetry.setOnClickListener { onRetry(job) }
        b.btnJobWatch.setOnClickListener { onWatch(job) }
        b.btnJobDismiss.setOnClickListener { onDismiss(job) }
    }

    private fun showActions(
        b: ItemDownloadJobBinding,
        pause: Boolean,
        resume: Boolean,
        cancel: Boolean,
        retry: Boolean,
        watch: Boolean,
        dismiss: Boolean
    ) {
        b.btnJobPause.visibility = if (pause) View.VISIBLE else View.GONE
        b.btnJobResume.visibility = if (resume) View.VISIBLE else View.GONE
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
        private const val PAYLOAD_PROGRESS = "progress"

        private val DIFF = object : DiffUtil.ItemCallback<DownloadJob>() {
            override fun areItemsTheSame(oldItem: DownloadJob, newItem: DownloadJob): Boolean =
                oldItem.id == newItem.id

            override fun areContentsTheSame(oldItem: DownloadJob, newItem: DownloadJob): Boolean =
                oldItem == newItem

            override fun getChangePayload(oldItem: DownloadJob, newItem: DownloadJob): Any? {
                return if (oldItem.title == newItem.title &&
                    oldItem.thumbnailUrl == newItem.thumbnailUrl &&
                    oldItem.format == newItem.format
                ) {
                    PAYLOAD_PROGRESS
                } else {
                    null
                }
            }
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

    companion object {
        private val DIFF = object : DiffUtil.ItemCallback<LocalMediaItem>() {
            override fun areItemsTheSame(oldItem: LocalMediaItem, newItem: LocalMediaItem): Boolean =
                oldItem.id == newItem.id && oldItem.uri == newItem.uri

            override fun areContentsTheSame(oldItem: LocalMediaItem, newItem: LocalMediaItem): Boolean =
                oldItem == newItem
        }
    }
}
