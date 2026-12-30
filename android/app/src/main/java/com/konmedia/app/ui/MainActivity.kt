package com.konmedia.app.ui

import android.Manifest
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import androidx.core.widget.doAfterTextChanged
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.recyclerview.widget.LinearLayoutManager
import com.google.android.material.bottomsheet.BottomSheetDialog
import com.google.android.material.chip.Chip
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.konmedia.app.KonMediaApp
import com.konmedia.app.R
import com.konmedia.app.databinding.ActivityMainBinding
import com.konmedia.app.databinding.SheetAboutBinding
import com.konmedia.app.databinding.SheetFormatPickerBinding
import com.konmedia.app.databinding.SheetSettingsBinding
import com.konmedia.app.engine.AppPrefs
import com.konmedia.app.engine.AppUpdateInfo
import com.konmedia.app.engine.AppUpdater
import com.konmedia.app.engine.DownloadJob
import com.konmedia.app.engine.DownloadService
import com.konmedia.app.engine.DownloadStatus
import com.konmedia.app.engine.FormatOption
import com.konmedia.app.engine.ImageCache
import com.konmedia.app.engine.LocalLibrary
import com.konmedia.app.engine.LocalMediaItem
import com.konmedia.app.engine.MediaInfo
import com.konmedia.app.engine.MediaRepository
import com.konmedia.app.engine.SpotifyCollection
import com.konmedia.app.engine.SpotifyResolver
import com.konmedia.app.engine.extractFirstUrl
import com.konmedia.app.engine.formatDuration
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

class MainActivity : AppCompatActivity() {

    private lateinit var binding: ActivityMainBinding
    private lateinit var prefs: AppPrefs

    private lateinit var searchAdapter: SearchResultAdapter
    private lateinit var downloadAdapter: DownloadJobAdapter
    private lateinit var libraryAdapter: LibraryMediaAdapter

    private var libraryFilter: String = "all"
    private var activeTask: Job? = null
    private var pendingDownloadAfterPermission: (() -> Unit)? = null
    private var availableAppUpdate: AppUpdateInfo? = null
    private var downloadedUpdateApk: File? = null
    private var pendingInstallAfterSettings: Boolean = false
    private var isAppUpdateBusy: Boolean = false
    private var appUpdateProgressPct: Int = 0
    private var appUpdateStatusLine: String? = null
    private var activeSettingsBinding: SheetSettingsBinding? = null
    private var currentTab: Tab? = null

    private val colorPrimary = Color.parseColor("#F4F1EA")
    private val colorOnPrimary = Color.parseColor("#111110")
    private val colorSurfaceAlt = Color.parseColor("#22211E")
    private val colorBorder = Color.parseColor("#2D2B27")
    private val colorText = Color.parseColor("#F4F1EA")
    private val colorMuted = Color.parseColor("#A6A197")
    private val colorSubtle = Color.parseColor("#706C64")
    private val colorSuccess = Color.parseColor("#5CB87A")
    private val colorDanger = Color.parseColor("#E05A4E")
    private val colorAccent = Color.parseColor("#E04032")

