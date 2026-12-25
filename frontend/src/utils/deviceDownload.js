import { getApiBase, getDownloadUrl } from "../api";

/**
 * Resolve the absolute or relative device download URL for a task/history/track item.
 * Prefers backend-provided `download_url`, falling back to `/api/downloads/<filename>`.
 */
export function resolveItemDownloadUrl(item) {
  if (!item) return "";

  const rawUrl = item.download_url;
  if (rawUrl && typeof rawUrl === "string") {
    if (rawUrl.startsWith("http://") || rawUrl.startsWith("https://")) {
      return rawUrl;
    }
    const base = getApiBase();
    if (rawUrl.startsWith("/api/")) {
      const root = base.replace(/\/api$/, "");
      return `${root}${rawUrl}`;
    }
    return `${base}${rawUrl.startsWith("/") ? "" : "/"}${rawUrl}`;
  }

  if (item.filename && typeof item.filename === "string") {
    return getDownloadUrl(item.filename);
  }

  return "";
}

/**
 * Best-effort filename extraction for the `download` attribute.
 */
export function getItemFilename(item) {
  if (!item) return undefined;
  if (item.filename && typeof item.filename === "string") {
    return item.filename;
  }
  if (item.file_path && typeof item.file_path === "string") {
    const parts = item.file_path.replace(/\\/g, "/").split("/");
    return parts[parts.length - 1] || undefined;
  }
  if (item.download_url && typeof item.download_url === "string") {
    try {
      const last = item.download_url.split("?")[0].split("/").pop();
      return last ? decodeURIComponent(last) : undefined;
    } catch {
      return undefined;
    }
  }
  return undefined;
}

/**
 * Find a completed download record matching a track/candidate in history or activeTasks.
 */
export function findCompletedDownload(item, history = [], activeTasks = []) {
  if (!item) return null;

  const matches = (record) => {
    if (!record || record.status !== "completed") return false;
    if (!record.download_url && !record.filename) return false;
    if (item.filename && record.filename && item.filename === record.filename) return true;
    if (item.url && record.url && item.url === record.url) return true;
    if (item.id && String(item.id).length >= 5) {
      if (record.id && record.id === item.id) return true;
      if (record.url && record.url.includes(item.id)) return true;
    }
    return false;
  };

  if (item.download_url || (item.is_local && item.filename)) {
    return item;
  }

  const fromTasks = activeTasks.find(matches);
  if (fromTasks) return fromTasks;

  const fromHistory = history.find(matches);
  if (fromHistory) return fromHistory;

  return null;
}

/**
 * Detect mobile phones / tablets (iOS Safari, iPadOS, Android Chrome, etc.).
 */
export function isMobileDevice() {
  if (typeof navigator === "undefined") return false;
  const ua = navigator.userAgent || "";
  if (/Android|iPhone|iPad|iPod|IEMobile|Opera Mini|Mobile/i.test(ua)) {
    return true;
  }
  // iPadOS 13+ reports Macintosh in UA with multi-touch points
  if (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1) {
    return true;
  }
  return false;
}

/**
 * Trigger a browser file download directly via anchor navigation (no Blob buffering
 * in JS memory so large videos won't crash mobile tabs).
 * Relies on the backend's MIME type and RFC 6266 Content-Disposition: attachment header.
 */
export function saveFileToDevice(downloadUrl, filename) {
  if (!downloadUrl || typeof document === "undefined") {
    return { triggered: false, url: downloadUrl || "" };
  }

  try {
    const link = document.createElement("a");
    link.href = downloadUrl;
    if (filename) {
      link.download = filename;
    } else {
      link.setAttribute("download", "");
    }
    link.rel = "noopener";
    link.style.display = "none";
    document.body.appendChild(link);
    link.click();
    // Delay cleanup slightly so iOS Safari / Android Chrome initiate navigation cleanly
    setTimeout(() => {
      try {
        document.body.removeChild(link);
      } catch (_) {}
    }, 100);
    return { triggered: true, url: downloadUrl };
  } catch (err) {
    console.warn("Could not auto-trigger device download:", err);
    return { triggered: false, url: downloadUrl };
  }
}
