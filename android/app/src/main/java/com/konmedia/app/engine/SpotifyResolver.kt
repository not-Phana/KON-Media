package com.konmedia.app.engine

import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.net.URLEncoder
import java.util.Locale
import kotlin.math.abs

data class SpotifyRef(
    val type: String, // "track", "album", "playlist"
    val id: String,
    val canonicalUrl: String
)

data class SpotifyTrack(
    val id: String,
    val title: String,
    val artist: String,
    val durationSec: Long,
    val thumbnailUrl: String?,
    val canonicalUrl: String
)

data class SpotifyCollection(
    val type: String,
    val id: String,
    val title: String,
    val artist: String,
    val thumbnailUrl: String?,
    val tracks: List<SpotifyTrack>
)

data class SpotifyMatchResult(
    val track: SpotifyTrack,
    val matchedUrl: String,
    val matchedId: String,
    val matchedTitle: String,
    val uploader: String,
    val durationSec: Long,
    val score: Int
)

object SpotifyResolver {
    private const val BROWSER_UA =
        "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"

    private val spotifyIdRegex = Regex("""^[A-Za-z0-9]{15,32}$""")
    private val spotifyUriRegex = Regex("""^spotify:(track|album|playlist):([A-Za-z0-9]{15,32})$""", RegexOption.IGNORE_CASE)
    private val spotifyUriFindRegex = Regex("""spotify:(track|album|playlist):([A-Za-z0-9]{15,32})""", RegexOption.IGNORE_CASE)
    private val localeRegex = Regex("""^intl-[a-z]{2}(?:-[a-z]{2})?$""", RegexOption.IGNORE_CASE)
    private val nextDataRegex = Regex(
        """<script[^>]+id="__NEXT_DATA__"[^>]*>(.*?)</script>""",
        setOf(RegexOption.DOT_MATCHES_ALL, RegexOption.IGNORE_CASE)
    )

    fun isSpotifyHostname(hostname: String?): Boolean {
        val h = hostname?.trim()?.trimEnd('.')?.lowercase(Locale.US) ?: return false
        return h == "spotify.com" || h == "spotify.link" ||
            h.endsWith(".spotify.com") || h.endsWith(".spotify.link")
    }

    fun normalizeSpotifyInput(raw: String): String {
        val trimmed = raw.trim()
        val match = spotifyUriRegex.matchEntire(trimmed)
        if (match != null) {
            val type = match.groupValues[1].lowercase(Locale.US)
            val id = match.groupValues[2]
            return "https://open.spotify.com/$type/$id"
        }
        return trimmed
    }

    fun extractSpotifyUriAsUrl(text: String): String? {
        val match = spotifyUriFindRegex.find(text) ?: return null
        val type = match.groupValues[1].lowercase(Locale.US)
        val id = match.groupValues[2]
        return "https://open.spotify.com/$type/$id"
    }

    fun isSpotifyUrl(raw: String): Boolean {
        val norm = normalizeSpotifyInput(raw)
        val host = runCatching { URI(norm).host }.getOrNull() ?: return false
        return isSpotifyHostname(host)
    }

    fun parseSpotifyRef(raw: String): SpotifyRef? {
        val norm = normalizeSpotifyInput(raw)
        val uri = runCatching { URI(norm) }.getOrNull() ?: return null
        if (!isSpotifyHostname(uri.host)) return null

        val parts = (uri.path ?: "").trim('/').split('/').map { it.trim() }.filter { it.isNotEmpty() }
        val clean = mutableListOf<String>()
        for (p in parts) {
            if (clean.isEmpty() && (localeRegex.matches(p) || p.equals("embed", ignoreCase = true))) {
                continue
            }
            clean.add(p)
        }
        if (clean.size >= 2) {
            val kind = clean[0].lowercase(Locale.US)
            val id = clean[1]
            if ((kind == "track" || kind == "album" || kind == "playlist") && spotifyIdRegex.matches(id)) {
                return SpotifyRef(
                    type = kind,
                    id = id,
                    canonicalUrl = "https://open.spotify.com/$kind/$id"
                )
            }
        }
        return null
    }

    fun isSpotifyTrackUrl(raw: String): Boolean = parseSpotifyRef(raw)?.type == "track"

