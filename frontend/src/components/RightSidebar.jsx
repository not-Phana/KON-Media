import React, { useState, useEffect, useRef } from "react";
import {
  Music,
  Play,
  Pause,
  PlusCircle,
  CheckCircle2,
  Download,
  ListMusic,
  Clock,
  FolderOpen,
  Loader2,
    AlertCircle,
  X,
  Volume2,
  Film,
  Sparkles,
  Mic2,
  Maximize2,
  Target,
} from "lucide-react";
import { KonFlashIcon, KonPrecisionIcon } from "./KonIcons";
import { saveLyricsOffset } from "../api";
import {
  findCompletedDownload,
  resolveItemDownloadUrl,
  getItemFilename,
} from "../utils/deviceDownload";

function formatDuration(seconds) {
  if (!seconds || seconds <= 0) return "";
  const m = Math.floor(seconds / 60);
  const s = Math.floor(seconds % 60);
  return `${m}:${s < 10 ? "0" : ""}${s}`;
}

function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  return `${(bytes / Math.pow(1024, i)).toFixed(1)} ${units[i]}`;
}

export default function RightSidebar({
  currentTrack,
  isPlaying,
  isLoadingAudio,
  onTogglePlay,
  onPlayCandidate,
  onToggleFavorite,
  isFavorite = false,
  onDirectDownload,
  playbackQueue = [],
  queueIndex = -1,
  onToggleQueue,
  activeTasks = [],
  history = [],
  onCancelTask,
  onOpenFile,
  lyricsData,
  isLoadingLyrics = false,
  lyricsError = null,
  onOpenFullscreenLyrics,
  glassMode = false,
}) {
  const isFlash =
    currentTrack?.engine_mode === "flash" ||
    currentTrack?.model?.toLowerCase().includes("flash");

  // Active synced lyric line tracking - strictly isolated to avoid unnecessary re-renders
  const [currentTime, setCurrentTime] = useState(0);
  const [syncOffset, setSyncOffset] = useState(0);
  const [activeLineIndex, setActiveLineIndex] = useState(-1);
  const lyricsContainerRef = useRef(null);
  const linesRef = useRef([]);
  useEffect(() => {
    linesRef.current = lyricsData?.lines || [];
  }, [lyricsData?.lines]);

  const syncOffsetRef = useRef(0);
  useEffect(() => {
    syncOffsetRef.current = syncOffset;
  }, [syncOffset]);

  // Load saved timing offset for current track
  useEffect(() => {
    if (!currentTrack?.id && !currentTrack?.url) {
      setSyncOffset(0);
      return;
    }
    const key = `kon_lyric_offset_${currentTrack.id || currentTrack.url}`;
    try {
      const saved = parseFloat(localStorage.getItem(key) || "0") || 0;
      setSyncOffset(saved);
    } catch (_) {
      setSyncOffset(0);
    }
  }, [currentTrack]);

  const handleSetOffset = (newOffset) => {
    const rounded = Math.round(newOffset * 10) / 10;
    setSyncOffset(rounded);
    const key = `kon_lyric_offset_${currentTrack?.id || currentTrack?.url}`;
    try {
      if (key) {
        if (rounded === 0) {
          localStorage.removeItem(key);
        } else {
          localStorage.setItem(key, String(rounded));
        }
      }
    } catch (_) {}
    if (currentTrack) {
      saveLyricsOffset({
        title: currentTrack.song_title || currentTrack.clean_title || currentTrack.title,
        artist: currentTrack.artist || currentTrack.uploader || "",
        offset: rounded,
        filePath: currentTrack.file_path,
      });
    }
  };

  const handleAdjustOffset = (delta) => {
    handleSetOffset(syncOffset + delta);
  };

  const handleSyncToNow = () => {
    const lines = linesRef.current;
    if (!lines || lines.length === 0) return;
    const targetLine = activeLineIndex >= 0 ? lines[activeLineIndex] : lines[0];
    if (targetLine) {
      const delta = currentTime - targetLine.time;
      handleSetOffset(delta);
    }
  };

  // Reset active line when track or lyrics payload changes
  useEffect(() => {
    setActiveLineIndex(-1);
  }, [lyricsData]);

  // Audio timeupdate listener: ONLY updates state when active lyric line actually changes
  useEffect(() => {
    let lastIndex = -1;

    const handleTime = (e) => {
      const rawTime = e.detail?.currentTime || 0;
      setCurrentTime(rawTime);
      const effectiveTime = Math.max(0, rawTime - syncOffsetRef.current);
      const lines = linesRef.current;
      if (!lines || lines.length === 0) return;

      let found = -1;
      for (let i = 0; i < lines.length; i++) {
        if (effectiveTime >= lines[i].time) {
          found = i;
        } else {
          break;
        }
      }

      if (found !== lastIndex) {
        lastIndex = found;
        setActiveLineIndex(found);
      }
    };

    window.addEventListener("kon_audio_timeupdate", handleTime);
    return () => window.removeEventListener("kon_audio_timeupdate", handleTime);
  }, []);

  const lines = lyricsData?.lines || [];
  const isSynced = lyricsData?.synced && lines.length > 0;

  const [isSidebarScrolledAway, setIsSidebarScrolledAway] = useState(false);
  const userScrolledSidebarRef = useRef(false);

  useEffect(() => {
    const container = lyricsContainerRef.current;
    if (!container) return;

    const onUserScroll = () => {
      userScrolledSidebarRef.current = true;
      if (activeLineIndex < 0) return;
      const lineElements = container.querySelectorAll("[data-sidebar-lyric]");
      const activeEl = lineElements[activeLineIndex];
      if (!activeEl) return;

      const containerHeight = container.clientHeight;
      const elOffsetTop = activeEl.offsetTop;
      const elHeight = activeEl.clientHeight;

      const isVisible =
        elOffsetTop >= container.scrollTop + 8 &&
        elOffsetTop + elHeight <= container.scrollTop + containerHeight - 8;

      setIsSidebarScrolledAway(!isVisible);
    };

    container.addEventListener("scroll", onUserScroll, { passive: true });
    return () => container.removeEventListener("scroll", onUserScroll);
  }, [activeLineIndex]);

  // Stable sidebar lyrics view: ONLY scrolls when the active line goes out of view
  const ensureLineVisible = () => {
    userScrolledSidebarRef.current = false;
    setIsSidebarScrolledAway(false);
    const container = lyricsContainerRef.current;
    if (!container || activeLineIndex < 0) return;

    const lineElements = container.querySelectorAll("[data-sidebar-lyric]");
    const activeEl = lineElements[activeLineIndex];
    if (!activeEl) return;

    const containerHeight = container.clientHeight;
    const elOffsetTop = activeEl.offsetTop;
    const elHeight = activeEl.clientHeight;

    // Check if line is already comfortably visible in the box
    const isVisible =
      elOffsetTop >= container.scrollTop + 8 &&
      elOffsetTop + elHeight <= container.scrollTop + containerHeight - 8;

    // If already in view, stay completely STILL - do not move!
    if (isVisible) return;

    // Gently bring the new batch of lines into view
    const targetScroll = Math.max(0, elOffsetTop - 12);
    container.scrollTo({
      top: targetScroll,
      behavior: "smooth",
    });
  };

  useEffect(() => {
    ensureLineVisible();
  }, [activeLineIndex]);

  const handleLineClick = (lineTime) => {
    const target = Math.max(0, lineTime + (syncOffsetRef.current || 0));
    window.dispatchEvent(new CustomEvent("kon_audio_seek", { detail: { time: target } }));
  };

  // Next up items in queue (excluding current)
  const upNextItems =
    playbackQueue.length > 0 && queueIndex >= 0
      ? playbackQueue.slice(queueIndex + 1, queueIndex + 4)
      : playbackQueue.slice(0, 3);

  // Active downloads in progress
  const inProgressTasks = activeTasks.filter((t) =>
    ["queued", "downloading", "processing", "verifying"].includes(t.status)
  );

  return (
    <aside
      className="hidden xl:flex flex-col w-88 2xl:w-[410px] shrink-0 space-y-4 select-none sticky top-2 self-start h-[calc(100vh-1rem)] overflow-y-auto pr-0 no-scrollbar neu-custom-scrollbar"
      style={{
        scrollbarWidth: "none",
        msOverflowStyle: "none",
      }}
      aria-label="Playback Spotlight & Queue Sidebar"
    >
      {/* 1. Now Playing Spotlight Card */}
      <div className="neu-card p-4 space-y-3.5 border border-slate-200/60 dark:border-slate-800">
        <div className="flex items-center justify-between">
          <span className="text-xs font-black uppercase tracking-wider text-[#64748B] dark:text-[#94A3B8] flex items-center gap-1.5">
            <Volume2 className="w-3.5 h-3.5 text-[#0084FF]" />
            Now Playing Spotlight
          </span>

          {currentTrack && (
            <span
              className={`neu-recessed px-2 py-0.5 rounded text-[9px] font-bold flex items-center gap-1 ${
                isFlash ? "text-[#F59E0B]" : "text-[#0084FF]"
              }`}
            >
              {isFlash ? <KonFlashIcon className="w-2.5 h-2.5" /> : <KonPrecisionIcon className="w-2.5 h-2.5" />}
              <span>{isFlash ? "Flash" : "Rei"}</span>
            </span>
          )}
        </div>

        {currentTrack ? (
          <div className="space-y-3">
            {/* Artwork Spotlight with Living Equalizer Aura */}
            <div className="relative aspect-video rounded-xl neu-recessed overflow-hidden flex items-center justify-center p-1 group shadow-sm">
              {currentTrack.thumbnail ? (
                <img
                  src={currentTrack.thumbnail}
                  alt={currentTrack.title}
                  className="w-full h-full object-cover rounded-lg transition-transform duration-300 group-hover:scale-104"
                  referrerPolicy="no-referrer"
                />
              ) : (
                <div className="w-full h-full flex items-center justify-center bg-slate-200/50 dark:bg-slate-800/50 rounded-lg">
                  <Music className="w-8 h-8 text-[#0084FF]" />
                </div>
              )}

              {/* Sleek playing indicator badge in corner, keeping artwork clear */}
              {isPlaying && !isLoadingAudio && (
                <div className="absolute bottom-2 right-2 bg-slate-900/85 backdrop-blur-md px-2 py-1 rounded-md flex items-center gap-1 pointer-events-none border border-slate-700/60 shadow-md">
                  <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-1"></span>
                  <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-2"></span>
                  <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-3"></span>
                  <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-4"></span>
                </div>
              )}

              {isLoadingAudio && (
                <div className="absolute inset-0 bg-black/50 flex items-center justify-center rounded-lg">
                  <Loader2 className="w-6 h-6 text-[#0084FF] animate-spin" />
                </div>
              )}
            </div>

            {/* Song Metadata */}
            <div className="space-y-1">
              <h3
                className="text-sm font-bold text-[#1E293B] dark:text-[#F8FAFC] truncate m-0 leading-tight"
                title={currentTrack.title}
              >
                {currentTrack.title}
              </h3>
              <p
                className="text-xs text-[#64748B] dark:text-[#94A3B8] font-medium truncate m-0"
                title={currentTrack.artist || currentTrack.uploader}
              >
                {currentTrack.artist || currentTrack.uploader || "Unknown Artist"}
              </p>
            </div>

            {/* Quick Transport & Actions Row */}
            <div className="flex items-center justify-between gap-2 pt-1 border-t border-slate-200/60 dark:border-slate-800/60">
              <div className="flex items-center gap-1.5">
                {/* Play / Pause Toggle */}
                <button
                  type="button"
                  onClick={onTogglePlay}
                  className="neu-accent p-2.5 rounded-lg text-white cursor-pointer neu-btn-elastic"
                  title={isPlaying ? "Pause" : "Play"}
                >
                  {isPlaying ? (
                    <Pause className="w-4 h-4 fill-current" />
                  ) : (
                    <Play className="w-4 h-4 fill-current ml-0.5" />
                  )}
                </button>

                {/* Save / Liked Toggle */}
                <button
                  type="button"
                  onClick={onToggleFavorite}
                  className={`neu-raised p-2 rounded-xl text-xs cursor-pointer neu-btn-tactile ${
                    isFavorite ? "neu-recessed text-[#10B981]" : "text-[#64748B] dark:text-[#94A3B8] hover:text-[#0084FF] dark:hover:text-white"
                  }`}
                  title={isFavorite ? "Saved to Liked Songs (Click to remove)" : "Save to Liked Songs"}
                >
                  {isFavorite ? (
                    <CheckCircle2 className="w-4 h-4 text-[#10B981]" />
                  ) : (
                    <PlusCircle className="w-4 h-4 text-[#64748B] dark:text-[#94A3B8]" />
                  )}
                </button>
              </div>

              {/* Direct Save-to-device (if already downloaded) or queue download */}
              {(() => {
                const completedRecord = findCompletedDownload(currentTrack, history, activeTasks);
                const saveUrl = resolveItemDownloadUrl(completedRecord);
                const saveName = getItemFilename(completedRecord);
                if (saveUrl) {
                  return (
                    <a
                      href={saveUrl}
                      download={saveName || true}
                      rel="noopener"
                      className="neu-accent px-3 py-1.5 rounded-xl text-xs font-bold text-white cursor-pointer neu-btn-tactile flex items-center gap-1.5 no-underline"
                      title="Save song to device"
                    >
                      <Download className="w-3.5 h-3.5 text-white" />
                      <span>Save</span>
                    </a>
                  );
                }
                if (onDirectDownload) {
                  return (
                    <button
                      type="button"
                      onClick={() => onDirectDownload(currentTrack, "audio")}
                      className="neu-raised px-3 py-1.5 rounded-xl text-xs font-bold text-[#0084FF] hover:text-white hover:bg-[#0084FF] cursor-pointer neu-btn-tactile flex items-center gap-1.5"
                      title="Download song as MP3"
                    >
                      <Download className="w-3.5 h-3.5" />
                      <span>Download</span>
                    </button>
                  );
                }
                return null;
              })()}
            </div>
          </div>
        ) : (
          <div className="neu-recessed p-5 rounded-xl text-center space-y-2">
            <Music className="w-6 h-6 text-[#94A3B8] mx-auto opacity-60" />
            <p className="text-xs font-medium text-[#64748B] dark:text-[#94A3B8] m-0">
              No track currently active.
            </p>
            <p className="text-[10px] text-[#94A3B8] m-0">
              Click Preview on any search result to listen before downloading.
            </p>
          </div>
        )}
      </div>

      {/* 2. LIVE SYNCHRONIZED LYRICS CARD (Easy to find, right under spotlight!) */}
      <div className="neu-card p-4 space-y-3 border border-slate-200/60 dark:border-slate-800 flex-1 flex flex-col min-h-[280px]">
        <div className="flex items-center justify-between">
          <span className="text-xs font-black uppercase tracking-wider text-[#0084FF] flex items-center gap-1.5">
            <Mic2 className="w-3.5 h-3.5 text-[#0084FF]" />
            Live Lyrics
            {isSynced && (
              <span className="w-1.5 h-1.5 rounded-full bg-[#10B981] animate-pulse ml-0.5" />
            )}
          </span>

          <div className="flex items-center gap-1.5">
            {/* Quick Timing Sync / Offset Control */}
            {isSynced && (
              <div className="flex items-center gap-1 neu-recessed px-1.5 py-0.5 rounded-lg border border-slate-700/60 text-[10px]">
                <button
                  type="button"
                  onClick={() => handleAdjustOffset(-1.0)}
                  className="px-1 py-0.2 rounded hover:text-[#0084FF] font-mono font-bold cursor-pointer transition-colors"
                  title="Shift lyrics 1.0s earlier"
                >
                  -1s
                </button>
                <button
                  type="button"
                  onClick={() => handleAdjustOffset(-0.5)}
                  className="px-1 py-0.2 rounded hover:text-[#0084FF] font-mono font-bold cursor-pointer transition-colors"
                  title="Shift lyrics 0.5s earlier"
                >
                  -0.5s
                </button>
                <span
                  className={`font-mono font-bold text-[10px] px-0.5 ${
                    syncOffset !== 0 ? "text-[#F59E0B]" : "text-slate-400"
                  }`}
                  title={`Timing offset: ${syncOffset > 0 ? `+${syncOffset.toFixed(1)}s` : `${syncOffset.toFixed(1)}s`}`}
                >
                  {syncOffset !== 0 ? `${syncOffset > 0 ? "+" : ""}${syncOffset.toFixed(1)}s` : "0s"}
                </span>
                <button
                  type="button"
                  onClick={() => handleAdjustOffset(+0.5)}
                  className="px-1 py-0.2 rounded hover:text-[#0084FF] font-mono font-bold cursor-pointer transition-colors"
                  title="Delay lyrics 0.5s later"
                >
                  +0.5s
                </button>
                <button
                  type="button"
                  onClick={() => handleAdjustOffset(+1.0)}
                  className="px-1 py-0.2 rounded hover:text-[#0084FF] font-mono font-bold cursor-pointer transition-colors"
                  title="Delay lyrics 1.0s later"
                >
                  +1s
                </button>
                <button
                  type="button"
                  onClick={handleSyncToNow}
                  className="px-1 py-0.2 rounded text-[#10B981] hover:bg-[#10B981]/15 font-bold cursor-pointer transition-colors flex items-center gap-0.5"
                  title="Sync active lyric to current audio playback time"
                >
                  <Target className="w-2.5 h-2.5" />
                  <span>Sync</span>
                </button>
                {syncOffset !== 0 && (
                  <button
                    type="button"
                    onClick={() => handleSetOffset(0)}
                    className="text-[9px] text-slate-400 hover:text-white px-0.5 underline cursor-pointer"
                    title="Reset offset to 0s"
                  >
                    0
                  </button>
                )}
              </div>
            )}

            {currentTrack && onOpenFullscreenLyrics && (
              <button
                type="button"
                onClick={onOpenFullscreenLyrics}
                className="neu-raised px-2 py-1 rounded-lg text-[10px] font-bold text-[#0084FF] hover:text-white hover:bg-[#0084FF] transition-all cursor-pointer flex items-center gap-1 neu-btn-tactile"
                title="Expand Lyrics to Full Screen"
              >
                <Maximize2 className="w-3 h-3" />
                <span>Full Screen</span>
              </button>
            )}
          </div>
        </div>

        {/* Lyrics Content Display - Stable fixed height flex-1 min-h-[220px] so the sidebar never shifts */}
        {isLoadingLyrics ? (
          <div className="neu-recessed p-4 rounded-xl text-center space-y-2 flex-1 min-h-[220px] flex flex-col items-center justify-center">
            <Loader2 className="w-4 h-4 text-[#0084FF] animate-spin mx-auto" />
            <p className="text-[11px] font-medium text-[#64748B] dark:text-[#94A3B8] m-0">
              Loading lyrics...
            </p>
          </div>
        ) : lyricsError ? (
          <div className="neu-recessed p-3.5 rounded-xl text-center flex-1 min-h-[220px] flex items-center justify-center">
            <p className="text-[11px] text-[#94A3B8] m-0">
              {lyricsError}
            </p>
          </div>
        ) : !currentTrack ? (
          <div className="neu-recessed p-3.5 rounded-xl text-center flex-1 min-h-[220px] flex items-center justify-center">
            <p className="text-[11px] text-[#94A3B8] m-0">
              Play a song to view live lyrics here.
            </p>
          </div>
        ) : isSynced ? (
          <div
            ref={lyricsContainerRef}
            className="relative neu-recessed p-2.5 rounded-xl flex-1 min-h-[220px] overflow-y-auto space-y-1 no-scrollbar neu-custom-scrollbar"
            style={{
              scrollbarWidth: "none",
              msOverflowStyle: "none",
            }}
          >
            {/* Instrumental Intro Indicator */}
            {lines.length > 0 && currentTime < (lines[0].time + syncOffset) && (
              <div className="flex items-center justify-between px-3 py-2 rounded-lg bg-[#0084FF]/10 border border-[#0084FF]/30 text-[#0084FF] text-xs font-semibold animate-pulse mb-2">
                <div className="flex items-center gap-1.5">
                  <Music className="w-3.5 h-3.5 shrink-0" />
                  <span>Instrumental Intro</span>
                </div>
                <span className="text-[10px] font-mono font-bold shrink-0">
                  Vocals in {Math.max(0, Math.ceil((lines[0].time + syncOffset) - currentTime))}s
                </span>
              </div>
            )}
            {lines.map((line, idx) => {
              const isActive = idx === activeLineIndex;
              return (
                <div
                  key={`${line.time}_${idx}`}
                  data-sidebar-lyric={idx}
                  onClick={() => handleLineClick(line.time)}
                  className={`text-xs rounded-lg px-2.5 py-1.5 transition-all duration-300 cursor-pointer ${
                    isActive
                      ? glassMode
                        ? "text-[#F59E0B] font-bold opacity-100 bg-[#D97706]/15 shadow-xs"
                        : "text-[#0084FF] font-bold opacity-100 bg-[#0084FF]/10 shadow-xs"
                      : "text-[#64748B] dark:text-[#94A3B8] hover:text-[#1E293B] dark:hover:text-[#F8FAFC] font-medium opacity-50 hover:opacity-90"
                  }`}
                  title={`Jump to ${formatDuration(line.time)}`}
                >
                  <p className="m-0 leading-snug truncate">
                    {line.text || "..."}
                  </p>
                </div>
              );
            })}
            {/* Spotify-style floating Sync pill */}
            {isSynced && isSidebarScrolledAway && (
              <div className="sticky bottom-1 left-1/2 -translate-x-1/2 z-20 flex justify-center pb-1 pointer-events-auto animate-in fade-in zoom-in-95 duration-150">
                <button
                  type="button"
                  onClick={ensureLineVisible}
                  className="px-3.5 py-1 rounded-full bg-white hover:bg-neutral-100 text-black font-extrabold text-xs shadow-[0_4px_20px_rgba(0,0,0,0.5)] hover:scale-105 active:scale-95 transition-all cursor-pointer flex items-center gap-1.5 border border-white"
                  title="Sync view to playing lyric"
                >
                  <svg viewBox="0 0 24 24" fill="currentColor" className="w-3.5 h-3.5 text-black shrink-0">
                    <rect x="2.5" y="8" width="2.5" height="8" rx="1.25" />
                    <rect x="7" y="5" width="2.5" height="14" rx="1.25" />
                    <rect x="11.5" y="2" width="2.5" height="20" rx="1.25" />
                    <rect x="16" y="5" width="2.5" height="14" rx="1.25" />
                    <rect x="20.5" y="8" width="2.5" height="8" rx="1.25" />
                  </svg>
                  <span className="tracking-tight text-black font-extrabold">Sync</span>
                </button>
              </div>
            )}
          </div>
        ) : lyricsData?.plain_lyrics ? (
          <div
            className="neu-recessed p-3 rounded-xl flex-1 min-h-[220px] overflow-y-auto no-scrollbar neu-custom-scrollbar"
            style={{
              scrollbarWidth: "none",
              msOverflowStyle: "none",
            }}
          >
            <span className="text-[9px] font-bold uppercase tracking-wider text-[#F59E0B] block mb-1">
              Unsynchronized
            </span>
            <p className="text-xs text-[#64748B] dark:text-[#94A3B8] whitespace-pre-line m-0 font-medium leading-relaxed">
              {lyricsData.plain_lyrics.slice(0, 400)}
              {lyricsData.plain_lyrics.length > 400 ? "..." : ""}
            </p>
          </div>
        ) : (
          <div className="neu-recessed p-3.5 rounded-xl text-center space-y-1 flex-1 min-h-[220px] flex flex-col items-center justify-center">
            <p className="text-[11px] text-[#94A3B8] m-0">
              No lyrics found for this song.
            </p>
          </div>
        )}
      </div>

      {/* 3. Listening Queue Quick Peek */}
      <div className="neu-card p-4 space-y-3 border border-slate-200/60 dark:border-slate-800">
        <div className="flex items-center justify-between">
          <span className="text-xs font-black uppercase tracking-wider text-[#64748B] dark:text-[#94A3B8] flex items-center gap-1.5">
            <ListMusic className="w-3.5 h-3.5 text-[#8B5CF6]" />
            Up Next Queue ({playbackQueue.length})
          </span>

          {playbackQueue.length > 0 && (
            <button
              type="button"
              onClick={onToggleQueue}
              className="text-[10px] text-[#8B5CF6] hover:underline font-bold cursor-pointer"
            >
              View All
            </button>
          )}
        </div>

        {upNextItems.length > 0 ? (
          <div className="space-y-1.5">
            {upNextItems.map((track, idx) => (
              <div
                key={track.id || `${track.url}_${idx}`}
                onClick={() => onPlayCandidate && onPlayCandidate(track)}
                className="p-2 rounded-xl neu-raised neu-card-hover flex items-center gap-2.5 cursor-pointer group transition-all"
                title={`Play next: ${track.title}`}
              >
                <div className="w-10 h-10 rounded-md neu-recessed overflow-hidden shrink-0 relative flex items-center justify-center">
                  {track.thumbnail ? (
                    <img
                      src={track.thumbnail}
                      alt={track.title}
                      className="w-full h-full object-cover"
                      referrerPolicy="no-referrer"
                    />
                  ) : (
                    <Music className="w-4 h-4 text-[#8B5CF6]" />
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <h4 className="text-xs font-bold text-[#1E293B] dark:text-[#F8FAFC] truncate m-0">
                    {track.clean_title || track.title}
                  </h4>
                  <p className="text-[10px] text-[#64748B] dark:text-[#94A3B8] truncate m-0">
                    {track.artist || track.uploader || "Track"}
                  </p>
                </div>
              </div>
            ))}
          </div>
        ) : (
          <div className="neu-recessed p-3.5 rounded-xl text-center">
            <p className="text-[11px] text-[#94A3B8] m-0">
              Queue is empty. Songs you preview will queue up here.
            </p>
          </div>
        )}
      </div>

      {/* 4. Active Downloads Stream Widget */}
      <div className="neu-card p-4 space-y-3 border border-slate-200/60 dark:border-slate-800">
        <div className="flex items-center justify-between">
          <span className="text-xs font-black uppercase tracking-wider text-[#64748B] dark:text-[#94A3B8] flex items-center gap-1.5">
            <Download className="w-3.5 h-3.5 text-[#10B981]" />
            Downloads Stream
          </span>
          {inProgressTasks.length > 0 && (
            <span className="px-1.5 py-0.2 rounded text-[10px] font-mono font-bold bg-[#10B981]/20 text-[#10B981] animate-pulse">
              {inProgressTasks.length} active
            </span>
          )}
        </div>

        {inProgressTasks.length > 0 ? (
          <div className="space-y-2">
            {inProgressTasks.slice(0, 3).map((task) => {
              const pct = Math.min(100, Math.max(0, Math.round(task.percentage || 0)));
              return (
                <div key={task.id} className="neu-recessed p-2.5 rounded-xl space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[11px] font-bold text-[#1E293B] dark:text-[#F8FAFC] truncate flex-1">
                      {task.title}
                    </span>
                    <span className="text-[10px] font-mono font-bold text-[#0084FF] shrink-0">
                      {pct}%
                    </span>
                  </div>

                  {/* Progress bar */}
                  <div className="w-full h-1.5 bg-slate-300 dark:bg-slate-700 rounded-full overflow-hidden">
                    <div
                      className="h-full bg-[#0084FF] transition-all duration-300 rounded-full"
                      style={{ width: `${pct}%` }}
                    />
                  </div>

                  <div className="flex items-center justify-between text-[9px] text-[#64748B] font-mono">
                    <span>{task.status}</span>
                    {task.speed > 0 && <span>{formatBytes(task.speed)}/s</span>}
                  </div>
                </div>
              );
            })}
            {/* Spotify-style floating Sync pill */}
            {isSynced && isSidebarScrolledAway && (
              <div className="sticky bottom-1 left-1/2 -translate-x-1/2 z-20 flex justify-center pb-1 pointer-events-auto animate-in fade-in zoom-in-95 duration-150">
                <button
                  type="button"
                  onClick={ensureLineVisible}
                  className="px-3.5 py-1 rounded-full bg-white hover:bg-neutral-100 text-black font-extrabold text-xs shadow-[0_4px_20px_rgba(0,0,0,0.5)] hover:scale-105 active:scale-95 transition-all cursor-pointer flex items-center gap-1.5 border border-white"
                  title="Sync view to playing lyric"
                >
                  <svg viewBox="0 0 24 24" fill="currentColor" className="w-3.5 h-3.5 text-black shrink-0">
                    <rect x="2.5" y="8" width="2.5" height="8" rx="1.25" />
                    <rect x="7" y="5" width="2.5" height="14" rx="1.25" />
                    <rect x="11.5" y="2" width="2.5" height="20" rx="1.25" />
                    <rect x="16" y="5" width="2.5" height="14" rx="1.25" />
                    <rect x="20.5" y="8" width="2.5" height="8" rx="1.25" />
                  </svg>
                  <span className="tracking-tight text-black font-extrabold">Sync</span>
                </button>
              </div>
            )}
          </div>
        ) : (
          <div className="neu-recessed p-3.5 rounded-xl text-center">
            <p className="text-[11px] text-[#94A3B8] m-0">
              No active downloads. 1-click download any song from search.
            </p>
          </div>
        )}
      </div>
    </aside>
  );
}
