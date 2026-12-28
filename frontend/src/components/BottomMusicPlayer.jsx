import React, { useState, useEffect, useRef, useCallback } from "react";
import {
  Play,
  Pause,
  SkipBack,
  SkipForward,
  Volume2,
  Volume1,
  VolumeX,
  Shuffle,
  Repeat,
  Repeat1,
  Download,
  Loader2,
  AlertCircle,
  CheckCircle2,
  FolderOpen,
  X,
  Music,
  PlusCircle,
  ListMusic,
  Mic2,
} from "lucide-react";
import { KonFlashIcon, KonPrecisionIcon } from "./KonIcons";
import { getAudioStreamUrl, isCloudBackend } from "../api";
import {
  resolveItemDownloadUrl,
  getItemFilename,
  isMobileDevice,
} from "../utils/deviceDownload";
import { optimizeThumbnailUrl } from "../utils/dataSaver";

/**
 * Format seconds to MM:SS or HH:MM:SS
 */
function formatTime(seconds) {
  if (!seconds || isNaN(seconds) || seconds < 0) return "0:00";
  const s = Math.floor(seconds);
  const hrs = Math.floor(s / 3600);
  const mins = Math.floor((s % 3600) / 60);
  const secs = s % 60;
  const padSecs = secs < 10 ? `0${secs}` : `${secs}`;

  if (hrs > 0) {
    const padMins = mins < 10 ? `0${mins}` : `${mins}`;
    return `${hrs}:${padMins}:${padSecs}`;
  }
  return `${mins}:${padSecs}`;
}

/**
 * Persistent Bottom Music Player component (VLC-inspired controls).
 * Remains visible and continues playing across searches, query changes, and navigation.
 */