    fun isSpotifyCollectionUrl(raw: String): Boolean {
        val t = parseSpotifyRef(raw)?.type
        return t == "album" || t == "playlist"
    }

    fun cleanSpace(s: String?): String =
        (s ?: "").replace('\u00a0', ' ').trim().replace(Regex("""\s+"""), " ")

    fun formatDisplayTitle(artist: String, title: String): String {
        val a = cleanSpace(artist)
        val t = cleanSpace(title)
        if (t.isEmpty()) return a
        if (a.isEmpty()) return t
        if (t.contains(a, ignoreCase = true)) return t
        return "$a - $t"
    }

    fun resolveSpotifyRef(raw: String): SpotifyRef {
        val norm = normalizeSpotifyInput(raw)
        parseSpotifyRef(norm)?.let { return it }

        var curUri = runCatching { URI(norm) }.getOrNull()
            ?: throw IllegalArgumentException("Invalid Spotify link")
        if (!isSpotifyHostname(curUri.host)) {
            throw IllegalArgumentException("Not a Spotify link")
        }

        // Follow redirects for spotify.link / share URLs staying strictly on Spotify hosts
        for (hop in 0 until 6) {
            val conn = (URL(curUri.toString()).openConnection() as HttpURLConnection).apply {
                instanceFollowRedirects = false
                connectTimeout = 8_000
                readTimeout = 8_000
                requestMethod = "GET"
                setRequestProperty("User-Agent", BROWSER_UA)
            }
            val code: Int
            val loc: String?
            try {
                code = conn.responseCode
                loc = conn.getHeaderField("Location")
            } finally {
                conn.disconnect()
            }
            if (code in 300..399 && !loc.isNullOrBlank()) {
                val next = runCatching { curUri.resolve(loc) }.getOrNull() ?: break
                parseSpotifyRef(next.toString())?.let { return it }
                if (!isSpotifyHostname(next.host)) break
                curUri = next
                continue
            }
            break
        }
        throw IllegalArgumentException("Could not recognize this Spotify link (try a track, album, or playlist)")
    }

    private fun fetchOEmbed(canonicalUrl: String): Pair<String, String?> {
        return runCatching {
            val enc = URLEncoder.encode(canonicalUrl, "UTF-8")
            val conn = (URL("https://open.spotify.com/oembed?url=$enc").openConnection() as HttpURLConnection).apply {
                connectTimeout = 5_000
                readTimeout = 5_000
                setRequestProperty("User-Agent", BROWSER_UA)
            }
            val body = try {
                if (conn.responseCode !in 200..299) return@runCatching "" to null
                conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
            } finally {
                conn.disconnect()
            }
            val obj = JSONObject(body)
            val title = cleanSpace(obj.optString("title"))
            val thumb = obj.optString("thumbnail_url").trim().ifEmpty { null }
            title to thumb
        }.getOrDefault("" to null)
    }

    internal fun extractEntityFromHtml(html: String): JSONObject {
        val m = nextDataRegex.find(html)
            ?: throw IllegalStateException("Spotify metadata missing")
        val root = JSONObject(m.groupValues[1])
        val entity = root
            .optJSONObject("props")
            ?.optJSONObject("pageProps")
            ?.optJSONObject("state")
            ?.optJSONObject("data")
            ?.optJSONObject("entity")
            ?: throw IllegalStateException("Spotify entity empty")
        if (entity.length() == 0) {
            throw IllegalStateException("Spotify entity empty")
        }
        return entity
    }

    private fun fetchEntity(ref: SpotifyRef): JSONObject {
        val embedUrl = "https://open.spotify.com/embed/${ref.type}/${ref.id}"
        val conn = (URL(embedUrl).openConnection() as HttpURLConnection).apply {
            connectTimeout = 8_000
            readTimeout = 10_000
            setRequestProperty("User-Agent", BROWSER_UA)
            setRequestProperty("Accept-Language", "en-US,en;q=0.9")
        }
        val html = try {
            val code = conn.responseCode
            if (code !in 200..299) {
                throw IllegalStateException("Spotify returned HTTP $code")
            }
            conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
        } finally {
            conn.disconnect()
        }
        return extractEntityFromHtml(html)
    }

