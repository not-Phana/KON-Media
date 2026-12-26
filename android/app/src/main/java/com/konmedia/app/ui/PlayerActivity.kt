package com.konmedia.app.ui

import android.annotation.SuppressLint
import android.app.PictureInPictureParams
import android.content.Context
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Color
import android.media.AudioManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Rational
import android.view.GestureDetector
import android.view.MotionEvent
import android.view.View
import android.widget.SeekBar
import android.widget.Toast
import androidx.annotation.OptIn
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.ui.AspectRatioFrameLayout
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.konmedia.app.R
import com.konmedia.app.databinding.ActivityPlayerBinding
import java.util.Locale
import kotlin.math.abs

@OptIn(UnstableApi::class)
class PlayerActivity : AppCompatActivity() {

    private lateinit var binding: ActivityPlayerBinding
    private lateinit var audioManager: AudioManager
    private val mainHandler = Handler(Looper.getMainLooper())

    private var player: ExoPlayer? = null
    private var mediaUriString: String = ""
    private var mediaTitle: String = ""
    private var isAudio: Boolean = false

    private var playWhenReady = true
    private var playbackPosition = 0L
    private var videoWidth = 16
    private var videoHeight = 9

    private var controlsVisible = true
    private var isLocked = false
    private var isMuted = false
    private var isLooping = false
    private var isUserSeeking = false
    private var currentSpeed = 1.0f
    private var speedBeforeHold = 1.0f
    private var isSpeedBoostActive = false

    private var resizeModeIndex = 0
    private val resizeModes = listOf(
        AspectRatioFrameLayout.RESIZE_MODE_FIT to "Fit",
        AspectRatioFrameLayout.RESIZE_MODE_FILL to "Fill",
        AspectRatioFrameLayout.RESIZE_MODE_ZOOM to "Zoom"
    )
    private val speedOptions = listOf(0.5f, 0.75f, 1.0f, 1.25f, 1.5f, 1.75f, 2.0f)

    // Gesture state
    private enum class DragMode { NONE, BRIGHTNESS, VOLUME, SEEK }
    private var dragMode = DragMode.NONE
    private var dragStartX = 0f
    private var dragStartY = 0f
    private var startVolume = 0
    private var maxVolume = 15
    private var startBrightness = 0.5f
    private var seekStartPos = 0L
    private var pendingSeekPos = -1L

    private var doubleTapAccumSec = 0
    private var lastDoubleTapSide = 0 // -1 left, +1 right
    private var lastDoubleTapTime = 0L

    private val hideControlsRunnable = Runnable {
        if (!isUserSeeking && player?.isPlaying == true) {
            setControlsVisible(false)
        }
    }

    private val hideHudRunnable = Runnable {
        binding.hudAdjust.animate().alpha(0f).setDuration(180L).withEndAction {
            binding.hudAdjust.visibility = View.GONE
            binding.hudAdjust.alpha = 1f
        }.start()
    }

    private val hideDoubleTapRunnable = Runnable {
        binding.hudDoubleTapLeft.visibility = View.GONE
        binding.hudDoubleTapRight.visibility = View.GONE
        doubleTapAccumSec = 0
        lastDoubleTapSide = 0
    }

