package com.konmedia.app.engine

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.util.UUID

class DownloadService : Service() {

    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val activeWorkers = java.util.concurrent.atomic.AtomicInteger(0)
    private val maxConcurrentWorkers = 2
    private lateinit var notificationManager: NotificationManager

    private val runningJobIds: MutableSet<String> = java.util.Collections.newSetFromMap(java.util.concurrent.ConcurrentHashMap())
    private var connectivityManager: android.net.ConnectivityManager? = null
    private var networkCallback: android.net.ConnectivityManager.NetworkCallback? = null

    override fun onCreate() {
        super.onCreate()
        notificationManager = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        ensureNotificationChannel()
        registerWifiWatcher()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun registerWifiWatcher() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? android.net.ConnectivityManager ?: return
        connectivityManager = cm
        val callback = object : android.net.ConnectivityManager.NetworkCallback() {
            override fun onLost(network: android.net.Network) {
                enforceWifiOnlyIfNeeded()
            }

            override fun onCapabilitiesChanged(
                network: android.net.Network,
                networkCapabilities: android.net.NetworkCapabilities
            ) {
                enforceWifiOnlyIfNeeded()
            }

            override fun onUnavailable() {
                enforceWifiOnlyIfNeeded()
            }
        }
        networkCallback = callback
        runCatching {
            cm.registerDefaultNetworkCallback(callback)
        }
    }

    private fun unregisterWifiWatcher() {
        val cb = networkCallback ?: return
        networkCallback = null
        runCatching { connectivityManager?.unregisterNetworkCallback(cb) }
    }

    private fun enforceWifiOnlyIfNeeded(): Boolean {
        if (!AppPrefs(applicationContext).wifiOnly) return false
        if (MediaRepository.isOnWifi(applicationContext)) return false
        pauseAllForWifi()
        return true
    }

    private fun pauseAllForWifi() {
        val affected = ArrayList<DownloadJob>()
        _jobs.update { list ->
            list.map { existing ->
                if (existing.status in PAUSABLE_STATUSES) {
                    val paused = existing.copy(
                        status = DownloadStatus.PAUSED,
                        speedText = MediaRepository.WIFI_WAIT_LABEL,
                        etaText = "",
                        error = null
                    )
                    affected.add(paused)
                    paused
                } else {
                    existing
                }
            }
        }
        affected.forEach { paused ->
            MediaRepository.pauseForWifi(paused.id)
            showPausedNotification(paused)
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_PAUSE -> {
                val jobId = intent.getStringExtra(EXTRA_JOB_ID)
                if (!jobId.isNullOrBlank()) {
                    handlePause(jobId)
                }
            }

            ACTION_RESUME -> {
                val jobId = intent.getStringExtra(EXTRA_JOB_ID)
                if (!jobId.isNullOrBlank()) {
                    handleResume(jobId)
                }
            }

            ACTION_CANCEL -> {
                val jobId = intent.getStringExtra(EXTRA_JOB_ID)
                if (!jobId.isNullOrBlank()) {
                    handleCancel(jobId)
                }
            }

            ACTION_ENFORCE_WIFI -> {
                enforceWifiOnlyIfNeeded()
            }
        }

        enforceWifiOnlyIfNeeded()

        val activeJob = _jobs.value.firstOrNull {
            it.status == DownloadStatus.DOWNLOADING || it.status == DownloadStatus.MERGING
        } ?: _jobs.value.firstOrNull { it.status == DownloadStatus.QUEUED }

        promoteToForeground(buildProgressNotification(activeJob))

        if (activeJob == null && activeWorkers.get() == 0) {
            ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
            stopSelf(startId)
            return START_NOT_STICKY
        }

        startQueueWorkersIfNeeded()
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        unregisterWifiWatcher()
        serviceScope.cancel()
        super.onDestroy()
    }

    private fun claimNextQueuedJob(): DownloadJob? {
        if (enforceWifiOnlyIfNeeded()) return null
        var claimed: DownloadJob? = null
        _jobs.update { list ->
            val idx = list.indexOfFirst { it.status == DownloadStatus.QUEUED && it.id !in runningJobIds }
            if (idx == -1) {
                list
            } else {
                val started = list[idx].copy(status = DownloadStatus.DOWNLOADING, error = null)
                runningJobIds.add(started.id)
                claimed = started
                list.toMutableList().apply { set(idx, started) }
            }
        }
        claimed?.let { cancelStatusNotification(it.id) }
        return claimed
    }

