package com.konmedia.app.ui

import android.content.Context
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.net.Uri
import android.os.Bundle
import android.view.View
import android.widget.Toast
import androidx.annotation.OptIn
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.ui.PlayerView
import com.konmedia.app.databinding.ActivityPlayerBinding

@OptIn(UnstableApi::class)
class PlayerActivity : AppCompatActivity() {

    private lateinit var binding: ActivityPlayerBinding
    private var player: ExoPlayer? = null

    private var mediaUriString: String = ""
    private var mediaTitle: String = ""
    private var isAudio: Boolean = false

    private var playWhenReady = true
    private var playbackPosition = 0L

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        binding = ActivityPlayerBinding.inflate(layoutInflater)
        setContentView(binding.root)

        mediaUriString = intent.getStringExtra(EXTRA_URI).orEmpty()
        mediaTitle = intent.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "KON Media" }
        isAudio = intent.getBooleanExtra(EXTRA_IS_AUDIO, false)

        if (savedInstanceState != null) {
            playbackPosition = savedInstanceState.getLong(STATE_POSITION, 0L)
            playWhenReady = savedInstanceState.getBoolean(STATE_PLAY_WHEN_READY, true)
        }

        if (mediaUriString.isBlank()) {
            Toast.makeText(this, "Invalid media", Toast.LENGTH_SHORT).show()
            finish()
            return
        }

        binding.tvPlayerTitle.text = mediaTitle
        binding.audioPlaceholder.visibility = if (isAudio) View.VISIBLE else View.GONE

        binding.btnPlayerBack.setOnClickListener { finish() }
        binding.btnPlayerRotate.setOnClickListener { toggleOrientation() }

        binding.playerView.setControllerVisibilityListener(
            PlayerView.ControllerVisibilityListener { visibility ->
                binding.playerTopOverlay.visibility = visibility
            }
        )
        binding.playerView.setFullscreenButtonClickListener {
            toggleOrientation()
        }

        hideSystemBars()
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
    }

    override fun onPause() {
        super.onPause()
        player?.let {
            playbackPosition = it.currentPosition
            playWhenReady = it.playWhenReady
            it.pause()
        }
    }

    override fun onStop() {
        super.onStop()
        releasePlayer()
    }

    override fun onDestroy() {
        super.onDestroy()
        releasePlayer()
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        val pos = player?.currentPosition ?: playbackPosition
        val ready = player?.playWhenReady ?: playWhenReady
        outState.putLong(STATE_POSITION, pos)
        outState.putBoolean(STATE_PLAY_WHEN_READY, ready)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) hideSystemBars()
    }

    private fun initializePlayer() {
        if (player != null || mediaUriString.isBlank()) return

        val exo = ExoPlayer.Builder(this).build().also { p ->
            val mediaItem = MediaItem.fromUri(Uri.parse(mediaUriString))
            p.setMediaItem(mediaItem)
            p.playWhenReady = playWhenReady
            if (playbackPosition > 0L) {
                p.seekTo(playbackPosition)
            }
            p.addListener(object : Player.Listener {
                override fun onVideoSizeChanged(videoSize: VideoSize) {
                    if (videoSize.width > 0 && videoSize.height > 0) {
                        binding.audioPlaceholder.visibility = View.GONE
                    }
                }

                override fun onPlayerError(error: PlaybackException) {
                    Toast.makeText(
                        this@PlayerActivity,
                        "Playback error",
                        Toast.LENGTH_SHORT
                    ).show()
                }
            })
            p.prepare()
        }
        player = exo
        binding.playerView.player = exo
    }

    private fun releasePlayer() {
        player?.let { exo ->
            playbackPosition = exo.currentPosition
            playWhenReady = exo.playWhenReady
            exo.release()
        }
        binding.playerView.player = null
        player = null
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

    companion object {
        const val EXTRA_URI = "extra_uri"
        const val EXTRA_TITLE = "extra_title"
        const val EXTRA_IS_AUDIO = "extra_is_audio"

        private const val STATE_POSITION = "state_position"
        private const val STATE_PLAY_WHEN_READY = "state_play_when_ready"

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