    private val progressUpdater = object : Runnable {
        override fun run() {
            updateProgressUi()
            mainHandler.postDelayed(this, 250L)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        binding = ActivityPlayerBinding.inflate(layoutInflater)
        setContentView(binding.root)

        audioManager = getSystemService(Context.AUDIO_SERVICE) as AudioManager
        maxVolume = audioManager.getStreamMaxVolume(AudioManager.STREAM_MUSIC).coerceAtLeast(1)

        mediaUriString = intent.getStringExtra(EXTRA_URI).orEmpty()
        mediaTitle = intent.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "KON Media" }
        isAudio = intent.getBooleanExtra(EXTRA_IS_AUDIO, false)

        if (savedInstanceState != null) {
            playbackPosition = savedInstanceState.getLong(STATE_POSITION, 0L)
            playWhenReady = savedInstanceState.getBoolean(STATE_PLAY_WHEN_READY, true)
            currentSpeed = savedInstanceState.getFloat(STATE_SPEED, 1.0f)
            isLooping = savedInstanceState.getBoolean(STATE_LOOPING, false)
            isMuted = savedInstanceState.getBoolean(STATE_MUTED, false)
            resizeModeIndex = savedInstanceState.getInt(STATE_RESIZE, 0).coerceIn(resizeModes.indices)
        } else {
            playbackPosition = loadSavedPosition(mediaUriString)
        }

        if (mediaUriString.isBlank()) {
            Toast.makeText(this, "Invalid media", Toast.LENGTH_SHORT).show()
            finish()
            return
        }

        binding.tvPlayerTitle.text = mediaTitle
        binding.audioPlaceholder.visibility = if (isAudio) View.VISIBLE else View.GONE
        applyResizeMode(resizeModeIndex, showToast = false)
        updateSpeedLabel(currentSpeed)
        updateLoopIcon()
        updateMuteIcon()

        val pipSupported = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O &&
            packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE) &&
            !isAudio
        binding.btnPip.visibility = if (pipSupported) View.VISIBLE else View.GONE

