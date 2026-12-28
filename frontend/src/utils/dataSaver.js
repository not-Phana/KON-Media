/**
 * Mobile Data Saver utility for KON Media web app.
 * Automatically detects cellular / Save-Data / mobile devices and scales down
 * stream bitrates, video resolution, download quality, thumbnails, and API traffic.
 */
import { isMobileDevice } from "./deviceDownload";

export const DATA_SAVER_STORAGE_KEY = "kon_data_saver";

export function detectNetworkSavingSignal() {
  if (typeof navigator === "undefined") {
    return { suggested: false, reason: "" };
  }
  const conn = navigator.connection || navigator.mozConnection || navigator.webkitConnection;
  if (conn) {
    if (conn.saveData === true) {
      return { suggested: true, reason: "Browser Save-Data on" };
    }
    if (conn.type === "cellular") {
      return { suggested: true, reason: "Cellular connection" };
    }
    if (["slow-2g", "2g", "3g"].includes(conn.effectiveType)) {
      return { suggested: true, reason: `Slow network (${conn.effectiveType})` };
    }
  }
  if (isMobileDevice()) {
    return { suggested: true, reason: "Mobile phone default" };
  }
  return { suggested: false, reason: "" };
}

export function loadInitialDataSaver() {
  try {
    const saved = localStorage.getItem(DATA_SAVER_STORAGE_KEY);
    if (saved === "true") return true;
    if (saved === "false") return false;
  } catch (_) {}
  return detectNetworkSavingSignal().suggested;
}

export function hasManualDataSaverPreference() {
  try {
    const saved = localStorage.getItem(DATA_SAVER_STORAGE_KEY);
    return saved === "true" || saved === "false";
  } catch {
    return false;
  }
}

export function getDataSaverPresets(enabled) {
  if (enabled) {
    return {
      audioFormatId:
        "worstaudio[abr>=48][ext=m4a]/bestaudio[abr<=64][ext=m4a]/bestaudio[abr<=70]/bestaudio/best",
      audioBitrate: "96k",
      audioLabel: "MP3 96k · Data Saver",
      videoFormatId:
        "best[height<=480][ext=mp4]/best[height<=360]/bestvideo[height<=480][ext=mp4]+bestaudio[abr<=96]/best[height<=480]/best",
      videoLabel: "MP4 480p · Data Saver",
      searchLimit: 10,
      suggestLimit: 4,
      suggestDebounceMs: 380,
    };
  }
  return {
    audioFormatId: "bestaudio/best",
    audioBitrate: "320k",
    audioLabel: "MP3",
    videoFormatId: "bestvideo+bestaudio/best",
    videoLabel: "MP4",
    searchLimit: 20,
    suggestLimit: 6,
    suggestDebounceMs: 120,
  };
}

/**
 * Downscale thumbnail URLs when Data Saver is enabled to cut image bandwidth by ~70-85%.
 */
export function optimizeThumbnailUrl(url, dataSaverEnabled) {
  if (!url || typeof url !== "string" || !dataSaverEnabled) {
    return url;
  }
  try {
    // YouTube video thumbnails: switch maxres/sd/hq/hq720 -> mqdefault (~10-15 KB)
    if (/^https?:\/\/i\d*\.ytimg\.com\/vi(?:_webp)?\//i.test(url)) {
      return url.replace(
        /\/(maxresdefault|sddefault|hqdefault|hq720|0)\.(jpg|webp)(\?.*)?$/i,
        "/mqdefault.jpg"
      );
    }
    // YouTube/Google channel avatars: cap size at 88px
    if (/^https?:\/\/(?:yt3\.ggpht\.com|lh\d+\.googleusercontent\.com)\//i.test(url)) {
      return url.replace(/=s(800|512|400|240|176|160)(?=-|$)/i, "=s88");
    }
    // SoundCloud artwork: switch t500x500 / t300x300 / original -> large (100x100)
    if (/sndcdn\.com/i.test(url)) {
      return url.replace(/-(t500x500|t300x300|original|crop)\./i, "-large.");
    }
  } catch (_) {}
  return url;
}