    fun fetchTrack(rawUrl: String): SpotifyTrack {
        val ref = resolveSpotifyRef(rawUrl)
        if (ref.type != "track") {
            throw IllegalArgumentException("This Spotify link is an album or playlist")
        }
        val (oeTitle, oeThumb) = fetchOEmbed(ref.canonicalUrl)
        val ent = runCatching { fetchEntity(ref) }.getOrNull()
        if (ent == null) {
            if (oeTitle.isEmpty()) {
                throw IllegalStateException("Could not load Spotify track info")
            }
            return SpotifyTrack(
                id = ref.id,
                title = oeTitle,
                artist = "",
                durationSec = 0L,
                thumbnailUrl = oeThumb,
                canonicalUrl = ref.canonicalUrl
            )
        }
        val rawTitle = ent.optString("title").ifBlank { ent.optString("name") }
        val title = cleanSpace(rawTitle).ifEmpty { oeTitle }
        if (title.isEmpty()) {
            throw IllegalStateException("Could not read Spotify track title")
        }
        val artistsArr = ent.optJSONArray("artists")
        val names = mutableListOf<String>()
        if (artistsArr != null) {
            for (i in 0 until artistsArr.length()) {
                val n = cleanSpace(artistsArr.optJSONObject(i)?.optString("name"))
                if (n.isNotEmpty()) names.add(n)
            }
        }
        val artist = if (names.isNotEmpty()) names.joinToString(", ") else cleanSpace(ent.optString("subtitle"))
        val durMs = ent.optLong("duration", 0L)
        return SpotifyTrack(
            id = ref.id,
            title = title,
            artist = artist,
            durationSec = if (durMs > 0L) durMs / 1000L else 0L,
            thumbnailUrl = oeThumb,
            canonicalUrl = ref.canonicalUrl
        )
    }

    fun fetchCollection(rawUrl: String): SpotifyCollection {
        val ref = resolveSpotifyRef(rawUrl)
        if (ref.type != "album" && ref.type != "playlist") {
            throw IllegalArgumentException("Not a Spotify album or playlist")
        }
        val (oeTitle, oeThumb) = fetchOEmbed(ref.canonicalUrl)
        val ent = fetchEntity(ref)
        val colTitle = cleanSpace(ent.optString("title").ifBlank { ent.optString("name") }).ifEmpty { oeTitle }
        val colArtist = cleanSpace(ent.optString("subtitle"))
        val list = ent.optJSONArray("trackList")
        val tracks = mutableListOf<SpotifyTrack>()
        if (list != null) {
            for (i in 0 until list.length()) {
                val item = list.optJSONObject(i) ?: continue
                val tTitle = cleanSpace(item.optString("title"))
                if (tTitle.isEmpty()) continue
                var tArtist = cleanSpace(item.optString("subtitle"))
                if (tArtist.isEmpty() && ref.type == "album") {
                    tArtist = colArtist
                }
                val uri = item.optString("uri")
                val parts = uri.split(':')
                val tId = if (parts.size == 3 && parts[1].equals("track", ignoreCase = true)) parts[2] else ""
                val canon = if (spotifyIdRegex.matches(tId)) "https://open.spotify.com/track/$tId" else ""
                if (canon.isEmpty()) continue
                val durMs = item.optLong("duration", 0L)
                tracks.add(
                    SpotifyTrack(
                        id = tId,
                        title = tTitle,
                        artist = tArtist,
                        durationSec = if (durMs > 0L) durMs / 1000L else 0L,
                        thumbnailUrl = oeThumb,
                        canonicalUrl = canon
                    )
                )
                if (tracks.size >= 100) break
            }
        }
        if (tracks.isEmpty()) {
            throw IllegalStateException("No tracks found in this Spotify ${ref.type}")
        }
        return SpotifyCollection(
            type = ref.type,
            id = ref.id,
            title = colTitle.ifEmpty { "Spotify ${ref.type.replaceFirstChar { it.uppercase() }}" },
            artist = colArtist,
            thumbnailUrl = oeThumb,
            tracks = tracks
        )
    }

    private fun tokens(s: String): List<String> =
        s.lowercase(Locale.US)
            .split(Regex("""[^a-z0-9]+"""))
            .filter { it.length > 1 }