        setupButtons()
        setupSeekBar()
        setupGestures()
        hideSystemBars()
        scheduleAutoHide()
    }

    private fun setupButtons() {
        binding.btnPlayerBack.setOnClickListener { finish() }
        binding.btnPlayerRotate.setOnClickListener { toggleOrientation() }
        binding.btnPlayPause.setOnClickListener {
            togglePlayPause()
            scheduleAutoHide()
        }
        binding.btnRewind10.setOnClickListener {
            seekBy(-10_000L)
            showDoubleTapFeedback(side = -1, deltaSec = -10)
            scheduleAutoHide()
        }
        binding.btnForward10.setOnClickListener {
            seekBy(10_000L)
            showDoubleTapFeedback(side = 1, deltaSec = 10)
            scheduleAutoHide()
        }
        binding.btnSpeed.setOnClickListener {
            showSpeedPicker()
        }
        binding.btnAspect.setOnClickListener {
            resizeModeIndex = (resizeModeIndex + 1) % resizeModes.size
            applyResizeMode(resizeModeIndex, showToast = true)
            scheduleAutoHide()
        }
        binding.btnPip.setOnClickListener {
            enterPipMode()
        }
        binding.btnLock.setOnClickListener {
            setLocked(true)
        }
        binding.unlockOverlay.setOnClickListener {
            setLocked(false)
        }
        binding.btnMute.setOnClickListener {
            isMuted = !isMuted
            player?.volume = if (isMuted) 0f else 1f
            updateMuteIcon()
            scheduleAutoHide()
        }
        binding.btnLoop.setOnClickListener {
            isLooping = !isLooping
            player?.repeatMode = if (isLooping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
            updateLoopIcon()
            Toast.makeText(this, if (isLooping) "Loop on" else "Loop off", Toast.LENGTH_SHORT).show()
            scheduleAutoHide()
        }
        binding.btnShareMedia.setOnClickListener {
            shareCurrentMedia()
            scheduleAutoHide()
        }
        binding.btnRetryPlayback.setOnClickListener {
            binding.errorOverlay.visibility = View.GONE
            player?.let {
                it.prepare()
                it.play()
            } ?: initializePlayer()
        }

        KonMotion.attachPressBounce(
            binding.btnPlayPause,
            binding.btnRewind10,
            binding.btnForward10,
            binding.btnSpeed,
            binding.unlockOverlay,
            downScale = 0.92f
        )
    }

    private fun setupSeekBar() {
        binding.seekBar.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(seekBar: SeekBar, progress: Int, fromUser: Boolean) {
                if (!fromUser) return
                val dur = player?.duration?.takeIf { it > 0L && it != C.TIME_UNSET } ?: return
                val target = (dur * progress) / 1000L
                binding.tvPosition.text = formatTime(target)
                binding.hudSeek.visibility = View.VISIBLE
                binding.tvHudSeekTime.text = formatTime(target)
                val deltaSec = ((target - (player?.currentPosition ?: 0L)) / 1000L)
                binding.tvHudSeekDelta.text = if (deltaSec >= 0) "+${deltaSec}s" else "${deltaSec}s"
            }

            override fun onStartTrackingTouch(seekBar: SeekBar) {
                isUserSeeking = true
                mainHandler.removeCallbacks(hideControlsRunnable)
            }

            override fun onStopTrackingTouch(seekBar: SeekBar) {
                val dur = player?.duration?.takeIf { it > 0L && it != C.TIME_UNSET }
                if (dur != null) {
                    player?.seekTo((dur * seekBar.progress) / 1000L)
                }
                isUserSeeking = false
                binding.hudSeek.visibility = View.GONE
                scheduleAutoHide()
            }
        })
    }

    @SuppressLint("ClickableViewAccessibility")
    private fun setupGestures() {
        val touchSlop = 20f * resources.displayMetrics.density

        val gestureDetector = GestureDetector(
            this,
            object : GestureDetector.SimpleOnGestureListener() {
                override fun onDown(e: MotionEvent): Boolean = true

                override fun onSingleTapConfirmed(e: MotionEvent): Boolean {
                    if (isLocked) {
                        val show = binding.unlockOverlay.visibility != View.VISIBLE
                        binding.unlockOverlay.visibility = if (show) View.VISIBLE else View.GONE
                        mainHandler.removeCallbacks(hideControlsRunnable)
                        if (show) {
                            mainHandler.postDelayed({
                                if (isLocked) binding.unlockOverlay.visibility = View.GONE
                            }, 2800L)
                        }
                    } else {
                        setControlsVisible(!controlsVisible)
                        if (controlsVisible) scheduleAutoHide()
                    }
                    return true
                }

                override fun onDoubleTap(e: MotionEvent): Boolean {
                    if (isLocked) return true
                    val width = binding.playerRoot.width.coerceAtLeast(1)
                    val isLeft = e.x < width * 0.45f
                    val isRight = e.x > width * 0.55f
                    if (isLeft) {
                        seekBy(-10_000L)
                        showDoubleTapFeedback(side = -1, deltaSec = -10)
                    } else if (isRight) {
                        seekBy(10_000L)
                        showDoubleTapFeedback(side = 1, deltaSec = 10)
                    } else {
                        togglePlayPause()
                    }
                    return true
                }

                override fun onLongPress(e: MotionEvent) {
                    if (isLocked || player?.isPlaying != true) return
                    speedBeforeHold = currentSpeed
                    isSpeedBoostActive = true
                    player?.setPlaybackSpeed(2.0f)
                    binding.hudSpeedBoost.text = "2× speed"
                    binding.hudSpeedBoost.visibility = View.VISIBLE
                }
            }
        )

        binding.gestureOverlay.setOnTouchListener { _, event ->
            gestureDetector.onTouchEvent(event)

            when (event.actionMasked) {
                MotionEvent.ACTION_DOWN -> {
                    dragMode = DragMode.NONE
                    dragStartX = event.x
                    dragStartY = event.y
                    pendingSeekPos = -1L
                }

                MotionEvent.ACTION_MOVE -> {
                    if (isLocked || isSpeedBoostActive) return@setOnTouchListener true
                    val dx = event.x - dragStartX
                    val dy = event.y - dragStartY

                    if (dragMode == DragMode.NONE) {
                        if (abs(dx) > touchSlop && abs(dx) > abs(dy) * 1.25f) {
                            val dur = player?.duration ?: 0L
                            if (dur > 0L && dur != C.TIME_UNSET) {
                                dragMode = DragMode.SEEK
                                seekStartPos = player?.currentPosition ?: 0L
                                mainHandler.removeCallbacks(hideControlsRunnable)
                            }
                        } else if (abs(dy) > touchSlop && abs(dy) > abs(dx) * 1.25f) {
                            val isLeftHalf = dragStartX < binding.playerRoot.width / 2f
                            if (isLeftHalf) {
                                dragMode = DragMode.BRIGHTNESS
                                val attr = window.attributes.screenBrightness
                                startBrightness = if (attr in 0f..1f) attr else 0.5f
                            } else {
                                dragMode = DragMode.VOLUME
                                startVolume = audioManager.getStreamVolume(AudioManager.STREAM_MUSIC)
                            }
                        }
                    }

                    when (dragMode) {
                        DragMode.BRIGHTNESS -> {
                            val h = (binding.playerRoot.height * 0.65f).coerceAtLeast(1f)
                            val newB = (startBrightness + (-dy / h)).coerceIn(0.02f, 1.0f)
                            val lp = window.attributes
                            lp.screenBrightness = newB
                            window.attributes = lp
                            showAdjustHud(isVolume = false, percent = (newB * 100f).toInt())
                        }

                        DragMode.VOLUME -> {
                            val h = (binding.playerRoot.height * 0.65f).coerceAtLeast(1f)
                            val deltaVol = (-dy / h) * maxVolume
                            val newVol = (startVolume + deltaVol).toInt().coerceIn(0, maxVolume)
                            audioManager.setStreamVolume(AudioManager.STREAM_MUSIC, newVol, 0)
                            if (isMuted && newVol > 0) {
                                isMuted = false
                                player?.volume = 1f
                                updateMuteIcon()
                            }
                            showAdjustHud(isVolume = true, percent = ((newVol * 100f) / maxVolume).toInt())
                        }

                        DragMode.SEEK -> {
                            val dur = player?.duration?.takeIf { it > 0L && it != C.TIME_UNSET } ?: return@setOnTouchListener true
                            val w = binding.playerRoot.width.coerceAtLeast(1)
                            // Full width swipe scans up to 90s (or full video if shorter)
                            val maxSpanMs = minOf(dur, 90_000L)
                            val offsetMs = ((dx / w) * maxSpanMs).toLong()
                            val target = (seekStartPos + offsetMs).coerceIn(0L, dur)
                            pendingSeekPos = target
                            binding.hudSeek.visibility = View.VISIBLE
                            binding.tvHudSeekTime.text = formatTime(target)
                            val deltaSec = (target - seekStartPos) / 1000L
                            binding.tvHudSeekDelta.text = if (deltaSec >= 0) "+${deltaSec}s" else "${deltaSec}s"
                            binding.seekBar.progress = ((target * 1000L) / dur).toInt().coerceIn(0, 1000)
                            binding.tvPosition.text = formatTime(target)
                        }

                        DragMode.NONE -> Unit
                    }
                }

                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                    if (isSpeedBoostActive) {
                        isSpeedBoostActive = false
                        player?.setPlaybackSpeed(speedBeforeHold)
                        binding.hudSpeedBoost.visibility = View.GONE
                    }
                    if (dragMode == DragMode.SEEK && pendingSeekPos >= 0L) {
                        player?.seekTo(pendingSeekPos)
                        binding.hudSeek.visibility = View.GONE
                        scheduleAutoHide()
                    }
                    dragMode = DragMode.NONE
                    pendingSeekPos = -1L
                }
            }
            true
        }
    }

    private fun showAdjustHud(isVolume: Boolean, percent: Int) {
        mainHandler.removeCallbacks(hideHudRunnable)
        binding.hudAdjust.visibility = View.VISIBLE
        binding.hudAdjust.alpha = 1f
        val iconRes = when {
            !isVolume -> R.drawable.ic_kon_brightness
            percent <= 0 -> R.drawable.ic_kon_mute
            else -> R.drawable.ic_kon_volume
        }
        binding.ivHudAdjust.setImageResource(iconRes)
        binding.pbHudAdjust.progress = percent.coerceIn(0, 100)
        binding.tvHudAdjust.text = "${percent.coerceIn(0, 100)}%"
        mainHandler.postDelayed(hideHudRunnable, 1100L)
    }

    private fun showDoubleTapFeedback(side: Int, deltaSec: Int) {
        val now = System.currentTimeMillis()
        if (side == lastDoubleTapSide && now - lastDoubleTapTime < 750L) {
            doubleTapAccumSec += abs(deltaSec)
        } else {
            doubleTapAccumSec = abs(deltaSec)
        }
        lastDoubleTapSide = side
        lastDoubleTapTime = now

        mainHandler.removeCallbacks(hideDoubleTapRunnable)
        if (side < 0) {
            binding.hudDoubleTapRight.visibility = View.GONE
            binding.tvDoubleTapLeft.text = "-${doubleTapAccumSec}s"
            binding.hudDoubleTapLeft.visibility = View.VISIBLE
            binding.hudDoubleTapLeft.scaleX = 0.88f
            binding.hudDoubleTapLeft.scaleY = 0.88f
            binding.hudDoubleTapLeft.animate().scaleX(1f).scaleY(1f).setDuration(140L).start()
        } else {
            binding.hudDoubleTapLeft.visibility = View.GONE
            binding.tvDoubleTapRight.text = "+${doubleTapAccumSec}s"
            binding.hudDoubleTapRight.visibility = View.VISIBLE
            binding.hudDoubleTapRight.scaleX = 0.88f
            binding.hudDoubleTapRight.scaleY = 0.88f
            binding.hudDoubleTapRight.animate().scaleX(1f).scaleY(1f).setDuration(140L).start()
        }
        mainHandler.postDelayed(hideDoubleTapRunnable, 700L)
    }

    private fun showSpeedPicker() {
        val labels = speedOptions.map { formatSpeed(it) }.toTypedArray()
        val checked = speedOptions.indexOfFirst { abs(it - currentSpeed) < 0.01f }.coerceAtLeast(2)
        MaterialAlertDialogBuilder(this)
            .setTitle("Playback speed")
            .setSingleChoiceItems(labels, checked) { dialog, which ->
                currentSpeed = speedOptions[which]
                player?.setPlaybackSpeed(currentSpeed)
                updateSpeedLabel(currentSpeed)
                dialog.dismiss()
                scheduleAutoHide()
            }
            .show()
    }

    private fun applyResizeMode(index: Int, showToast: Boolean) {
        val (mode, label) = resizeModes[index]
        binding.playerView.resizeMode = mode
        binding.tvResizeBadge.text = label
        if (showToast) {
            Toast.makeText(this, label, Toast.LENGTH_SHORT).show()
        }
    }

    private fun setLocked(locked: Boolean) {
        isLocked = locked
        mainHandler.removeCallbacks(hideControlsRunnable)
        if (locked) {
            binding.controlsContainer.visibility = View.GONE
            binding.unlockOverlay.visibility = View.VISIBLE
            mainHandler.postDelayed({
                if (isLocked) binding.unlockOverlay.visibility = View.GONE
            }, 2500L)
        } else {
            binding.unlockOverlay.visibility = View.GONE
            setControlsVisible(true)
            scheduleAutoHide()
        }
    }

    private fun setControlsVisible(visible: Boolean) {
        controlsVisible = visible
        binding.controlsContainer.animate().cancel()
        if (visible) {
            if (binding.controlsContainer.visibility != View.VISIBLE) {
                binding.controlsContainer.alpha = 0f
                binding.controlsContainer.visibility = View.VISIBLE
            }
            binding.controlsContainer.animate().alpha(1f).setDuration(170L).start()
        } else {
            binding.controlsContainer.animate().alpha(0f).setDuration(190L).withEndAction {
                binding.controlsContainer.visibility = View.GONE
            }.start()
        }
    }

    private fun scheduleAutoHide() {
        mainHandler.removeCallbacks(hideControlsRunnable)
        if (!isLocked && player?.isPlaying == true) {
            mainHandler.postDelayed(hideControlsRunnable, 3500L)
        }
    }

    private fun togglePlayPause() {
        val exo = player ?: return
        if (exo.playbackState == Player.STATE_ENDED) {
            exo.seekTo(0L)
            exo.play()
        } else if (exo.isPlaying) {
            exo.pause()
        } else {
            exo.play()
        }
        updatePlayPauseIcon()
    }

    private fun seekBy(deltaMs: Long) {
        val exo = player ?: return
        val dur = exo.duration
        val target = if (dur > 0L && dur != C.TIME_UNSET) {
            (exo.currentPosition + deltaMs).coerceIn(0L, dur)
        } else {
            (exo.currentPosition + deltaMs).coerceAtLeast(0L)
        }
        exo.seekTo(target)
        updateProgressUi()
    }

    private fun updatePlayPauseIcon() {
        val playing = player?.isPlaying == true
        binding.btnPlayPause.setImageResource(
            if (playing) R.drawable.ic_kon_pause else R.drawable.ic_kon_play
        )
    }

    private fun updateMuteIcon() {
        binding.btnMute.setImageResource(
            if (isMuted) R.drawable.ic_kon_mute else R.drawable.ic_kon_volume
        )
    }

    private fun updateLoopIcon() {
        val color = if (isLooping) Color.parseColor("#FF3B30") else Color.parseColor("#A1A1AA")
        binding.btnLoop.imageTintList = ColorStateList.valueOf(color)
    }

    private fun updateSpeedLabel(speed: Float) {
        binding.btnSpeed.text = formatSpeed(speed)
    }

    private fun updateProgressUi() {
        val exo = player ?: return
        if (isUserSeeking || dragMode == DragMode.SEEK) return
        val pos = exo.currentPosition.coerceAtLeast(0L)
        val dur = exo.duration.takeIf { it > 0L && it != C.TIME_UNSET } ?: 0L
        val buffered = exo.bufferedPosition.coerceAtLeast(0L)

        binding.tvPosition.text = formatTime(pos)
        binding.tvDuration.text = if (dur > 0L) formatTime(dur) else "00:00"
        if (dur > 0L) {
            binding.seekBar.progress = ((pos * 1000L) / dur).toInt().coerceIn(0, 1000)
            binding.seekBar.secondaryProgress = ((buffered * 1000L) / dur).toInt().coerceIn(0, 1000)
        }
    }

    private fun enterPipMode() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        if (!packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) return
        val ratio = if (videoWidth > 0 && videoHeight > 0) {
            val r = videoWidth.toFloat() / videoHeight.toFloat()
            val clamped = r.coerceIn(0.45f, 2.35f)
            Rational((clamped * 1000).toInt(), 1000)
        } else {
            Rational(16, 9)
        }
        runCatching {
            val params = PictureInPictureParams.Builder().setAspectRatio(ratio).build()
            enterPictureInPictureMode(params)
        }
    }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (!isAudio && player?.isPlaying == true && Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            enterPipMode()
        }
    }

    override fun onPictureInPictureModeChanged(isInPictureInPictureMode: Boolean, newConfig: Configuration) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        if (isInPictureInPictureMode) {
            binding.controlsContainer.visibility = View.GONE
            binding.unlockOverlay.visibility = View.GONE
            binding.hudAdjust.visibility = View.GONE
            binding.hudSeek.visibility = View.GONE
            binding.hudSpeedBoost.visibility = View.GONE
        } else {
            setControlsVisible(true)
            scheduleAutoHide()
        }
    }

    private fun shareCurrentMedia() {
        val uri = runCatching { Uri.parse(mediaUriString) }.getOrNull() ?: return
        val intent = if (uri.scheme == "http" || uri.scheme == "https") {
            Intent(Intent.ACTION_SEND).apply {
                type = "text/plain"
                putExtra(Intent.EXTRA_TEXT, mediaUriString)
            }
        } else {
            Intent(Intent.ACTION_SEND).apply {
                type = if (isAudio) "audio/*" else "video/*"
                putExtra(Intent.EXTRA_STREAM, uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
        }
        runCatching {
            startActivity(Intent.createChooser(intent, "Share"))
        }
    }

    override fun onStart() {
        super.onStart()
        initializePlayer()
    }

    override fun onResume() {
        super.onResume()
        hideSystemBars()
        if (player == null) {
            initializePlayer()
        }
        mainHandler.post(progressUpdater)
    }

    override fun onPause() {
        super.onPause()
        mainHandler.removeCallbacks(progressUpdater)
        mainHandler.removeCallbacks(hideControlsRunnable)
        val inPip = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && isInPictureInPictureMode
        player?.let {
            playbackPosition = it.currentPosition
            playWhenReady = it.playWhenReady
            savePosition(mediaUriString, it.currentPosition, it.duration)
            if (!inPip) {
                it.pause()
            }
        }
    }

    override fun onStop() {
        super.onStop()
        releasePlayer()
    }

    override fun onDestroy() {
        mainHandler.removeCallbacksAndMessages(null)
        super.onDestroy()
        releasePlayer()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        val pos = player?.currentPosition ?: playbackPosition
        val ready = player?.playWhenReady ?: playWhenReady
        outState.putLong(STATE_POSITION, pos)
        outState.putBoolean(STATE_PLAY_WHEN_READY, ready)
        outState.putFloat(STATE_SPEED, currentSpeed)
        outState.putBoolean(STATE_LOOPING, isLooping)
        outState.putBoolean(STATE_MUTED, isMuted)
        outState.putInt(STATE_RESIZE, resizeModeIndex)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) hideSystemBars()
    }

    private fun initializePlayer() {
        if (player != null || mediaUriString.isBlank()) return

        val audioAttrs = AudioAttributes.Builder()
            .setUsage(C.USAGE_MEDIA)
            .setContentType(if (isAudio) C.AUDIO_CONTENT_TYPE_MUSIC else C.AUDIO_CONTENT_TYPE_MOVIE)
            .build()

        val exo = ExoPlayer.Builder(this)
            .setAudioAttributes(audioAttrs, true)
            .build()
            .also { p ->
                val mediaItem = MediaItem.fromUri(Uri.parse(mediaUriString))
                p.setMediaItem(mediaItem)
                p.playWhenReady = playWhenReady
                p.setPlaybackSpeed(currentSpeed)
                p.volume = if (isMuted) 0f else 1f
                p.repeatMode = if (isLooping) Player.REPEAT_MODE_ONE else Player.REPEAT_MODE_OFF
                if (playbackPosition > 0L) {
                    p.seekTo(playbackPosition)
                }
                p.addListener(object : Player.Listener {
                    override fun onVideoSizeChanged(videoSize: VideoSize) {
                        if (videoSize.width > 0 && videoSize.height > 0) {
                            videoWidth = videoSize.width
                            videoHeight = videoSize.height
                            binding.audioPlaceholder.visibility = View.GONE
                        }
                    }

                    override fun onIsPlayingChanged(isPlaying: Boolean) {
                        updatePlayPauseIcon()
                        if (isPlaying) {
                            scheduleAutoHide()
                        } else {
                            mainHandler.removeCallbacks(hideControlsRunnable)
                        }
                    }

                    override fun onPlaybackStateChanged(playbackState: Int) {
                        binding.pbBuffering.visibility =
                            if (playbackState == Player.STATE_BUFFERING) View.VISIBLE else View.GONE
                        if (playbackState == Player.STATE_READY) {
                            binding.errorOverlay.visibility = View.GONE
                            updateProgressUi()
                        } else if (playbackState == Player.STATE_ENDED) {
                            savePosition(mediaUriString, 0L, p.duration)
                            updatePlayPauseIcon()
                            setControlsVisible(true)
                        }
                    }

                    override fun onPlayerError(error: PlaybackException) {
                        binding.pbBuffering.visibility = View.GONE
                        binding.tvErrorMessage.text = error.errorCodeName
                            .removePrefix("ERROR_CODE_")
                            .replace('_', ' ')
                            .lowercase(Locale.US)
                            .replaceFirstChar { it.uppercase(Locale.US) }
                        binding.errorOverlay.visibility = View.VISIBLE
                    }
                })
                p.prepare()
            }
        player = exo
        binding.playerView.player = exo
        updatePlayPauseIcon()
    }

    private fun releasePlayer() {
        player?.let { exo ->
            playbackPosition = exo.currentPosition
            playWhenReady = exo.playWhenReady
            savePosition(mediaUriString, exo.currentPosition, exo.duration)
            exo.release()
        }
        binding.playerView.player = null
        player = null
    }

    private fun savePosition(uri: String, posMs: Long, durMs: Long) {
        if (uri.isBlank()) return
        val key = Integer.toHexString(uri.hashCode())
        val prefs = getSharedPreferences(PREFS_POSITIONS, Context.MODE_PRIVATE)
        val shouldClear = durMs > 0L && durMs != C.TIME_UNSET && posMs >= (durMs * 0.95).toLong()
        if (posMs < 3_000L || shouldClear) {
            prefs.edit().remove(key).apply()
        } else {
            prefs.edit().putLong(key, posMs).apply()
        }
    }

    private fun loadSavedPosition(uri: String): Long {
        if (uri.isBlank()) return 0L
        val key = Integer.toHexString(uri.hashCode())
        return getSharedPreferences(PREFS_POSITIONS, Context.MODE_PRIVATE).getLong(key, 0L)
    }

    private fun toggleOrientation() {
        val isLandscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        requestedOrientation = if (isLandscape) {
            ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
        } else {
            ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        }
    }

    private fun hideSystemBars() {
        WindowCompat.setDecorFitsSystemWindows(window, false)
        val controller = WindowInsetsControllerCompat(window, binding.playerRoot)
        controller.systemBarsBehavior =
            WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        controller.hide(WindowInsetsCompat.Type.systemBars())
    }

    private fun formatTime(ms: Long): String {
        val totalSec = (ms / 1000L).coerceAtLeast(0L)
        val h = totalSec / 3600L
        val m = (totalSec % 3600L) / 60L
        val s = totalSec % 60L
        return if (h > 0L) {
            String.format(Locale.US, "%d:%02d:%02d", h, m, s)
        } else {
            String.format(Locale.US, "%02d:%02d", m, s)
        }
    }

    private fun formatSpeed(speed: Float): String {
        return if (speed % 1f == 0f) {
            "${speed.toInt()}×"
        } else {
            "${speed}×"
        }
    }

    companion object {
        const val EXTRA_URI = "extra_uri"
        const val EXTRA_TITLE = "extra_title"
        const val EXTRA_IS_AUDIO = "extra_is_audio"

        private const val PREFS_POSITIONS = "kon_player_positions"
        private const val STATE_POSITION = "state_position"
        private const val STATE_PLAY_WHEN_READY = "state_play_when_ready"
        private const val STATE_SPEED = "state_speed"
        private const val STATE_LOOPING = "state_looping"
        private const val STATE_MUTED = "state_muted"
        private const val STATE_RESIZE = "state_resize"

        fun createIntent(
            context: Context,
            uri: String,
            title: String,
            isAudio: Boolean = false
        ): Intent = Intent(context, PlayerActivity::class.java).apply {
            putExtra(EXTRA_URI, uri)
            putExtra(EXTRA_TITLE, title)
            putExtra(EXTRA_IS_AUDIO, isAudio)
        }
    }
}