    private fun startQueueWorkersIfNeeded() {
        if (enforceWifiOnlyIfNeeded()) return
        while (
            activeWorkers.get() < maxConcurrentWorkers &&
            _jobs.value.any { it.status == DownloadStatus.QUEUED && it.id !in runningJobIds }
        ) {
            val workerNum = activeWorkers.incrementAndGet()
            if (workerNum > maxConcurrentWorkers) {
                activeWorkers.decrementAndGet()
                return
            }
            serviceScope.launch {
                try {
                    while (true) {
                        val next = claimNextQueuedJob() ?: break
                        try {
                            var lastNotifyMs = 0L
                            var lastNotifyStatus: DownloadStatus? = null
                            val finalState = MediaRepository.download(applicationContext, next) { progressJob ->
                                updateJob(progressJob)
                                if (progressJob.status == DownloadStatus.DOWNLOADING ||
                                    progressJob.status == DownloadStatus.MERGING
                                ) {
                                    val now = System.currentTimeMillis()
                                    if (progressJob.status != lastNotifyStatus || now - lastNotifyMs >= 500L) {
                                        lastNotifyMs = now
                                        lastNotifyStatus = progressJob.status
                                        notificationManager.notify(
                                            NOTIFICATION_ID_PROGRESS,
                                            buildProgressNotification(progressJob)
                                        )
                                    }
                                }
                            }

                            updateJob(finalState)
                            when (finalState.status) {
                                DownloadStatus.COMPLETED -> showCompletionNotification(finalState, success = true)
                                DownloadStatus.FAILED -> showCompletionNotification(finalState, success = false)
                                DownloadStatus.PAUSED -> {
                                    val stillPaused = _jobs.value.any { it.id == finalState.id && it.status == DownloadStatus.PAUSED }
                                    if (stillPaused) {
                                        showPausedNotification(finalState)
                                    }
                                }
                                else -> Unit
                            }
                        } finally {
                            runningJobIds.remove(next.id)
                        }
                        if (_jobs.value.any { it.status == DownloadStatus.QUEUED && it.id !in runningJobIds }) {
                            continue
                        }
                    }
                } finally {
                    val remaining = activeWorkers.decrementAndGet()
                    if (!enforceWifiOnlyIfNeeded() &&
                        _jobs.value.any { it.status == DownloadStatus.QUEUED && it.id !in runningJobIds }
                    ) {
                        startQueueWorkersIfNeeded()
                    } else if (remaining == 0 && _jobs.value.none { it.status == DownloadStatus.QUEUED }) {
                        ServiceCompat.stopForeground(this@DownloadService, ServiceCompat.STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    }
                }
            }
        }
    }

    private fun handlePause(jobId: String) {
        _jobs.update { list ->
            list.map { existing ->
                if (existing.id == jobId && existing.status in PAUSABLE_STATUSES) {
                    existing.copy(
                        status = DownloadStatus.PAUSED,
                        speedText = "",
                        etaText = "",
                        error = null
                    )
                } else {
                    existing
                }
            }
        }
        MediaRepository.pause(jobId)
    }

    private fun handleResume(jobId: String) {
        if (AppPrefs(applicationContext).wifiOnly && !MediaRepository.isOnWifi(applicationContext)) {
            var blockedJob: DownloadJob? = null
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == jobId && existing.status == DownloadStatus.PAUSED) {
                        val updated = existing.copy(
                            speedText = MediaRepository.WIFI_WAIT_LABEL,
                            etaText = "",
                            error = null
                        )
                        blockedJob = updated
                        updated
                    } else {
                        existing
                    }
                }
            }
            blockedJob?.let { showPausedNotification(it) }
            return
        }
        _jobs.update { list ->
            list.map { existing ->
                if (existing.id == jobId && existing.status == DownloadStatus.PAUSED) {
                    existing.copy(
                        status = DownloadStatus.QUEUED,
                        speedText = "Resuming…",
                        etaText = "",
                        error = null
                    )
                } else {
                    existing
                }
            }
        }
        cancelStatusNotification(jobId)
    }

    private fun handleCancel(jobId: String) {
        _jobs.update { list ->
            list.map { existing ->
                if (existing.id == jobId && (existing.status in ACTIVE_STATUSES || existing.status == DownloadStatus.PAUSED)) {
                    existing.copy(
                        status = DownloadStatus.CANCELLED,
                        speedText = "",
                        etaText = "",
                        error = null
                    )
                } else {
                    existing
                }
            }
        }
        cancelStatusNotification(jobId)
        MediaRepository.cancel(jobId)
        MediaRepository.discardTemp(applicationContext, jobId)
    }

    private fun cancelStatusNotification(jobId: String) {
        runCatching {
            val notifyId = (jobId.hashCode() and 0x3FFFFFFF) + 1000
            notificationManager.cancel(notifyId)
        }
    }

    private fun promoteToForeground(notification: Notification) {
        val fgsType = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIFICATION_ID_PROGRESS, notification, fgsType)
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(
                CHANNEL_ID,
                "Downloads",
                NotificationManager.IMPORTANCE_LOW
            ).apply {
                description = "Media downloads"
                setShowBadge(false)
                setSound(null, null)
                enableVibration(false)
            }
            notificationManager.createNotificationChannel(channel)
        }
    }

    private fun buildProgressNotification(job: DownloadJob?): Notification {
        val title = job?.title ?: "KON Media"
        val progress = job?.progress?.toInt()?.coerceIn(0, 100) ?: 0
        val indeterminate = job == null || job.status == DownloadStatus.MERGING ||
            (job.status == DownloadStatus.DOWNLOADING && progress == 0)

        val contentText = when (job?.status) {
            DownloadStatus.MERGING -> "Merging..."
            DownloadStatus.DOWNLOADING -> listOfNotNull(
                if (progress > 0) "$progress%" else null,
                job.speedText.takeIf { it.isNotBlank() },
                job.etaText.takeIf { it.isNotBlank() }
            ).joinToString(" · ").ifEmpty { "Downloading..." }
            DownloadStatus.QUEUED -> "Queued"
            else -> "Preparing..."
        }

        val builder = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_sys_download)
            .setContentTitle(title)
            .setContentText(contentText)
            .setProgress(100, progress, indeterminate)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setContentIntent(createOpenAppPendingIntent())

        if (job != null) {
            if (job.status == DownloadStatus.DOWNLOADING) {
                val pauseIntent = Intent(this, DownloadService::class.java).apply {
                    action = ACTION_PAUSE
                    putExtra(EXTRA_JOB_ID, job.id)
                }
                val pausePendingIntent = PendingIntent.getService(
                    this,
                    job.id.hashCode() + 1,
                    pauseIntent,
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
                )
                builder.addAction(0, "Pause", pausePendingIntent)
            }

            val cancelIntent = Intent(this, DownloadService::class.java).apply {
                action = ACTION_CANCEL
                putExtra(EXTRA_JOB_ID, job.id)
            }
            val cancelPendingIntent = PendingIntent.getService(
                this,
                job.id.hashCode(),
                cancelIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )
            builder.addAction(0, "Cancel", cancelPendingIntent)
        }

        return builder.build()
    }

    private fun showPausedNotification(job: DownloadJob) {
        val resumeIntent = Intent(this, DownloadService::class.java).apply {
            action = ACTION_RESUME
            putExtra(EXTRA_JOB_ID, job.id)
        }
        val resumePendingIntent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            PendingIntent.getForegroundService(
                this,
                job.id.hashCode() + 2,
                resumeIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )
        } else {
            PendingIntent.getService(
                this,
                job.id.hashCode() + 2,
                resumeIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )
        }

        val cancelIntent = Intent(this, DownloadService::class.java).apply {
            action = ACTION_CANCEL
            putExtra(EXTRA_JOB_ID, job.id)
        }
        val cancelPendingIntent = PendingIntent.getService(
            this,
            job.id.hashCode(),
            cancelIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val pct = job.progress.toInt().coerceIn(0, 99)
        val waitingForWifi = job.speedText == MediaRepository.WIFI_WAIT_LABEL
        val pausedText = when {
            waitingForWifi && pct > 0 -> "${MediaRepository.WIFI_WAIT_LABEL} · $pct%"
            waitingForWifi -> MediaRepository.WIFI_WAIT_LABEL
            pct > 0 -> "Paused · $pct%"
            else -> "Paused"
        }
        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.ic_media_pause)
            .setContentTitle(job.title)
            .setContentText(pausedText)
            .setProgress(100, pct, false)
            .setAutoCancel(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setContentIntent(createOpenAppPendingIntent())
            .addAction(0, "Resume", resumePendingIntent)
            .addAction(0, "Cancel", cancelPendingIntent)
            .build()

        runCatching {
            val notifyId = (job.id.hashCode() and 0x3FFFFFFF) + 1000
            notificationManager.notify(notifyId, notification)
        }
    }

    private fun showCompletionNotification(job: DownloadJob, success: Boolean) {
        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(
                if (success) android.R.drawable.stat_sys_download_done
                else android.R.drawable.stat_notify_error
            )
            .setContentTitle(job.title)
            .setContentText(if (success) "Saved" else (job.error ?: "Download failed"))
            .setAutoCancel(true)
            .setContentIntent(createOpenAppPendingIntent())
            .build()

        runCatching {
            val notifyId = (job.id.hashCode() and 0x3FFFFFFF) + 1000
            notificationManager.notify(notifyId, notification)
        }
    }

    private fun createOpenAppPendingIntent(): PendingIntent? {
        val launchIntent = packageManager.getLaunchIntentForPackage(packageName) ?: return null
        launchIntent.flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        return PendingIntent.getActivity(
            this,
            0,
            launchIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
    }

    companion object {
        const val CHANNEL_ID = "kon_downloads"
        private const val NOTIFICATION_ID_PROGRESS = 4201
        private const val ACTION_START = "com.konmedia.app.action.START_DOWNLOAD"
        private const val ACTION_PAUSE = "com.konmedia.app.action.PAUSE_DOWNLOAD"
        private const val ACTION_RESUME = "com.konmedia.app.action.RESUME_DOWNLOAD"
        private const val ACTION_CANCEL = "com.konmedia.app.action.CANCEL_DOWNLOAD"
        private const val ACTION_ENFORCE_WIFI = "com.konmedia.app.action.ENFORCE_WIFI"
        private const val EXTRA_JOB_ID = "extra_job_id"

        private val PAUSABLE_STATUSES = setOf(
            DownloadStatus.QUEUED,
            DownloadStatus.DOWNLOADING
        )

        private val ACTIVE_STATUSES = setOf(
            DownloadStatus.QUEUED,
            DownloadStatus.DOWNLOADING,
            DownloadStatus.MERGING
        )

        private val _jobs = MutableStateFlow<List<DownloadJob>>(emptyList())
        val jobs: StateFlow<List<DownloadJob>> = _jobs.asStateFlow()

        fun enforceWifiPolicy(context: Context) {
            val appCtx = context.applicationContext
            if (!AppPrefs(appCtx).wifiOnly || MediaRepository.isOnWifi(appCtx)) return
            val affected = ArrayList<DownloadJob>()
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.status in PAUSABLE_STATUSES) {
                        val paused = existing.copy(
                            status = DownloadStatus.PAUSED,
                            speedText = MediaRepository.WIFI_WAIT_LABEL,
                            etaText = "",
                            error = null
                        )
                        affected.add(paused)
                        paused
                    } else {
                        existing
                    }
                }
            }
            if (affected.isNotEmpty()) {
                affected.forEach { MediaRepository.pauseForWifi(it.id) }
                val intent = Intent(appCtx, DownloadService::class.java).apply {
                    action = ACTION_ENFORCE_WIFI
                }
                runCatching { appCtx.startService(intent) }
            }
        }

        fun enqueue(
            context: Context,
            url: String,
            title: String,
            format: FormatOption,
            thumbnailUrl: String?
        ) {
            val appCtx = context.applicationContext
            val blockedByWifi = AppPrefs(appCtx).wifiOnly && !MediaRepository.isOnWifi(appCtx)
            val job = DownloadJob(
                id = UUID.randomUUID().toString().replace("-", "").take(12),
                url = url,
                title = title.ifBlank { "Media" },
                format = format,
                thumbnailUrl = thumbnailUrl,
                status = if (blockedByWifi) DownloadStatus.PAUSED else DownloadStatus.QUEUED,
                speedText = if (blockedByWifi) MediaRepository.WIFI_WAIT_LABEL else ""
            )
            _jobs.update { current -> listOf(job) + current }
            if (!blockedByWifi) {
                startService(appCtx)
            }
        }

        fun pause(context: Context, jobId: String) {
            var didPause = false
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == jobId && existing.status in PAUSABLE_STATUSES) {
                        didPause = true
                        existing.copy(
                            status = DownloadStatus.PAUSED,
                            speedText = "",
                            etaText = "",
                            error = null
                        )
                    } else {
                        existing
                    }
                }
            }
            if (!didPause) return
            MediaRepository.pause(jobId)

            val intent = Intent(context.applicationContext, DownloadService::class.java).apply {
                action = ACTION_PAUSE
                putExtra(EXTRA_JOB_ID, jobId)
            }
            runCatching { context.applicationContext.startService(intent) }
        }

        fun resume(context: Context, jobId: String) {
            val appCtx = context.applicationContext
            if (AppPrefs(appCtx).wifiOnly && !MediaRepository.isOnWifi(appCtx)) {
                enforceWifiPolicy(appCtx)
                return
            }
            var shouldStart = false
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == jobId && existing.status == DownloadStatus.PAUSED) {
                        shouldStart = true
                        existing.copy(
                            status = DownloadStatus.QUEUED,
                            speedText = "Resuming…",
                            etaText = "",
                            error = null
                        )
                    } else {
                        existing
                    }
                }
            }
            if (shouldStart) {
                startService(appCtx)
            }
        }

        fun cancel(context: Context, jobId: String) {
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == jobId &&
                        (existing.status in ACTIVE_STATUSES || existing.status == DownloadStatus.PAUSED)
                    ) {
                        existing.copy(
                            status = DownloadStatus.CANCELLED,
                            speedText = "",
                            etaText = "",
                            error = null
                        )
                    } else {
                        existing
                    }
                }
            }
            MediaRepository.cancel(jobId)
            MediaRepository.discardTemp(context.applicationContext, jobId)

            val intent = Intent(context.applicationContext, DownloadService::class.java).apply {
                action = ACTION_CANCEL
                putExtra(EXTRA_JOB_ID, jobId)
            }
            runCatching { context.applicationContext.startService(intent) }
        }

        fun retry(context: Context, jobId: String) {
            val appCtx = context.applicationContext
            if (AppPrefs(appCtx).wifiOnly && !MediaRepository.isOnWifi(appCtx)) {
                enforceWifiPolicy(appCtx)
                return
            }
            var shouldStart = false
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == jobId &&
                        (existing.status == DownloadStatus.FAILED || existing.status == DownloadStatus.CANCELLED)
                    ) {
                        shouldStart = true
                        existing.copy(
                            status = DownloadStatus.QUEUED,
                            progress = 0f,
                            speedText = "",
                            etaText = "",
                            outputUri = null,
                            outputName = null,
                            error = null
                        )
                    } else {
                        existing
                    }
                }
            }
            if (shouldStart) {
                startService(appCtx)
            }
        }

        fun dismiss(jobId: String) {
            _jobs.update { list ->
                list.filterNot { it.id == jobId && it.status !in ACTIVE_STATUSES && it.status != DownloadStatus.PAUSED }
            }
        }

        fun clearFinished() {
            _jobs.update { list ->
                list.filter { it.status in ACTIVE_STATUSES || it.status == DownloadStatus.PAUSED }
            }
        }

        private fun updateJob(updated: DownloadJob) {
            _jobs.update { list ->
                list.map { existing ->
                    if (existing.id == updated.id) {
                        when {
                            (existing.status == DownloadStatus.CANCELLED || existing.status == DownloadStatus.PAUSED) &&
                                updated.status in ACTIVE_STATUSES -> existing
                            existing.status == DownloadStatus.QUEUED &&
                                updated.status == DownloadStatus.PAUSED -> existing
                            else -> updated
                        }
                    } else {
                        existing
                    }
                }
            }
        }

        private fun startService(context: Context) {
            val intent = Intent(context, DownloadService::class.java).apply {
                action = ACTION_START
            }
            ContextCompat.startForegroundService(context, intent)
        }
    }
}