    internal fun scoreCandidate(cand: SearchResult, track: SpotifyTrack): Int {
        val candTitle = cand.title.lowercase(Locale.US)
        val candUp = cand.uploader.lowercase(Locale.US)
        val spTitle = track.title.lowercase(Locale.US)
        val spArtist = track.artist.lowercase(Locale.US)

        var score = 0
        val titleToks = tokens(spTitle)
        if (titleToks.isNotEmpty()) {
            val matched = titleToks.count { candTitle.contains(it) }
            score += (matched * 45) / titleToks.size
        }

        val primaryArtist = spArtist.substringBefore(',').trim()
        if (primaryArtist.isNotEmpty()) {
            if (candTitle.contains(primaryArtist)) score += 20
            if (candUp.contains(primaryArtist)) score += 25
        }

        if (candUp.contains(" - topic")) score += 22
        if (candUp.contains("vevo")) score += 18
        if (candTitle.contains("official audio")) {
            score += 18
        } else if (candTitle.contains("audio") || candTitle.contains("lyrics")) {
            score += 8
        }
        if (candTitle.contains("official video") || candTitle.contains("official music video")) {
            score += 5
        }

        if (track.durationSec > 0L && cand.durationSec > 0L) {
            val diff = abs(cand.durationSec - track.durationSec)
            score += when {
                diff <= 5L -> 35
                diff <= 15L -> 22
                diff <= 30L -> 10
                diff > 90L -> -35
                diff > 60L -> -20
                else -> 0
            }
        }

        val penalties = listOf(
            "cover" to 45,
            "karaoke" to 55,
            "instrumental" to 40,
            "nightcore" to 50,
            "slowed" to 45,
            "reverb" to 35,
            "sped up" to 45,
            "8d" to 40,
            "remix" to 35,
            "live" to 25,
            "reaction" to 55,
            "tutorial" to 55,
            "piano" to 30,
            "acoustic" to 25,
            "1 hour" to 60,
            "10 hours" to 60,
            "loop" to 45,
            "shorts" to 40
        )
        for ((word, pen) in penalties) {
            if (candTitle.contains(word) && !spTitle.contains(word)) {
                score -= pen
            }
        }
        return score
    }

    suspend fun matchTrack(
        rawUrl: String,
        hintTitle: String,
        searchFn: suspend (query: String, limit: Int) -> List<SearchResult>
    ): SpotifyMatchResult {
        val fetched = runCatching {
            val ref = resolveSpotifyRef(rawUrl)
            if (ref.type == "track") fetchTrack(ref.canonicalUrl) else null
        }.getOrNull()

        val track = fetched ?: run {
            val hint = cleanSpace(hintTitle)
            if (hint.isEmpty() || hint.startsWith("http", ignoreCase = true) || hint.startsWith("spotify:", ignoreCase = true)) {
                throw IllegalStateException("Could not load Spotify track details")
            }
            SpotifyTrack(
                id = "",
                title = hint,
                artist = "",
                durationSec = 0L,
                thumbnailUrl = null,
                canonicalUrl = normalizeSpotifyInput(rawUrl)
            )
        }

        var query = track.title
        if (track.artist.isNotEmpty()) {
            val primaryArtist = track.artist.substringBefore(',').trim()
            if (!track.title.contains(primaryArtist, ignoreCase = true)) {
                query = "$primaryArtist ${track.title}"
            }
        }

        var candidates = runCatching { searchFn("$query official audio", 8) }.getOrDefault(emptyList())
        if (candidates.isEmpty()) {
            candidates = runCatching { searchFn(query, 8) }.getOrDefault(emptyList())
        }
        if (candidates.isEmpty()) {
            throw IllegalStateException("No matching audio stream found for this Spotify song")
        }

        var best = candidates[0]
        var bestScore = scoreCandidate(best, track)
        for (i in 1 until candidates.size) {
            val sc = scoreCandidate(candidates[i], track)
            if (sc > bestScore) {
                best = candidates[i]
                bestScore = sc
            }
        }

        return SpotifyMatchResult(
            track = track,
            matchedUrl = best.url,
            matchedId = best.id,
            matchedTitle = best.title,
            uploader = best.uploader,
            durationSec = best.durationSec,
            score = bestScore
        )
    }
}