    private val notificationPermLauncher =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) {
            pendingDownloadAfterPermission?.invoke()
            pendingDownloadAfterPermission = null
        }

    private val mediaPermLauncher =
        registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
            loadLibrary()
        }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        binding = ActivityMainBinding.inflate(layoutInflater)
        setContentView(binding.root)

        androidx.core.view.ViewCompat.setOnApplyWindowInsetsListener(binding.rootContainer) { view, insets ->
            val bars = insets.getInsets(androidx.core.view.WindowInsetsCompat.Type.systemBars())
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            insets
        }

        prefs = AppPrefs(this)
        DownloadService.restoreIfNeeded(this)

        setupStyleStateLists()
        setupTopBar()
        setupBottomNav()
        setupSearchTab()
        setupDownloadsTab()
        setupLibraryTab()
        observeState()
        loadLibrary()

        if (savedInstanceState == null) {
            handleIncomingIntent(intent)
            binding.rootContainer.post {
                KonMotion.animateLaunchEntrance(
                    topBar = binding.topBar,
                    searchBar = binding.searchRow,
                    emptyHero = if (binding.emptySearch.visibility == View.VISIBLE) binding.emptySearch else null,
                    bottomDock = binding.bottomDock
                )
            }
        }

        KonMotion.attachPressBounce(
            binding.btnSettings,
            binding.btnGo,
            binding.btnPaste,
            binding.btnClearInput,
            binding.btnClearFinished,
            binding.btnRefreshLibrary,
            downScale = 0.96f
        )

        checkForAppUpdateSilently()
    }

    override fun onResume() {
        super.onResume()
        if (pendingInstallAfterSettings) {
            val apk = downloadedUpdateApk
            val canInstall = Build.VERSION.SDK_INT < Build.VERSION_CODES.O ||
                packageManager.canRequestPackageInstalls()
            if (canInstall && apk != null && apk.exists()) {
                pendingInstallAfterSettings = false
                runCatching { AppUpdater.installApk(this, apk) }
                    .onFailure { err ->
                        Toast.makeText(this, err.message ?: "Install failed", Toast.LENGTH_SHORT).show()
                    }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    private fun setupStyleStateLists() {
        val navIconColors = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(colorPrimary, colorSubtle)
        )
        val navTextColors = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(colorPrimary, colorSubtle)
        )
        binding.bottomNav.itemIconTintList = navIconColors
        binding.bottomNav.itemTextColor = navTextColors
        binding.bottomNav.itemRippleColor = ColorStateList.valueOf(Color.parseColor("#1FE04032"))

        listOf(
            binding.chipFilterAll,
            binding.chipFilterVideo,
            binding.chipFilterAudio
        ).forEach { applyChipStyle(it) }
    }

    private fun applyChipStyle(chip: Chip) {
        chip.chipBackgroundColor = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(colorPrimary, colorSurfaceAlt)
        )
        chip.chipStrokeColor = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(colorPrimary, colorBorder)
        )
        chip.setTextColor(
            ColorStateList(
                arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
                intArrayOf(colorOnPrimary, colorMuted)
            )
        )
        chip.chipStrokeWidth = resources.displayMetrics.density * 1f
        chip.shapeAppearanceModel = chip.shapeAppearanceModel.toBuilder()
            .setAllCornerSizes(resources.displayMetrics.density * 8f)
            .build()
        chip.isCheckedIconVisible = false
    }

    private fun setupTopBar() {
        binding.btnSettings.setOnClickListener { showSettingsSheet() }
        binding.tvEngineStatus.setOnClickListener {
            val err = KonMediaApp.engineError.value
            if (!err.isNullOrBlank()) {
                Toast.makeText(this, err, Toast.LENGTH_SHORT).show()
            }
        }
    }

    private fun setupBottomNav() {
        binding.bottomNav.setOnItemSelectedListener { item ->
            when (item.itemId) {
                R.id.nav_search -> {
                    showTab(Tab.SEARCH)
                    true
                }

                R.id.nav_downloads -> {
                    showTab(Tab.DOWNLOADS)
                    true
                }

                R.id.nav_library -> {
                    showTab(Tab.LIBRARY)
                    ensureMediaPermissionAndLoad()
                    true
                }

                else -> false
            }
        }
        showTab(Tab.SEARCH)
    }

    private fun showTab(tab: Tab) {
        if (currentTab == tab) return
        val incoming = when (tab) {
            Tab.SEARCH -> binding.panelSearch
            Tab.DOWNLOADS -> binding.panelDownloads
            Tab.LIBRARY -> binding.panelLibrary
        }
        val others = listOf(binding.panelSearch, binding.panelDownloads, binding.panelLibrary)
        if (currentTab == null) {
            others.forEach { it.visibility = if (it === incoming) View.VISIBLE else View.GONE }
        } else {
            KonMotion.animateTabSwitch(incoming, others)
        }
        currentTab = tab
    }

    private fun setupSearchTab() {
        searchAdapter = SearchResultAdapter(
            onWatch = { item -> streamNow(item.url, item.title, isAudio = false) },
            onGet = { item -> showFormatSheet(MediaRepository.instantMediaInfoFromResult(item)) }
        )
        binding.rvSearchResults.apply {
            layoutManager = LinearLayoutManager(this@MainActivity)
            adapter = searchAdapter
            itemAnimator = null
        }

        binding.etSearchInput.doAfterTextChanged { text ->
            KonMotion.setVisibleAnimated(binding.btnClearInput, !text.isNullOrEmpty(), 150L)
        }

        binding.btnClearInput.setOnClickListener {
            binding.etSearchInput.text?.clear()
        }

        binding.etSearchInput.setOnEditorActionListener { _, actionId, _ ->
            if (actionId == EditorInfo.IME_ACTION_SEARCH ||
                actionId == EditorInfo.IME_ACTION_GO ||
                actionId == EditorInfo.IME_ACTION_DONE
            ) {
                submitSearchOrUrl()
                true
            } else {
                false
            }
        }

        binding.btnPaste.setOnClickListener {
            val clip = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
            val text = clip?.primaryClip?.takeIf { it.itemCount > 0 }
                ?.getItemAt(0)?.coerceToText(this)?.toString()?.trim().orEmpty()
            if (text.isBlank()) {
                Toast.makeText(this, "Clipboard empty", Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            val extracted = extractFirstUrl(text)
            if (extracted != null) {
                binding.etSearchInput.setText(extracted)
                binding.etSearchInput.setSelection(extracted.length)
                analyzeUrl(extracted)
            } else {
                binding.etSearchInput.setText(text)
                binding.etSearchInput.setSelection(text.length)
                runSearch(text)
            }
        }

        binding.btnGo.setOnClickListener { submitSearchOrUrl() }
    }

    private fun submitSearchOrUrl() {
        hideKeyboard()
        val raw = binding.etSearchInput.text?.toString()?.trim().orEmpty()
        if (raw.isBlank()) return

        val url = extractFirstUrl(raw)
        if (url != null) {
            analyzeUrl(url)
        } else {
            runSearch(raw)
        }
    }

    private fun runSearch(query: String) {
        activeTask?.cancel()
        setSearchBusy(true)
        binding.emptySearch.visibility = View.GONE

        activeTask = lifecycleScope.launch {
            try {
                val searchLimit = if (prefs.dataSaver) 8 else 15
                val results = MediaRepository.search(this@MainActivity, query, limit = searchLimit)
                searchAdapter.submitList(results)
                if (results.isEmpty()) {
                    binding.tvSearchEmpty.text = "No results"
                    binding.emptySearch.visibility = View.VISIBLE
                } else {
                    binding.emptySearch.visibility = View.GONE
                }
            } catch (e: CancellationException) {
                throw e
            } catch (t: Throwable) {
                Toast.makeText(
                    this@MainActivity,
                    MediaRepository.friendlyError(t),
                    Toast.LENGTH_SHORT
                ).show()
                if (searchAdapter.currentList.isEmpty()) {
                    binding.tvSearchEmpty.text = "Search or paste"
                    binding.emptySearch.visibility = View.VISIBLE
                }
            } finally {
                setSearchBusy(false)
            }
        }
    }

    private fun analyzeUrl(url: String) {
        hideKeyboard()
        activeTask?.cancel()
        setSearchBusy(true)

        activeTask = lifecycleScope.launch {
            try {
                if (SpotifyResolver.isSpotifyUrl(url)) {
                    val ref = MediaRepository.resolveSpotifyRef(url)
                    if (ref.type == "album" || ref.type == "playlist") {
                        val col = MediaRepository.expandSpotifyCollection(ref.canonicalUrl)
                        if (!isFinishing && !isDestroyed) {
                            showSpotifyCollectionDialog(col)
                        }
                        return@launch
                    }
                    val info = MediaRepository.analyze(this@MainActivity, ref.canonicalUrl)
                    if (!isFinishing && !isDestroyed) {
                        showFormatSheet(info)
                    }
                    return@launch
                }
                val info = MediaRepository.analyze(this@MainActivity, url)
                if (!isFinishing && !isDestroyed) {
                    showFormatSheet(info)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (t: Throwable) {
                Toast.makeText(
                    this@MainActivity,
                    MediaRepository.friendlyError(t),
                    Toast.LENGTH_SHORT
                ).show()
            } finally {
                setSearchBusy(false)
            }
        }
    }

    private fun showSpotifyCollectionDialog(col: SpotifyCollection) {
        val count = col.tracks.size
        val preview = col.tracks.take(8).mapIndexed { idx, tr ->
            val name = SpotifyResolver.formatDisplayTitle(tr.artist, tr.title)
            "${idx + 1}. $name"
        }.joinToString("\n")
        val more = if (count > 8) "\n…and ${count - 8} more tracks" else ""
        val kindLabel = if (col.type == "album") "Album" else "Playlist"

        MaterialAlertDialogBuilder(this)
            .setTitle("${col.title} ($kindLabel · $count tracks)")
            .setMessage("$preview$more\n\nEach track is matched to the best public audio stream and saved as MP3.")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Download all (MP3)") { _, _ ->
                if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
                    Toast.makeText(this, "Wi-Fi only", Toast.LENGTH_SHORT).show()
                    return@setPositiveButton
                }
                val mp3 = MediaRepository.audioMp3Format()
                runWithNotificationPermission {
                    col.tracks.forEach { tr ->
                        val title = SpotifyResolver.formatDisplayTitle(tr.artist, tr.title)
                        DownloadService.enqueue(
                            this,
                            tr.canonicalUrl,
                            title,
                            mp3,
                            tr.thumbnailUrl ?: col.thumbnailUrl
                        )
                    }
                    Toast.makeText(this, "Queued $count songs", Toast.LENGTH_SHORT).show()
                    binding.bottomNav.selectedItemId = R.id.nav_downloads
                }
            }
            .show()
    }

    private fun streamNow(url: String, fallbackTitle: String, isAudio: Boolean) {
        activeTask?.cancel()
        setSearchBusy(true)

        activeTask = lifecycleScope.launch {
            try {
                val (resolvedTitle, streamUrl) =
                    MediaRepository.resolveStreamUrl(this@MainActivity, url, isAudio, prefs.dataSaver)
                val title = resolvedTitle.ifBlank { fallbackTitle }
                startActivity(PlayerActivity.createIntent(this@MainActivity, streamUrl, title, isAudio))
            } catch (e: CancellationException) {
                throw e
            } catch (t: Throwable) {
                Toast.makeText(
                    this@MainActivity,
                    MediaRepository.friendlyError(t),
                    Toast.LENGTH_SHORT
                ).show()
            } finally {
                setSearchBusy(false)
            }
        }
    }

    private fun setSearchBusy(busy: Boolean) {
        binding.progressSearch.visibility = if (busy) View.VISIBLE else View.GONE
        binding.btnGo.isEnabled = !busy
    }

    private fun setupDownloadsTab() {
        downloadAdapter = DownloadJobAdapter(
            onPause = { job -> DownloadService.pause(this, job.id) },
            onResume = { job ->
                if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
                    Toast.makeText(this, "Wi-Fi only", Toast.LENGTH_SHORT).show()
                } else {
                    DownloadService.resume(this, job.id)
                }
            },
            onCancel = { job ->
                if (job.progress >= 1f && job.status != DownloadStatus.PAUSED) {
                    MaterialAlertDialogBuilder(this)
                        .setTitle("Stop at ${job.progress.toInt()}%?")
                        .setMessage("Pause keeps your ${job.progress.toInt()}% progress so you can resume anytime on Wi-Fi.")
                        .setPositiveButton("Pause & keep") { _, _ ->
                            DownloadService.pause(this, job.id)
                        }
                        .setNegativeButton("Delete") { _, _ ->
                            DownloadService.cancel(this, job.id)
                        }
                        .show()
                } else if (job.progress >= 1f) {
                    MaterialAlertDialogBuilder(this)
                        .setTitle("Delete ${job.progress.toInt()}% saved?")
                        .setMessage("This removes the saved partial download from your phone.")
                        .setPositiveButton("Keep") { _, _ -> }
                        .setNegativeButton("Delete") { _, _ ->
                            DownloadService.cancel(this, job.id)
                        }
                        .show()
                } else {
                    DownloadService.cancel(this, job.id)
                }
            },
            onRetry = { job ->
                if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
                    Toast.makeText(this, "Wi-Fi only", Toast.LENGTH_SHORT).show()
                } else {
                    DownloadService.retry(this, job.id)
                }
            },
            onWatch = { job -> playJob(job) },
            onDismiss = { job -> DownloadService.dismiss(this, job.id) }
        )

        binding.rvDownloads.apply {
            layoutManager = LinearLayoutManager(this@MainActivity)
            adapter = downloadAdapter
            itemAnimator = null
        }

        binding.btnClearFinished.setOnClickListener {
            DownloadService.clearFinished(this)
        }
    }

    private fun playJob(job: DownloadJob) {
        val uri = job.outputUri ?: return
        startActivity(
            PlayerActivity.createIntent(
                this,
                uri.toString(),
                job.outputName?.substringBeforeLast('.') ?: job.title,
                job.format.isAudio
            )
        )
    }

    private fun setupLibraryTab() {
        libraryAdapter = LibraryMediaAdapter(
            onPlay = { item ->
                startActivity(
                    PlayerActivity.createIntent(
                        this,
                        item.uri.toString(),
                        item.name.substringBeforeLast('.'),
                        !item.isVideo
                    )
                )
            },
            onShare = { item -> shareMedia(item) },
            onDelete = { item -> confirmDeleteMedia(item) }
        )

        binding.rvLibrary.apply {
            layoutManager = LinearLayoutManager(this@MainActivity)
            adapter = libraryAdapter
            itemAnimator = null
        }

        binding.cgLibraryFilter.setOnCheckedStateChangeListener { _, checkedIds ->
            libraryFilter = when (checkedIds.firstOrNull()) {
                R.id.chipFilterVideo -> "video"
                R.id.chipFilterAudio -> "audio"
                else -> "all"
            }
            loadLibrary()
        }

        binding.btnRefreshLibrary.setOnClickListener {
            ensureMediaPermissionAndLoad()
        }
    }

    private fun ensureMediaPermissionAndLoad() {
        val needed = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            listOf(
                Manifest.permission.READ_MEDIA_VIDEO,
                Manifest.permission.READ_MEDIA_AUDIO
            ).filter {
                ContextCompat.checkSelfPermission(this, it) != PackageManager.PERMISSION_GRANTED
            }
        } else {
            val perm = Manifest.permission.READ_EXTERNAL_STORAGE
            if (ContextCompat.checkSelfPermission(this, perm) != PackageManager.PERMISSION_GRANTED) {
                listOf(perm)
            } else {
                emptyList()
            }
        }

        if (needed.isNotEmpty()) {
            mediaPermLauncher.launch(needed.toTypedArray())
        } else {
            loadLibrary()
        }
    }

    private fun loadLibrary() {
        lifecycleScope.launch {
            try {
                val items = LocalLibrary.listMedia(this@MainActivity, libraryFilter)
                libraryAdapter.submitList(items)
                binding.emptyLibrary.visibility = if (items.isEmpty()) View.VISIBLE else View.GONE
            } catch (t: Throwable) {
                Toast.makeText(
                    this@MainActivity,
                    MediaRepository.friendlyError(t),
                    Toast.LENGTH_SHORT
                ).show()
            }
        }
    }

    private fun shareMedia(item: LocalMediaItem) {
        try {
            val shareUri = LocalLibrary.getShareUri(this, item)
            val intent = Intent(Intent.ACTION_SEND).apply {
                type = if (item.isVideo) "video/*" else "audio/*"
                putExtra(Intent.EXTRA_STREAM, shareUri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
            startActivity(Intent.createChooser(intent, "Share"))
        } catch (t: Throwable) {
            Toast.makeText(this, MediaRepository.friendlyError(t), Toast.LENGTH_SHORT).show()
        }
    }

    private fun confirmDeleteMedia(item: LocalMediaItem) {
        MaterialAlertDialogBuilder(this)
            .setTitle("Delete?")
            .setMessage(item.name)
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Delete") { _, _ ->
                lifecycleScope.launch {
                    val ok = LocalLibrary.delete(this@MainActivity, item)
                    if (ok) {
                        loadLibrary()
                    } else {
                        Toast.makeText(this@MainActivity, "Delete failed", Toast.LENGTH_SHORT).show()
                    }
                }
            }
            .show()
    }

    private fun showFormatSheet(info: MediaInfo) {
        val dialog = BottomSheetDialog(this)
        val sheetBinding = SheetFormatPickerBinding.inflate(layoutInflater)
        dialog.setContentView(sheetBinding.root)
        clearBottomSheetBackground(dialog)

        sheetBinding.tvSheetTitle.text = info.title
        val durText = if (info.durationSec > 0L) formatDuration(info.durationSec) else ""
        if (durText.isNotEmpty()) {
            sheetBinding.tvSheetDuration.text = durText
            sheetBinding.tvSheetDuration.visibility = View.VISIBLE
        } else {
            sheetBinding.tvSheetDuration.visibility = View.GONE
        }
        val meta = buildList {
            if (info.uploader.isNotBlank()) add(info.uploader)
            if (durText.isNotEmpty()) add(durText)
        }.joinToString(" · ")
        sheetBinding.tvSheetMeta.text = meta
        sheetBinding.tvSheetMeta.visibility = if (meta.isEmpty()) View.GONE else View.VISIBLE

        ImageCache.load(sheetBinding.ivSheetThumb, info.thumbnailUrl)

        val formats = info.formats.ifEmpty {
            listOf(
                FormatOption(
                    id = "best",
                    label = "Best MP4",
                    ext = "mp4",
                    isAudio = false,
                    formatSelector = "best[ext=mp4]/best"
                )
            )
        }

        val chipToFormat = mutableMapOf<Int, FormatOption>()
        var defaultChipId = -1
        val preferred = if (prefs.dataSaver && prefs.defaultQuality in setOf("1080", "720", "best")) {
            "480"
        } else {
            prefs.defaultQuality
        }

        formats.forEach { option ->
            val chip = Chip(this).apply {
                id = View.generateViewId()
                text = compactFormatLabel(option)
                isCheckable = true
                textSize = 13f
                applyChipStyle(this)
            }
            chipToFormat[chip.id] = option
            sheetBinding.cgFormats.addView(chip)

            if (defaultChipId == -1 && matchesPreferredQuality(option, preferred)) {
                defaultChipId = chip.id
            }
        }

        if (defaultChipId == -1) {
            defaultChipId = sheetBinding.cgFormats.getChildAt(0)?.id ?: -1
        }
        if (defaultChipId != -1) {
            sheetBinding.cgFormats.check(defaultChipId)
        }

        sheetBinding.btnSheetWatch.setOnClickListener {
            val selected = chipToFormat[sheetBinding.cgFormats.checkedChipId] ?: formats.first()
            dialog.dismiss()
            streamNow(info.url, info.title, selected.isAudio)
        }

        sheetBinding.btnSheetDownload.setOnClickListener {
            if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
                Toast.makeText(this, "Wi-Fi only", Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            val selected = chipToFormat[sheetBinding.cgFormats.checkedChipId] ?: formats.first()
            val start = {
                DownloadService.enqueue(
                    this,
                    info.url,
                    info.title,
                    selected,
                    info.thumbnailUrl
                )
                dialog.dismiss()
                binding.bottomNav.selectedItemId = R.id.nav_downloads
            }
            runWithNotificationPermission(start)
        }

        KonMotion.attachPressBounce(
            sheetBinding.btnSheetWatch,
            sheetBinding.btnSheetDownload,
            downScale = 0.94f
        )
        dialog.show()
        KonMotion.animateSheetIn(sheetBinding.root)
        KonMotion.animateChipsIn(sheetBinding.cgFormats)
    }

    private fun compactFormatLabel(option: FormatOption): String {
        val raw = option.label.trim()
        return when {
            raw.equals("Best MP4", ignoreCase = true) -> "Best MP4"
            raw.contains("1080") -> "1080p"
            raw.contains("720") -> "720p"
            raw.contains("480") -> "480p"
            raw.contains("360") -> "360p"
            raw.equals("Audio MP3", ignoreCase = true) -> "MP3"
            raw.equals("Audio M4A", ignoreCase = true) -> "M4A"
            else -> raw
        }
    }

    private fun matchesPreferredQuality(option: FormatOption, pref: String): Boolean {
        return when (pref) {
            "1080" -> !option.isAudio && (option.height == 1080 || option.label.contains("1080"))
            "720" -> !option.isAudio && (option.height == 720 || option.label.contains("720"))
            "480" -> !option.isAudio && (option.height == 480 || option.label.contains("480"))
            "360" -> !option.isAudio && (option.height == 360 || option.label.contains("360"))
            "best" -> !option.isAudio && (option.id.contains("best", true) || option.label.contains("Best", true))
            "audio_mp3" -> option.isAudio && option.ext.equals("mp3", ignoreCase = true)
            "audio_m4a" -> option.isAudio && option.ext.equals("m4a", ignoreCase = true)
            else -> false
        }
    }

    private fun showSettingsSheet() {
        val dialog = BottomSheetDialog(this)
        val sheetBinding = SheetSettingsBinding.inflate(layoutInflater)
        dialog.setContentView(sheetBinding.root)
        clearBottomSheetBackground(dialog)

        val qualityChips = listOf(
            sheetBinding.chipQ1080 to "1080",
            sheetBinding.chipQ720 to "720",
            sheetBinding.chipQ480 to "480",
            sheetBinding.chipQBest to "best",
            sheetBinding.chipQMp3 to "audio_mp3",
            sheetBinding.chipQM4a to "audio_m4a"
        )
        qualityChips.forEach { (chip, _) -> applyChipStyle(chip) }

        val currentQuality = prefs.defaultQuality
        val matchedChip = qualityChips.firstOrNull { it.second == currentQuality }?.first
            ?: sheetBinding.chipQ720
        sheetBinding.cgDefaultQuality.check(matchedChip.id)

        sheetBinding.cgDefaultQuality.setOnCheckedStateChangeListener { _, checkedIds ->
            val id = checkedIds.firstOrNull() ?: return@setOnCheckedStateChangeListener
            qualityChips.firstOrNull { it.first.id == id }?.second?.let {
                prefs.defaultQuality = it
            }
        }

        sheetBinding.switchWifiOnly.isChecked = prefs.wifiOnly
        sheetBinding.switchWifiOnly.setOnCheckedChangeListener { _, checked ->
            prefs.wifiOnly = checked
            if (checked) {
                DownloadService.enforceWifiPolicy(this)
                if (!MediaRepository.isOnWifi(this)) {
                    Toast.makeText(this, "Wi-Fi only on — waiting for Wi-Fi", Toast.LENGTH_SHORT).show()
                }
            }
        }

        sheetBinding.switchDataSaver.isChecked = prefs.dataSaver
        sheetBinding.switchDataSaver.setOnCheckedChangeListener { _, checked ->
            prefs.dataSaver = checked
            ImageCache.dataSaverEnabled = checked
            Toast.makeText(
                this,
                if (checked) "Data saver on" else "Data saver off",
                Toast.LENGTH_SHORT
            ).show()
        }

        val installedVer = KonMediaApp.getEngineVersion(this)
        val engineErr = KonMediaApp.engineError.value
        sheetBinding.tvUpdateStatus.text = when {
            !engineErr.isNullOrBlank() -> "Engine error · ${engineErr.take(30)}"
            !installedVer.isNullOrBlank() -> "Engine · $installedVer"
            else -> "Engine"
        }

        val lastErr = MediaRepository.readLastError(this)
        if (!lastErr.isNullOrBlank()) {
            sheetBinding.tvLastErrorText.text = lastErr.lineSequence().lastOrNull { it.isNotBlank() }?.take(120) ?: lastErr.take(120)
            sheetBinding.rowLastError.visibility = View.VISIBLE
            sheetBinding.rowLastError.setOnClickListener {
                val clip = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                clip?.setPrimaryClip(android.content.ClipData.newPlainText("KON Media Error", lastErr))
                Toast.makeText(this, "Error copied", Toast.LENGTH_SHORT).show()
            }
        } else {
            sheetBinding.rowLastError.visibility = View.GONE
        }

        activeSettingsBinding = sheetBinding
        dialog.setOnDismissListener {
            if (activeSettingsBinding === sheetBinding) {
                activeSettingsBinding = null
            }
        }
        refreshSettingsAppUpdateUi()

        sheetBinding.btnUpdateApp.setOnClickListener {
            handleAppUpdateButtonClick()
        }

        sheetBinding.btnUpdateEngine.setOnClickListener {
            if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
                sheetBinding.tvUpdateStatus.text = "Wi-Fi only — connect to Wi-Fi"
                sheetBinding.tvUpdateStatus.setTextColor(colorAccent)
                Toast.makeText(this, "Wi-Fi only — connect to Wi-Fi", Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            sheetBinding.btnUpdateEngine.isEnabled = false
            sheetBinding.tvUpdateStatus.text = "Checking…"
            sheetBinding.tvUpdateStatus.setTextColor(colorAccent)

            lifecycleScope.launch {
                try {
                    val status = MediaRepository.updateEngine(this@MainActivity)
                    sheetBinding.tvUpdateStatus.text = status
                    sheetBinding.tvUpdateStatus.setTextColor(colorSuccess)
                } catch (t: Throwable) {
                    sheetBinding.tvUpdateStatus.text = MediaRepository.friendlyError(t)
                    sheetBinding.tvUpdateStatus.setTextColor(colorDanger)
                } finally {
                    sheetBinding.btnUpdateEngine.isEnabled = true
                }
            }
        }

        val (verName, _) = getAppVersionInfo()
        sheetBinding.tvSettingsAboutMeta.text = "Made by PK Intelligence · v$verName"
        sheetBinding.rowAboutApp.setOnClickListener {
            dialog.dismiss()
            showAboutSheet()
        }

        KonMotion.attachPressBounce(
            sheetBinding.btnUpdateApp,
            sheetBinding.btnUpdateEngine,
            downScale = 0.96f
        )
        dialog.show()
        KonMotion.animateSheetIn(sheetBinding.root)
        KonMotion.animateChipsIn(sheetBinding.cgDefaultQuality)
    }

    private fun checkForAppUpdateSilently() {
        lifecycleScope.launch {
            delay(2_500L)
            runCatching {
                val info = AppUpdater.checkForUpdate(this@MainActivity)
                if (info.isUpdateAvailable) {
                    availableAppUpdate = info
                    binding.viewUpdateDot.visibility = View.VISIBLE
                    val sizeMb = if (info.activeDownloadSize > 0L) {
                        String.format(" · %.1f MB", info.activeDownloadSize / (1024.0 * 1024.0))
                    } else {
                        ""
                    }
                    appUpdateStatusLine = if (info.isDeltaUpdate) {
                        "Patch ready · v${info.remoteVersionName}$sizeMb"
                    } else {
                        "New version ready · v${info.remoteVersionName}$sizeMb"
                    }
                } else {
                    availableAppUpdate = null
                    binding.viewUpdateDot.visibility = View.GONE
                    appUpdateStatusLine = "Up to date · v${info.currentVersionName}"
                }
                refreshSettingsAppUpdateUi()
            }
        }
    }

    private fun handleAppUpdateButtonClick() {
        if (isAppUpdateBusy) return

        val readyApk = downloadedUpdateApk
        val pendingUpdate = availableAppUpdate
        if (readyApk != null && readyApk.exists() && pendingUpdate?.isUpdateAvailable == true) {
            triggerApkInstall(readyApk)
            return
        }

        if (pendingUpdate != null && pendingUpdate.isUpdateAvailable) {
            startAppUpdateDownload(pendingUpdate)
            return
        }

        isAppUpdateBusy = true
        appUpdateStatusLine = "Checking for new version…"
        appUpdateProgressPct = -1
        refreshSettingsAppUpdateUi()

        lifecycleScope.launch {
            try {
                val info = AppUpdater.checkForUpdate(this@MainActivity)
                if (info.isUpdateAvailable) {
                    availableAppUpdate = info
                    binding.viewUpdateDot.visibility = View.VISIBLE
                    if (prefs.wifiOnly && !MediaRepository.isOnWifi(this@MainActivity)) {
                        val sizeMb = if (info.activeDownloadSize > 0L) {
                            String.format(" (%.1f MB)", info.activeDownloadSize / (1024.0 * 1024.0))
                        } else {
                            ""
                        }
                        appUpdateStatusLine = "v${info.remoteVersionName}$sizeMb — connect to Wi-Fi"
                        isAppUpdateBusy = false
                        appUpdateProgressPct = 0
                        refreshSettingsAppUpdateUi()
                        Toast.makeText(this@MainActivity, "Wi-Fi only — connect to Wi-Fi", Toast.LENGTH_SHORT).show()
                    } else {
                        appUpdateStatusLine = if (info.isDeltaUpdate) {
                            "Downloading patch v${info.remoteVersionName}…"
                        } else {
                            "Found v${info.remoteVersionName} — downloading…"
                        }
                        isAppUpdateBusy = false
                        refreshSettingsAppUpdateUi()
                        startAppUpdateDownload(info)
                    }
                } else {
                    availableAppUpdate = null
                    binding.viewUpdateDot.visibility = View.GONE
                    appUpdateStatusLine = "Up to date · v${info.currentVersionName}"
                    isAppUpdateBusy = false
                    appUpdateProgressPct = 0
                    refreshSettingsAppUpdateUi()
                }
            } catch (t: Throwable) {
                appUpdateStatusLine = t.message?.take(60) ?: "Check failed"
                isAppUpdateBusy = false
                appUpdateProgressPct = 0
                refreshSettingsAppUpdateUi(isError = true)
            }
        }
    }

    private fun startAppUpdateDownload(info: AppUpdateInfo) {
        if (prefs.wifiOnly && !MediaRepository.isOnWifi(this)) {
            appUpdateStatusLine = "v${info.remoteVersionName} ready — connect to Wi-Fi"
            appUpdateProgressPct = 0
            refreshSettingsAppUpdateUi()
            Toast.makeText(this, "Wi-Fi only — connect to Wi-Fi", Toast.LENGTH_SHORT).show()
            return
        }
        isAppUpdateBusy = true
        appUpdateProgressPct = 0
        var activePhase = if (info.isDeltaUpdate) "Patch" else "Downloading"
        appUpdateStatusLine = "$activePhase · v${info.remoteVersionName}…"
        refreshSettingsAppUpdateUi()

        lifecycleScope.launch {
            try {
                val apkFile = AppUpdater.downloadUpdate(
                    ctx = this@MainActivity,
                    info = info,
                    onProgress = { pct, downloaded, total ->
                        runOnUiThread {
                            appUpdateProgressPct = pct
                            val dlMb = downloaded / (1024.0 * 1024.0)
                            appUpdateStatusLine = when {
                                activePhase == "Applying patch" && pct >= 0 ->
                                    String.format("Applying patch %d%%", pct)
                                activePhase == "Applying patch" ->
                                    "Applying patch…"
                                total > 0L && pct >= 0 -> {
                                    val totalMb = total / (1024.0 * 1024.0)
                                    String.format("%s %d%% · %.1f / %.1f MB", activePhase, pct, dlMb, totalMb)
                                }
                                else ->
                                    String.format("%s · %.1f MB", activePhase, dlMb)
                            }
                            refreshSettingsAppUpdateUi()
                        }
                    },
                    onStatus = { statusText ->
                        runOnUiThread {
                            activePhase = statusText.removeSuffix("…")
                            appUpdateStatusLine = statusText
                            refreshSettingsAppUpdateUi()
                        }
                    }
                )
                downloadedUpdateApk = apkFile
                isAppUpdateBusy = false
                appUpdateProgressPct = 100
                appUpdateStatusLine = "Ready to install · v${info.remoteVersionName}"
                refreshSettingsAppUpdateUi()
                triggerApkInstall(apkFile)
            } catch (t: Throwable) {
                isAppUpdateBusy = false
                appUpdateProgressPct = 0
                appUpdateStatusLine = t.message?.take(60) ?: "Download failed"
                refreshSettingsAppUpdateUi(isError = true)
            }
        }
    }

    private fun triggerApkInstall(apkFile: File) {
        runCatching {
            val launched = AppUpdater.installApk(this, apkFile)
            if (!launched) {
                pendingInstallAfterSettings = true
                Toast.makeText(
                    this,
                    "Allow installing apps, then return here",
                    Toast.LENGTH_LONG
                ).show()
            }
        }.onFailure { err ->
            Toast.makeText(this, err.message ?: "Could not open installer", Toast.LENGTH_SHORT).show()
        }
    }

    private fun refreshSettingsAppUpdateUi(isError: Boolean = false) {
        val sb = activeSettingsBinding ?: return
        val (verName, _) = getAppVersionInfo()
        val update = availableAppUpdate
        val readyApk = downloadedUpdateApk

        sb.tvAppUpdateStatus.text = when {
            update?.isUpdateAvailable == true -> "App · v$verName → v${update.remoteVersionName}"
            else -> "App · v$verName"
        }

        val metaText = appUpdateStatusLine ?: when {
            update?.isUpdateAvailable == true && update.notes.isNotBlank() -> update.notes
            update?.isUpdateAvailable == true -> "Tap Update to download"
            else -> ""
        }
        sb.tvAppUpdateMeta.text = metaText
        sb.tvAppUpdateMeta.visibility = if (metaText.isBlank()) View.GONE else View.VISIBLE

        val metaColor = when {
            isError -> colorDanger
            update?.isUpdateAvailable == true && !isAppUpdateBusy -> colorSuccess
            appUpdateStatusLine?.startsWith("Up to date") == true -> colorSuccess
            else -> colorSubtle
        }
        sb.tvAppUpdateMeta.setTextColor(metaColor)

        if (isAppUpdateBusy) {
            sb.pbAppUpdate.visibility = View.VISIBLE
            if (appUpdateProgressPct < 0) {
                sb.pbAppUpdate.isIndeterminate = true
            } else {
                sb.pbAppUpdate.isIndeterminate = false
                sb.pbAppUpdate.setProgressCompat(appUpdateProgressPct, true)
            }
            sb.btnUpdateApp.isEnabled = false
            sb.btnUpdateApp.text = if (appUpdateProgressPct >= 0) "$appUpdateProgressPct%" else "…"
        } else {
            sb.pbAppUpdate.visibility = View.GONE
            sb.btnUpdateApp.isEnabled = true
            sb.btnUpdateApp.text = when {
                readyApk != null && readyApk.exists() && update?.isUpdateAvailable == true -> "Install"
                update?.isUpdateAvailable == true -> "Update"
                else -> "Check"
            }
        }
    }

    private fun showAboutSheet() {
        val dialog = BottomSheetDialog(this)
        val aboutBinding = SheetAboutBinding.inflate(layoutInflater)
        dialog.setContentView(aboutBinding.root)
        clearBottomSheetBackground(dialog)

        val (verName, verCode) = getAppVersionInfo()
        aboutBinding.tvAboutVersion.text = "Version $verName ($verCode)"

        val engineVer = KonMediaApp.getEngineVersion(this)
        aboutBinding.tvAboutEngine.text = if (!engineVer.isNullOrBlank()) {
            "yt-dlp $engineVer · FFmpeg"
        } else {
            "yt-dlp · FFmpeg · QuickJS"
        }

        aboutBinding.rowAboutSource.setOnClickListener {
            runCatching {
                startActivity(Intent(Intent.ACTION_VIEW, Uri.parse("https://github.com/not-Phana/KON-Media")))
            }
        }

        dialog.show()
        KonMotion.animateSheetIn(aboutBinding.root)
    }

    private fun getAppVersionInfo(): Pair<String, Long> {
        return AppUpdater.getInstalledVersion(this)
    }

    private fun clearBottomSheetBackground(dialog: BottomSheetDialog) {
        dialog.setOnShowListener {
            val bottomSheet =
                dialog.findViewById<View>(com.google.android.material.R.id.design_bottom_sheet)
            bottomSheet?.setBackgroundColor(Color.TRANSPARENT)
        }
    }

    private fun observeState() {
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                launch {
                    KonMediaApp.engineReady.collect { ready ->
                        updateEngineBadge(ready, KonMediaApp.engineError.value)
                    }
                }
                launch {
                    KonMediaApp.engineError.collect { err ->
                        updateEngineBadge(KonMediaApp.engineReady.value, err)
                    }
                }
                launch {
                    DownloadService.jobs.collect { jobs ->
                        downloadAdapter.submitList(jobs)
                        binding.emptyDownloads.visibility =
                            if (jobs.isEmpty()) View.VISIBLE else View.GONE
                        binding.tvDownloadsHeader.text =
                            if (jobs.isEmpty()) "Queue" else "Queue · ${jobs.size}"
                    }
                }
            }
        }
    }

    private fun updateEngineBadge(ready: Boolean, error: String?) {
        when {
            !error.isNullOrBlank() -> {
                binding.tvEngineStatus.text = "Engine error"
                binding.tvEngineStatus.setTextColor(colorDanger)
                binding.tvEngineStatus.visibility = View.VISIBLE
            }

            !ready -> {
                binding.tvEngineStatus.text = "Loading…"
                binding.tvEngineStatus.setTextColor(colorAccent)
                binding.tvEngineStatus.visibility = View.VISIBLE
            }

            else -> {
                binding.tvEngineStatus.visibility = View.GONE
            }
        }
    }

    private fun handleIncomingIntent(intent: Intent?) {
        if (intent?.action != Intent.ACTION_SEND) return
        val type = intent.type ?: return
        if (!type.startsWith("text/")) return

        val shared = intent.getStringExtra(Intent.EXTRA_TEXT) ?: return
        val url = extractFirstUrl(shared) ?: return

        binding.bottomNav.selectedItemId = R.id.nav_search
        binding.etSearchInput.setText(url)
        binding.etSearchInput.setSelection(url.length)
        analyzeUrl(url)

        // Prevent re-handling on config change
        intent.action = Intent.ACTION_MAIN
    }

    private fun runWithNotificationPermission(action: () -> Unit) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            ContextCompat.checkSelfPermission(
                this,
                Manifest.permission.POST_NOTIFICATIONS
            ) != PackageManager.PERMISSION_GRANTED
        ) {
            pendingDownloadAfterPermission = action
            notificationPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else {
            action()
        }
    }

    private fun hideKeyboard() {
        val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
        currentFocus?.let { view ->
            imm?.hideSoftInputFromWindow(view.windowToken, 0)
        }
    }

    private enum class Tab { SEARCH, DOWNLOADS, LIBRARY }
}