export default function BottomMusicPlayer({
  currentTrack,
  isPlaying,
  isLoading,
  error: externalError,
  playbackQueue = [],
  queueIndex = -1,
  onPlay,
  onPause,
  onTogglePlay,
  onNext,
  onPrevious,
  onClose,
  onDirectDownload,
  onOpenFile,
  activeTasks = [],
  history = [],
  onToggleQueue,
  isQueueOpen = false,
  onToggleFavorite,
  isFavorite = false,
  onTrackListen,
  onToggleLyrics,
  isLyricsOpen = false,
  dataSaver = false,
}) {
  const audioRef = useRef(null);
  const listenedTriggeredRef = useRef(false);
  const [currentTime, setCurrentTime] = useState(() => {
    try {
      const saved = parseFloat(localStorage.getItem("kon_player_current_time") || "0");
      return saved > 0 ? saved : 0;
    } catch {
      return 0;
    }
  });
  const initialSeekTimeRef = useRef(currentTime);
  const isInitialMountRef = useRef(true);
  const isPlayingRef = useRef(isPlaying);
  useEffect(() => {
    isPlayingRef.current = isPlaying;
  }, [isPlaying]);
  const [duration, setDuration] = useState(0);
  const [bufferedPercent, setBufferedPercent] = useState(0);
  const [isBuffering, setIsBuffering] = useState(false);
  const [playerError, setPlayerError] = useState(null);
  const [hoverTime, setHoverTime] = useState(null);
  const [hoverPosition, setHoverPosition] = useState(0);

  const [volume, setVolume] = useState(() => {
    try {
      const v = localStorage.getItem("kon_player_volume");
      return v !== null ? parseFloat(v) : 0.85;
    } catch {
      return 0.85;
    }
  });
  const [isMuted, setIsMuted] = useState(() => {
    try {
      return localStorage.getItem("kon_player_muted") === "true";
    } catch {
      return false;
    }
  });
  const [prevVolume, setPrevVolume] = useState(0.85);
  const [isShuffle, setIsShuffle] = useState(() => {
    try {
      return localStorage.getItem("kon_player_shuffle") === "true";
    } catch {
      return false;
    }
  });
  const [repeatMode, setRepeatMode] = useState(() => {
    try {
      return localStorage.getItem("kon_player_repeat") || "none";
    } catch {
      return "none";
    }
  });

  useEffect(() => {
    try {
      localStorage.setItem("kon_player_muted", String(isMuted));
    } catch (_) {}
  }, [isMuted]);

  useEffect(() => {
    try {
      localStorage.setItem("kon_player_shuffle", String(isShuffle));
    } catch (_) {}
  }, [isShuffle]);

  useEffect(() => {
    try {
      localStorage.setItem("kon_player_repeat", repeatMode);
    } catch (_) {}
  }, [repeatMode]);
  const [isSeeking, setIsSeeking] = useState(false);

  // Sync volume with audio element
  useEffect(() => {
    if (audioRef.current) {
      audioRef.current.volume = isMuted ? 0 : volume;
    }
  }, [volume, isMuted]);

  // Listen for external seek events (e.g. clicking a lyric line)
  useEffect(() => {
    const handleAudioSeek = (e) => {
      const targetTime = e.detail?.time;
      if (typeof targetTime === "number" && audioRef.current) {
        audioRef.current.currentTime = Math.max(0, targetTime);
        setCurrentTime(targetTime);
      }
    };
    window.addEventListener("kon_audio_seek", handleAudioSeek);
    return () => window.removeEventListener("kon_audio_seek", handleAudioSeek);
  }, []);

  // Save instantaneous playback position and state before page reloads
  useEffect(() => {
    const handleBeforeUnload = () => {
      if (audioRef.current) {
        try {
          localStorage.setItem("kon_player_current_time", String(audioRef.current.currentTime || 0));
          localStorage.setItem("kon_player_is_playing", String(!audioRef.current.paused));
        } catch (_) {}
      }
    };
    window.addEventListener("beforeunload", handleBeforeUnload);
    return () => window.removeEventListener("beforeunload", handleBeforeUnload);
  }, []);

  const rawStreamUrl = currentTrack?.stream_url || currentTrack?.direct_url;
  const audioSrc = rawStreamUrl ? getAudioStreamUrl(rawStreamUrl) : "";

  // When track or source changes, reload audio source cleanly
  useEffect(() => {
    const el = audioRef.current;
    if (!el) return;

    setPlayerError(null);
    setBufferedPercent(0);
    listenedTriggeredRef.current = false;

    // On fresh track change (not initial mount/refresh), start from 0
    if (!isInitialMountRef.current) {
      setCurrentTime(0);
      try {
        localStorage.setItem("kon_player_current_time", "0");
      } catch (_) {}
    }

    if (audioSrc) {
      el.src = audioSrc;
      el.load();

      if (isPlayingRef.current && (!isInitialMountRef.current || initialSeekTimeRef.current <= 0)) {
        setIsBuffering(true);
        const playPromise = el.play();
        if (playPromise !== undefined) {
          playPromise
            .then(() => {
              setIsBuffering(false);
            })
            .catch((err) => {
              setIsBuffering(false);
              if (err.name === "NotAllowedError") {
                // Browser autoplay security held it back before user gesture
                const startOnGesture = () => {
                  el.play().catch(() => {});
                  window.removeEventListener("pointerdown", startOnGesture);
                  window.removeEventListener("keydown", startOnGesture);
                };
                window.addEventListener("pointerdown", startOnGesture, { once: true });
                window.addEventListener("keydown", startOnGesture, { once: true });
              } else if (err.name !== "AbortError") {
                console.warn("Audio play failed:", err);
              }
            });
        }
      }
    } else {
      el.pause();
      el.removeAttribute("src");
    }
  }, [audioSrc]);

  // Synchronize play/pause state
  useEffect(() => {
    const el = audioRef.current;
    if (!el || !audioSrc) return;

    if (isPlaying) {
      if (el.paused) {
        const p = el.play();
        if (p !== undefined) {
          p.catch((err) => {
            if (err.name !== "AbortError") {
              console.warn("Playback error on state sync:", err);
            }
          });
        }
      }
    } else {
      if (!el.paused) {
        el.pause();
      }
    }
  }, [isPlaying, audioSrc]);

  // Audio element event listeners
  const handleTimeUpdate = useCallback(() => {
    if (isSeeking || !audioRef.current) return;
    const cur = audioRef.current.currentTime || 0;
    setCurrentTime(cur);

    // Persist instantaneous timestamp so reloads continue seamlessly
    try {
      localStorage.setItem("kon_player_current_time", String(cur));
    } catch (_) {}

    // Emit live audio time update for lyrics synchronization
    window.dispatchEvent(
      new CustomEvent("kon_audio_timeupdate", {
        detail: { currentTime: cur, duration: duration || audioRef.current.duration || 0 }
      })
    );
    if (!listenedTriggeredRef.current && (cur >= 30 || (duration > 0 && cur >= duration * 0.5))) {
      listenedTriggeredRef.current = true;
      if (onTrackListen && currentTrack) {
        onTrackListen(currentTrack, cur, false);
      }
    }

    const el = audioRef.current;
    if (el.buffered.length > 0 && el.duration > 0) {
      const end = el.buffered.end(el.buffered.length - 1);
      setBufferedPercent(Math.min(100, (end / el.duration) * 100));
    }
  }, [isSeeking, duration, onTrackListen, currentTrack]);

  const handleLoadedMetadata = useCallback(() => {
    if (!audioRef.current) return;
    const dur = audioRef.current.duration;
    if (dur && !isNaN(dur) && dur > 0) {
      setDuration(dur);
    } else if (currentTrack?.duration) {
      setDuration(currentTrack.duration);
    }

    // Seamless seek to saved position on page reload
    if (isInitialMountRef.current && initialSeekTimeRef.current > 0) {
      const targetTime = Math.min(
        initialSeekTimeRef.current,
        dur > 0 ? dur - 0.5 : initialSeekTimeRef.current
      );
      audioRef.current.currentTime = targetTime;
      setCurrentTime(targetTime);
      initialSeekTimeRef.current = 0;
      isInitialMountRef.current = false;
      if (isPlaying) {
        audioRef.current.play().catch((err) => {
          if (err.name === "NotAllowedError") {
            const startOnGesture = () => {
              audioRef.current?.play().catch(() => {});
              window.removeEventListener("pointerdown", startOnGesture);
              window.removeEventListener("keydown", startOnGesture);
            };
            window.addEventListener("pointerdown", startOnGesture, { once: true });
            window.addEventListener("keydown", startOnGesture, { once: true });
          }
        });
      }
    }
    setIsBuffering(false);
  }, [currentTrack, isPlaying]);

  const handleCanPlay = useCallback(() => {
    setIsBuffering(false);
    if (isPlaying && audioRef.current?.paused) {
      audioRef.current.play().catch(() => {});
    }
  }, [isPlaying]);

  const handleWaiting = useCallback(() => {
    setIsBuffering(true);
  }, []);

  const handlePlaying = useCallback(() => {
    setIsBuffering(false);
    setPlayerError(null);
    if (!isPlaying && onPlay) {
      onPlay();
    }
  }, [isPlaying, onPlay]);

  const handlePause = useCallback(() => {
    if (isPlaying && onPause) {
      onPause();
    }
  }, [isPlaying, onPause]);

  const handleError = useCallback((e) => {
    setIsBuffering(false);
    const mediaErr = audioRef.current?.error;
    let msg = "Cannot play audio preview";
    if (mediaErr) {
      if (mediaErr.code === 4) {
        msg = "Audio format not supported by browser";
      } else if (mediaErr.code === 2) {
        msg = "Network interruption during playback";
        // Automatic seamless resume on network blip
        const cur = audioRef.current?.currentTime || 0;
        if (audioRef.current && audioSrc && cur > 0) {
          setTimeout(() => {
            if (audioRef.current && isPlaying) {
              audioRef.current.src = audioSrc;
              audioRef.current.currentTime = cur;
              audioRef.current.play().catch(() => {});
            }
          }, 800);
          return;
        }
      }
    }
    setPlayerError(msg);
    console.warn("Audio element error:", mediaErr || e);
  }, [audioSrc, isPlaying]);

  const handleEnded = useCallback(() => {
    const cur = audioRef.current?.currentTime || 0;
    const dur = duration || currentTrack?.duration || 0;

    // Detect premature stream drop (e.g. socket closure or CDN timeout before track finished)
    if (dur > 10 && cur > 0 && cur < dur - 3) {
      console.warn(`Audio stream disconnected prematurely at ${cur.toFixed(1)}s / ${dur.toFixed(1)}s. Auto-reconnecting...`);
      if (audioRef.current && audioSrc) {
        const resumePos = cur;
        setIsBuffering(true);
        audioRef.current.src = audioSrc;
        audioRef.current.currentTime = resumePos;
        audioRef.current
          .play()
          .then(() => {
            setIsBuffering(false);
            setPlayerError(null);
          })
          .catch(() => setIsBuffering(false));
      }
      return;
    }

    if (onTrackListen && currentTrack) {
      onTrackListen(currentTrack, audioRef.current?.currentTime || duration, true);
    }
    if (repeatMode === "one") {
      if (audioRef.current) {
        audioRef.current.currentTime = 0;
        audioRef.current.play().catch(() => {});
      }
    } else if (onNext) {
      onNext({ shuffle: isShuffle, repeat: repeatMode });
    } else if (onPause) {
      onPause();
    }
  }, [repeatMode, onNext, isShuffle, onPause, onTrackListen, currentTrack, duration, audioSrc]);

  // Transport toggle with direct element play for instant gesture recognition
  const handleTransportToggle = () => {
    const el = audioRef.current;
    if (!el) {
      if (onTogglePlay) onTogglePlay();
      return;
    }

    if (el.paused) {
      el.play()
        .then(() => {
          if (onPlay) onPlay();
        })
        .catch((err) => {
          console.warn("Direct play error:", err);
          if (onTogglePlay) onTogglePlay();
        });
    } else {
      el.pause();
      if (onPause) onPause();
    }
  };

  // Seek bar interaction
  const handleSeekChange = (e) => {
    const val = parseFloat(e.target.value);
    setCurrentTime(val);
  };

  const handleSeekMouseDown = () => {
    setIsSeeking(true);
  };

  const handleSeekMouseUp = (e) => {
    const val = parseFloat(e.target.value);
    setIsSeeking(false);
    if (audioRef.current) {
      audioRef.current.currentTime = val;
      setCurrentTime(val);
    }
  };

  const handleSeekMouseMove = (e) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const x = Math.max(0, Math.min(e.clientX - rect.left, rect.width));
    const pct = x / rect.width;
    const dur = duration || currentTrack?.duration || 0;
    setHoverPosition(x);
    setHoverTime(pct * dur);
  };

  const handleSeekMouseLeave = () => {
    setHoverTime(null);
  };

  // Volume interaction
  const handleVolumeChange = (e) => {
    const val = parseFloat(e.target.value);
    setVolume(val);
    if (val > 0 && isMuted) {
      setIsMuted(false);
    }
    try {
      localStorage.setItem("kon_player_volume", String(val));
    } catch (_) {}
  };

  const toggleMute = () => {
    if (isMuted) {
      setIsMuted(false);
      setVolume(prevVolume || 0.85);
    } else {
      setPrevVolume(volume);
      setIsMuted(true);
    }
  };

  const cycleRepeatMode = () => {
    if (repeatMode === "none") setRepeatMode("all");
    else if (repeatMode === "all") setRepeatMode("one");
    else setRepeatMode("none");
  };

  // Check download status of currently playing track
  const getTrackDownloadStatus = () => {
    if (!currentTrack) return { status: "idle" };

    const activeTask = activeTasks.find(
      (t) =>
        t.url === currentTrack.url ||
        (currentTrack.id && t.url?.includes(currentTrack.id)) ||
        t.id === currentTrack.id
    );
    if (activeTask) {
      return {
        status: activeTask.status,
        percent: Math.min(100, Math.max(0, Math.round(activeTask.percentage || 0))),
        filePath: activeTask.file_path,
        downloadUrl: resolveItemDownloadUrl(activeTask),
        filename: getItemFilename(activeTask),
      };
    }

    const historyItem = history.find(
      (h) =>
        (h.url === currentTrack.url ||
          (currentTrack.id && h.url?.includes(currentTrack.id)) ||
          h.id === currentTrack.id) &&
        h.status === "completed"
    );
    if (historyItem || currentTrack.is_local) {
      const source = historyItem || currentTrack;
      return {
        status: "completed",
        percent: 100,
        filePath: source?.file_path,
        downloadUrl: resolveItemDownloadUrl(source),
        filename: getItemFilename(source),
      };
    }

    return { status: "idle" };
  };

  if (!currentTrack) return null;

  const downloadStatus = getTrackDownloadStatus();
  const effectiveDuration = duration || currentTrack.duration || 0;
  const progressPercent =
    effectiveDuration > 0 ? Math.min(100, (currentTime / effectiveDuration) * 100) : 0;
  const isFlash =
    currentTrack.engine_mode === "flash" || currentTrack.model?.toLowerCase().includes("flash");
  const displayError = externalError || playerError;
  const showSpinner = isLoading || isBuffering;

  return (
    <div
      className="fixed bottom-0 left-0 right-0 z-40 bg-white/95 dark:bg-[#0F172A]/95 backdrop-blur-md border-t border-slate-200/80 dark:border-slate-800 shadow-[0_-8px_25px_rgba(0,0,0,0.12)] transition-all neu-player-dock pb-[env(safe-area-inset-bottom)]"
      role="region"
      aria-label="Persistent Audio Player"
    >
      {/* Native Audio Element - Always mounted for robust media session control */}
      <audio
        ref={audioRef}
        preload={dataSaver ? "metadata" : "auto"}
        onTimeUpdate={handleTimeUpdate}
        onLoadedMetadata={handleLoadedMetadata}
        onCanPlay={handleCanPlay}
        onWaiting={handleWaiting}
        onPlaying={handlePlaying}
        onPause={handlePause}
        onError={handleError}
        onEnded={handleEnded}
      />

      {/* Scrubber Progress Bar on top edge of the player with Hover Time Tooltip & taller mobile touch area */}
      <div
        className="relative w-full h-2.5 sm:h-1.5 hover:h-2.5 transition-all duration-200 bg-slate-200/80 dark:bg-slate-800 cursor-pointer group select-none"
        onMouseMove={handleSeekMouseMove}
        onMouseLeave={handleSeekMouseLeave}
      >
        {/* Hover Time Tooltip */}
        {hoverTime !== null && effectiveDuration > 0 && (
          <div
            className="absolute -top-7 neu-recessed px-1.5 py-0.5 rounded text-[10px] font-mono font-bold text-[#1E293B] dark:text-[#E2E8F0] shadow-md pointer-events-none transform -translate-x-1/2 z-20 border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 neu-tooltip-pop"
            style={{ left: `${hoverPosition}px` }}
          >
            {formatTime(hoverTime)}
          </div>
        )}

        {/* Buffered Bar */}
        <div
          className="absolute inset-y-0 left-0 bg-slate-300 dark:bg-slate-700/60 transition-all duration-300"
          style={{ width: `${bufferedPercent}%` }}
        />
        {/* Playback Progress Fill */}
        <div
          className="absolute inset-y-0 left-0 bg-[#0084FF] transition-all duration-75 group-hover:shadow-[0_0_10px_rgba(0,132,255,0.7)]"
          style={{ width: `${progressPercent}%` }}
        />
        {/* Interactive Range Input overlay (expanded vertical hit target for touch) */}
        <input
          type="range"
          min={0}
          max={effectiveDuration || 100}
          step={0.5}
          value={currentTime}
          onChange={handleSeekChange}
          onMouseDown={handleSeekMouseDown}
          onMouseUp={handleSeekMouseUp}
          onTouchStart={handleSeekMouseDown}
          onTouchEnd={handleSeekMouseUp}
          className="absolute -top-2.5 -bottom-2.5 left-0 right-0 w-full opacity-0 cursor-pointer z-10"
          aria-label="Seek track position"
        />
      </div>

      <div className="max-w-7xl mx-auto px-3 sm:px-4 py-2 sm:py-2.5 flex flex-wrap md:flex-nowrap items-center justify-between gap-2 sm:gap-4">
        {/* LEFT SECTION: Track Artwork, Metadata, & Favorite Toggle */}
        <div className="flex items-center gap-2.5 sm:gap-3 min-w-0 flex-1 md:flex-initial md:max-w-[340px] lg:max-w-[380px]">
          {/* Thumbnail */}
          <div className={`w-12 h-12 rounded-xl neu-recessed p-0.5 shrink-0 overflow-hidden flex items-center justify-center relative shadow-sm transition-all duration-300 ${
            isPlaying ? "neu-playing-halo ring-2 ring-[#0084FF]/60" : ""
          }`}>
            {currentTrack.thumbnail ? (
              <img
                src={optimizeThumbnailUrl(currentTrack.thumbnail, dataSaver)}
                alt={currentTrack.title}
                loading="lazy"
                decoding="async"
                className="w-full h-full object-cover rounded-lg"
                referrerPolicy="no-referrer"
                onError={(e) => {
                  e.currentTarget.style.display = "none";
                  const fallback = e.currentTarget.parentElement?.querySelector(".player-fallback");
                  if (fallback) fallback.classList.remove("hidden");
                }}
              />
            ) : null}
            <div
              className={`player-fallback w-full h-full flex items-center justify-center ${
                currentTrack.thumbnail ? "hidden" : ""
              }`}
            >
              <Music className="w-5 h-5 text-[#0084FF]" />
            </div>

            {/* Live Playing Soundwave Equalizer Indicator with Staggered Dancing Bars */}
            {isPlaying && !showSpinner && (
              <div className="absolute inset-0 bg-black/45 flex items-center justify-center gap-0.75 pointer-events-none rounded-lg">
                <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-1"></span>
                <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-2"></span>
                <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-3"></span>
                <span className="w-1 bg-[#0084FF] rounded-full equalizer-bar-4"></span>
              </div>
            )}
          </div>

          {/* Title, Artist, & Engine Tag */}
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <h4
                className="text-xs sm:text-sm font-bold text-[#1E293B] dark:text-[#E2E8F0] truncate m-0"
                title={currentTrack.title}
              >
                {currentTrack.title || "Loading Preview..."}
              </h4>

              {/* Engine Badge */}
              <span
                className={`neu-recessed px-1.5 py-0.5 rounded text-[9px] font-bold shrink-0 hidden sm:inline-flex items-center gap-1 ${
                  isFlash ? "text-[#F59E0B]" : "text-[#0084FF]"
                }`}
                title={isFlash ? "Ranked by Rei Flash (Speed)" : "Ranked by Rei (Precision)"}
              >
                {isFlash ? (
                  <KonFlashIcon className="w-2.5 h-2.5" />
                ) : (
                  <KonPrecisionIcon className="w-2.5 h-2.5" />
                )}
                <span>{isFlash ? "Flash" : "Rei"}</span>
              </span>
            </div>

            <p
              className="text-[11px] text-[#64748B] dark:text-[#94A3B8] truncate m-0 mt-0.5 font-medium"
              title={currentTrack.artist || currentTrack.uploader}
            >
              {currentTrack.artist || currentTrack.uploader || "Preview Audio"}
              {currentTrack.is_local && (
                <span className="ml-1.5 text-[10px] text-[#10B981] font-semibold">
                  (Local File)
                </span>
              )}
            </p>
          </div>

          {/* Spotify-Style Save / Liked Button */}
          {onToggleFavorite && (
            <button
              type="button"
              onClick={() => onToggleFavorite(currentTrack)}
              className={`p-1.5 rounded-lg cursor-pointer transition-all duration-200 shrink-0 ${
                isFavorite
                  ? "text-[#10B981] neu-recessed shadow-sm"
                  : "text-[#94A3B8] hover:text-white"
              }`}
              title={isFavorite ? "Saved to Liked Songs (Click to remove)" : "Save to Liked Songs"}
            >
              {isFavorite ? (
                <CheckCircle2 className="w-4 h-4 text-[#10B981]" />
              ) : (
                <PlusCircle className="w-4 h-4 text-[#94A3B8] hover:text-white" />
              )}
            </button>
          )}
        </div>

        {/* CENTER SECTION: VLC Transport Controls & Scrubber Timestamps */}
        <div className="order-3 md:order-2 flex flex-col items-center gap-1 sm:gap-1.5 w-full md:w-auto md:flex-1 md:max-w-xl px-1 md:px-2">
          {/* Controls Row */}
          <div className="flex items-center gap-2.5 sm:gap-5">
            {/* Shuffle */}
            <button
              type="button"
              onClick={() => setIsShuffle((prev) => !prev)}
              className={`p-1.5 rounded-lg text-xs cursor-pointer transition-colors ${
                isShuffle
                  ? "text-[#0084FF] neu-recessed"
                  : "text-[#64748B] hover:text-[#1E293B] dark:hover:text-[#E2E8F0]"
              }`}
              title={isShuffle ? "Shuffle on" : "Shuffle off"}
            >
              <Shuffle className="w-3.5 h-3.5" />
            </button>

            {/* Previous */}
            <button
              type="button"
              onClick={() => onPrevious && onPrevious({ shuffle: isShuffle })}
              disabled={!playbackQueue.length || queueIndex <= 0}
              className={`neu-raised p-2 rounded-xl text-[#334155] dark:text-[#CBD5E1] transition-all ${
                !playbackQueue.length || queueIndex <= 0
                  ? "opacity-40 cursor-not-allowed"
                  : "hover:text-[#0084FF] active:scale-95 cursor-pointer"
              }`}
              title="Previous song"
            >
              <SkipBack className="w-4 h-4" />
            </button>

            {/* Main Play / Pause / Loading Button */}
            <button
              type="button"
              onClick={handleTransportToggle}
              className="neu-accent neu-btn-elastic w-10 h-10 sm:w-11 sm:h-11 rounded-2xl flex items-center justify-center text-white cursor-pointer shadow-[0_4px_14px_rgba(0,132,255,0.35)]"
              title={isPlaying ? "Pause" : "Play"}
            >
              {showSpinner ? (
                <Loader2 className="w-5 h-5 animate-spin" />
              ) : isPlaying ? (
                <Pause className="w-5 h-5 fill-current" />
              ) : (
                <Play className="w-5 h-5 fill-current ml-0.5" />
              )}
            </button>

            {/* Next */}
            <button
              type="button"
              onClick={() => onNext && onNext({ shuffle: isShuffle, repeat: repeatMode })}
              disabled={!playbackQueue.length || queueIndex >= playbackQueue.length - 1}
              className={`neu-raised p-2 rounded-xl text-[#334155] dark:text-[#CBD5E1] transition-all ${
                !playbackQueue.length || queueIndex >= playbackQueue.length - 1
                  ? "opacity-40 cursor-not-allowed"
                  : "hover:text-[#0084FF] active:scale-95 cursor-pointer"
              }`}
              title="Next song"
            >
              <SkipForward className="w-4 h-4" />
            </button>

            {/* Repeat Mode */}
            <button
              type="button"
              onClick={cycleRepeatMode}
              className={`p-1.5 rounded-lg text-xs cursor-pointer transition-colors ${
                repeatMode !== "none"
                  ? "text-[#0084FF] neu-recessed"
                  : "text-[#64748B] hover:text-[#1E293B] dark:hover:text-[#E2E8F0]"
              }`}
              title={`Repeat: ${repeatMode}`}
            >
              {repeatMode === "one" ? (
                <Repeat1 className="w-3.5 h-3.5" />
              ) : (
                <Repeat className="w-3.5 h-3.5" />
              )}
            </button>
          </div>

          {/* Time Displays */}
          <div className="flex items-center justify-between w-full text-[11px] font-mono font-semibold text-[#64748B] dark:text-[#94A3B8] px-1">
            <span>{formatTime(currentTime)}</span>
            {displayError ? (
              <span className="text-[#EF4444] text-[10px] font-sans font-semibold inline-flex items-center gap-1 truncate max-w-[65%]">
                <AlertCircle className="w-3 h-3 shrink-0" />
                <span className="truncate">{displayError}</span>
              </span>
            ) : showSpinner ? (
              <span className="text-[#0084FF] text-[10px] font-sans font-semibold inline-flex items-center gap-1 animate-pulse">
                <Loader2 className="w-3 h-3 animate-spin" />
                <span>Buffering audio...</span>
              </span>
            ) : null}
            <span>{formatTime(effectiveDuration)}</span>
          </div>
        </div>

        {/* RIGHT SECTION: Volume Slider, Queue Toggle, Direct Save/Download & Dismiss */}
        <div className="order-2 md:order-3 flex items-center gap-1.5 sm:gap-2.5 shrink-0">
          {/* Volume Control */}
          <div className="hidden md:flex items-center gap-2">
            <button
              type="button"
              onClick={toggleMute}
              className="text-[#64748B] hover:text-[#0084FF] p-1.5 cursor-pointer rounded-lg transition-colors"
              title={isMuted ? "Unmute" : "Mute"}
            >
              {isMuted || volume === 0 ? (
                <VolumeX className="w-4 h-4 text-[#EF4444]" />
              ) : volume < 0.5 ? (
                <Volume1 className="w-4 h-4" />
              ) : (
                <Volume2 className="w-4 h-4" />
              )}
            </button>
            <input
              type="range"
              min={0}
              max={1}
              step={0.01}
              value={isMuted ? 0 : volume}
              onChange={handleVolumeChange}
              className="w-16 sm:w-20 h-1.5 accent-[#0084FF] cursor-pointer rounded-lg bg-slate-200 dark:bg-slate-700"
              aria-label="Volume slider"
            />
          </div>

          {/* Dedicated Lyrics Button */}
          {onToggleLyrics && (
            <button
              type="button"
              onClick={onToggleLyrics}
              className={`p-2 rounded-xl text-xs font-bold transition-all cursor-pointer flex items-center gap-1.5 ${
                isLyricsOpen
                  ? "neu-recessed text-[#0084FF] border border-[#0084FF]/30 bg-[#0084FF]/10 shadow-xs"
                  : "neu-raised text-[#64748B] hover:text-[#0084FF]"
              }`}
              title="Lyrics Theater (L)"
            >
              <Mic2 className="w-4 h-4" />
              <span className="hidden sm:inline font-bold">Lyrics</span>
            </button>
          )}

          {/* Listening Queue Button */}
          {onToggleQueue && (
            <button
              type="button"
              onClick={onToggleQueue}
              className={`p-2 rounded-xl text-xs font-bold transition-all cursor-pointer flex items-center gap-1.5 ${
                isQueueOpen
                  ? "neu-recessed text-[#0084FF] border border-[#0084FF]/30 bg-[#0084FF]/10"
                  : "neu-raised text-[#64748B] hover:text-[#0084FF]"
              }`}
              title="Open listening queue"
            >
              <ListMusic className="w-4 h-4" />
              <span className="neu-recessed px-1.5 py-0.2 rounded text-[10px] font-mono hidden sm:inline">
                {playbackQueue.length}
              </span>
            </button>
          )}

          {/* Direct Save-to-device or Download Song Action from Bottom Player */}
          {downloadStatus.status === "completed" ? (
            <div className="flex items-center gap-1.5">
              {downloadStatus.downloadUrl ? (
                <a
                  href={downloadStatus.downloadUrl}
                  download={downloadStatus.filename || true}
                  rel="noopener"
                  className="neu-accent px-2.5 sm:px-3 py-1.5 flex items-center gap-1.5 text-xs font-bold text-white rounded-xl transition-all cursor-pointer no-underline"
                  title="Save song to device / phone"
                >
                  <Download className="w-3.5 h-3.5 text-white" />
                  <span className="hidden sm:inline">Save</span>
                </a>
              ) : (
                <span className="neu-recessed px-2.5 sm:px-3 py-1.5 flex items-center gap-1.5 text-xs font-bold text-[#10B981] rounded-xl border border-[#10B981]/30">
                  <CheckCircle2 className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">Saved</span>
                </span>
              )}
              {downloadStatus.filePath && onOpenFile && !isCloudBackend() && !isMobileDevice() && (
                <button
                  type="button"
                  onClick={() => onOpenFile(downloadStatus.filePath)}
                  className="neu-raised hidden lg:inline-flex p-1.5 text-[#10B981] hover:bg-[#10B981]/10 rounded-xl transition-all cursor-pointer"
                  title="Open folder in Windows File Explorer"
                >
                  <FolderOpen className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          ) : downloadStatus.status === "downloading" ? (
            <div className="neu-recessed px-2.5 sm:px-3 py-1.5 flex items-center gap-1.5 text-xs font-bold text-[#0084FF] rounded-xl border border-[#0084FF]/30 animate-pulse">
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
              <span>{downloadStatus.percent}%</span>
            </div>
          ) : (
            <button
              type="button"
              onClick={() => onDirectDownload && onDirectDownload(currentTrack, "audio")}
              className="neu-raised px-2.5 sm:px-3 py-1.5 flex items-center gap-1.5 text-xs font-semibold text-[#0084FF] hover:text-white hover:bg-[#0084FF] rounded-xl transition-all cursor-pointer shadow-sm active:scale-95"
              title="Download this song as MP3"
            >
              <Download className="w-3.5 h-3.5" />
              <span className="hidden sm:inline">Download</span>
            </button>
          )}

          {/* Close Player */}
          <button
            type="button"
            onClick={onClose}
            className="neu-raised p-1.5 text-[#64748B] hover:text-[#EF4444] rounded-xl cursor-pointer transition-colors"
            title="Close audio player"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>
    </div>
  );
}
