"""Shared yt-dlp configuration and error-formatting helpers for KON Media."""

import importlib.util
import os
import shutil
from pathlib import Path
from typing import Any, Dict


def apply_youtube_opts(ydl_opts: Dict[str, Any]) -> Dict[str, Any]:
    """Apply shared runtime options for yt-dlp without hardcoding YouTube player clients.

    - Enables Node.js JS runtime when available so yt-dlp can solve YouTube challenges.
    - Enables `remote_components: ["ejs:github"]` fallback when `yt-dlp-ejs` is not installed.
    - Applies sensible socket/retry defaults for resilient real-world downloads.
    - Leaves `player_client` unset by default so yt-dlp uses its maintained default clients.
    - Allows optional operator overrides via `KON_YT_PLAYER_CLIENTS`, `KON_YT_COOKIES_FILE`,
      and `KON_YT_PROXY` env vars.
    """
    if shutil.which("node"):
        ydl_opts.setdefault("js_runtimes", {"node": {}})
        if importlib.util.find_spec("yt_dlp_ejs") is None:
            ydl_opts.setdefault("remote_components", ["ejs:github"])

    ydl_opts.setdefault("socket_timeout", 30)
    ydl_opts.setdefault("retries", 5)
    ydl_opts.setdefault("fragment_retries", 5)
    ydl_opts.setdefault("file_access_retries", 5)
    ydl_opts.setdefault("extractor_retries", 3)

    raw_clients = os.environ.get("KON_YT_PLAYER_CLIENTS", "").strip()
    if raw_clients:
        clients = [c.strip() for c in raw_clients.split(",") if c.strip()]
        if clients:
            ydl_opts.setdefault("extractor_args", {}).setdefault("youtube", {})[
                "player_client"
            ] = clients

    cookies_path = os.environ.get("KON_YT_COOKIES_FILE", "").strip()
    if cookies_path and Path(cookies_path).is_file():
        ydl_opts.setdefault("cookiefile", cookies_path)

    proxy_url = os.environ.get("KON_YT_PROXY", "").strip()
    if proxy_url:
        ydl_opts.setdefault("proxy", proxy_url)

    return ydl_opts


def format_ytdlp_error(err: Exception | str, prefix: str = "") -> str:
    """Convert raw yt-dlp errors into clean, user-friendly messages.

    Maps bot-verification / PO-token prompts, private/age-restricted videos,
    403 blocks, and geo/availability errors without leaking raw bot-check wording.
    """
    clean_err = str(err).strip()
    if "ERROR:" in clean_err:
        clean_err = clean_err.split("ERROR:", 1)[1].strip()

    lower = clean_err.lower()

    if any(
        marker in lower
        for marker in ("age-restricted", "confirm your age", "age restricted")
    ):
        return "This video is age-restricted and cannot be accessed without an account."

    if any(
        marker in lower
        for marker in (
            "sign in to confirm",
            "not a bot",
            "bot verification",
            "po token",
        )
    ):
        return (
            "YouTube temporarily blocked this request on the server. "
            "Please try again shortly or try a different source."
        )

    if "http error 403" in lower or "403: forbidden" in lower:
        return (
            "The video host blocked this download (HTTP 403). "
            "On cloud servers YouTube often blocks direct video downloads — try running locally or use another source."
        )

    if "the downloaded file is empty" in lower:
        return (
            "The video stream returned empty data (often caused by host blocking or expired stream links). "
            "Please try again or choose another format/source."
        )

    if "private video" in lower:
        return "Video is set to private."

    if any(
        marker in lower
        for marker in (
            "this video is not available",
            "video unavailable",
            "not available in your country",
        )
    ):
        return "Video is restricted or unavailable in your region."

    if prefix:
        return f"{prefix}{clean_err}"
    return clean_err
