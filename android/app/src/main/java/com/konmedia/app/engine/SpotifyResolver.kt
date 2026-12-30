package com.konmedia.app.engine

import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.net.URLEncoder
import java.text.Normalizer
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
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

data class SpotifyCandidate(
    val url: String,
    val id: String,
    val title: String,
    val uploader: String,
    val durationSec: Long,
    val officialArtist: Boolean,
    val score: Int
)

data class SpotifyMatchResult(
    val track: SpotifyTrack,
    val matchedUrl: String,
    val matchedId: String,
    val matchedTitle: String,
    val uploader: String,
    val durationSec: Long,
    val score: Int,
    val candidates: List<SpotifyCandidate> = emptyList()
)

object SpotifyResolver {
    private const val BROWSER_UA =
        "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
    private const val MATCH_CACHE_TTL_MS = 10L * 60L * 1000L

    private val matchCache = ConcurrentHashMap<String, Pair<Long, SpotifyMatchResult>>()

    private val spotifyIdRegex = Regex("""^[A-Za-z0-9]{15,32}$""")
    private val spotifyUriRegex = Regex("""^spotify:(track|album|playlist):([A-Za-z0-9]{15,32})$""", RegexOption.IGNORE_CASE)
    private val spotifyUriFindRegex = Regex("""spotify:(track|album|playlist):([A-Za-z0-9]{15,32})""", RegexOption.IGNORE_CASE)
    private val spotifyOpenLinkInBodyRegex = Regex(
        """https?://open\.spotify\.com/(?:intl-[a-z]{2}(?:-[a-z]{2})?/)?(?:embed/)?(track|album|playlist)/([A-Za-z0-9]{15,32})""",
        RegexOption.IGNORE_CASE
    )
    private val metaRefreshRegex = Regex(
        """<meta[^>]+http-equiv=["']refresh["'][^>]+content=["'][^"']*url=([^"';\s>]+)""",
        setOf(RegexOption.IGNORE_CASE, RegexOption.DOT_MATCHES_ALL)
    )
    private val ogMetaRegex = Regex(
        """<meta[^>]+(?:property|name)=["']([^"']+)["'][^>]+content=["']([^"']*)["']""",
        setOf(RegexOption.IGNORE_CASE, RegexOption.DOT_MATCHES_ALL)
    )
    private val ogMetaRevRegex = Regex(
        """<meta[^>]+content=["']([^"']*)["'][^>]+(?:property|name)=["']([^"']+)["']""",
        setOf(RegexOption.IGNORE_CASE, RegexOption.DOT_MATCHES_ALL)
    )
    private val htmlTitleRegex = Regex(
        """<title[^>]*>(.*?)</title>""",
        setOf(RegexOption.IGNORE_CASE, RegexOption.DOT_MATCHES_ALL)
    )
    private val localeRegex = Regex("""^intl-[a-z]{2}(?:-[a-z]{2})?$""", RegexOption.IGNORE_CASE)
    private val nextDataRegex = Regex(
        """<script[^>]+id="__NEXT_DATA__"[^>]*>(.*?)</script>""",
        setOf(RegexOption.DOT_MATCHES_ALL, RegexOption.IGNORE_CASE)
    )
    private val featClauseRegex = Regex("""\s*[\(\[](?:feat\.?|ft\.?|featuring|with)\s+[^\)\]]+[\)\]]""", RegexOption.IGNORE_CASE)
    private val remasterSuffixRegex = Regex(
        """\s*[-–—]\s*(?:\d{4}\s+)?(?:remaster(?:ed)?(?:\s+\d{4})?|radio\s+edit|single\s+version|album\s+version|explicit|clean|bonus\s+track|original\s+mix).*$""",
        RegexOption.IGNORE_CASE
    )

    fun isSpotifyHostname(hostname: String?): Boolean {
        val h = hostname?.trim()?.trimEnd('.')?.lowercase(Locale.US) ?: return false
        return h == "spotify.com" || h == "spotify.link" || h == "spotify.app.link" ||
            h.endsWith(".spotify.com") || h.endsWith(".spotify.link") || h.endsWith(".spotify.app.link")
    }

    fun normalizeSpotifyInput(raw: String): String {
        val trimmed = raw.trim()
        val match = spotifyUriRegex.matchEntire(trimmed)
        if (match != null) {
            val type = match.groupValues[1].lowercase(Locale.US)
            val id = match.groupValues[2]
            return "https://open.spotify.com/$type/$id"
        }
        return extractSpotifyUriAsUrl(trimmed) ?: trimmed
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
        (s ?: "").replace('\u00a0', ' ').replace("\u200b", "").trim().replace(Regex("""\s+"""), " ")

    /**
     * Lowercase and fold Latin combining diacritics (ROSÉ -> rose) while preserving
     * non-Latin scripts and their combining vowel marks (Khmer, Thai, Japanese, Korean, etc.).
     */
    internal fun foldText(s: String?): String {
        val cleaned = cleanSpace(s).lowercase(Locale.US)
        if (cleaned.isEmpty()) return ""
        val nfd = Normalizer.normalize(cleaned, Normalizer.Form.NFD)
        val sb = StringBuilder(nfd.length)
        for (ch in nfd) {
            val type = Character.getType(ch)
            if (type == Character.NON_SPACING_MARK.toInt() && ch.code < 0x0370) {
                continue
            }
            sb.append(ch)
        }
        return Normalizer.normalize(sb.toString(), Normalizer.Form.NFC)
    }

    internal fun cleanQueryTitle(title: String): String {
        var t = cleanSpace(title)
        t = featClauseRegex.replace(t, " ")
        t = remasterSuffixRegex.replace(t, "")
        t = cleanSpace(t)
        return t.ifEmpty { cleanSpace(title) }
    }

    fun formatDisplayTitle(artist: String, title: String): String {
        val a = cleanSpace(artist)
        val t = cleanSpace(title)
        if (t.isEmpty()) return a
        if (a.isEmpty()) return t
        if (foldText(t).contains(foldText(a))) return t
        return "$a - $t"
    }

    private fun decodeHtmlEntities(raw: String): String =
        raw.replace("&amp;", "&")
            .replace("&lt;", "<")
            .replace("&gt;", ">")
            .replace("&quot;", "\"")
            .replace("&#39;", "'")
            .replace("&#x27;", "'")
            .replace("&apos;", "'")

    private fun parseMetaTags(html: String): Map<String, String> {
        val map = LinkedHashMap<String, String>()
        for (m in ogMetaRegex.findAll(html)) {
            val k = m.groupValues[1].trim().lowercase(Locale.US)
            val v = cleanSpace(decodeHtmlEntities(m.groupValues[2]))
            if (k.isNotEmpty() && v.isNotEmpty() && !map.containsKey(k)) {
                map[k] = v
            }
        }
        for (m in ogMetaRevRegex.findAll(html)) {
            val k = m.groupValues[2].trim().lowercase(Locale.US)
            val v = cleanSpace(decodeHtmlEntities(m.groupValues[1]))
            if (k.isNotEmpty() && v.isNotEmpty() && !map.containsKey(k)) {
                map[k] = v
            }
        }
        return map
    }

    internal fun extractRefFromHtml(html: String): SpotifyRef? {
        spotifyOpenLinkInBodyRegex.find(html)?.let { m ->
            val kind = m.groupValues[1].lowercase(Locale.US)
            val id = m.groupValues[2]
            return SpotifyRef(kind, id, "https://open.spotify.com/$kind/$id")
        }
        metaRefreshRegex.find(html)?.let { m ->
            parseSpotifyRef(decodeHtmlEntities(m.groupValues[1]))?.let { return it }
        }
        for (value in parseMetaTags(html).values) {
            parseSpotifyRef(value)?.let { return it }
        }
        return null
    }

    fun resolveSpotifyRef(raw: String): SpotifyRef {
        val norm = normalizeSpotifyInput(raw)
        parseSpotifyRef(norm)?.let { return it }

        var curUri = runCatching { URI(norm) }.getOrNull()
            ?: throw IllegalArgumentException("Invalid Spotify link")
        if (!isSpotifyHostname(curUri.host)) {
            throw IllegalArgumentException("Not a Spotify link")
        }

        // Follow HTTP 3xx and HTML landing-page redirects strictly on Spotify hosts
        for (hop in 0 until 6) {
            val conn = (URL(curUri.toString()).openConnection() as HttpURLConnection).apply {
                instanceFollowRedirects = false
                connectTimeout = 8_000
                readTimeout = 8_000
                requestMethod = "GET"
                setRequestProperty("User-Agent", BROWSER_UA)
                setRequestProperty("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
            }
            val code: Int
            val loc: String?
            var body = ""
            try {
                code = conn.responseCode
                loc = conn.getHeaderField("Location")
                if (code in 200..299) {
                    body = runCatching {
                        conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText().take(512_000) }
                    }.getOrDefault("")
                }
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
            if (body.isNotEmpty()) {
                extractRefFromHtml(body)?.let { return it }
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

    private fun fetchOpenGraph(ref: SpotifyRef): SpotifyTrack? {
        return runCatching {
            val conn = (URL(ref.canonicalUrl).openConnection() as HttpURLConnection).apply {
                connectTimeout = 6_000
                readTimeout = 8_000
                setRequestProperty("User-Agent", BROWSER_UA)
                setRequestProperty("Accept-Language", "en-US,en;q=0.9")
            }
            val html = try {
                if (conn.responseCode !in 200..299) return@runCatching null
                conn.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText().take(1_000_000) }
            } finally {
                conn.disconnect()
            }
            val meta = parseMetaTags(html)
            var title = meta["og:title"].orEmpty()
            if (title.isEmpty()) {
                val rawT = htmlTitleRegex.find(html)?.groupValues?.getOrNull(1).orEmpty()
                title = cleanSpace(decodeHtmlEntities(rawT))
                    .removeSuffix("| Spotify")
                    .substringBefore(" - song and lyrics by ")
                    .substringBefore(" - song by ")
                    .trim()
            }
            if (title.isEmpty() || title.equals("Spotify", ignoreCase = true)) return@runCatching null

            var artist = meta["music:musician_description"].orEmpty()
            if (artist.isEmpty()) {
                var desc = meta["og:description"].orEmpty()
                if (desc.startsWith("listen to ", ignoreCase = true) && ". " in desc) {
                    desc = desc.substringAfter(". ")
                }
                val parts = desc.split('·')
                if (parts.size >= 2) {
                    artist = cleanSpace(parts[0])
                }
            }
            val durSec = meta["music:duration"]?.toLongOrNull()?.coerceAtLeast(0L) ?: 0L
            val thumb = meta["og:image"]?.takeIf { it.isNotBlank() }
            SpotifyTrack(
                id = ref.id,
                title = title,
                artist = artist,
                durationSec = durSec,
                thumbnailUrl = thumb,
                canonicalUrl = ref.canonicalUrl
            )
        }.getOrNull()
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
            val og = fetchOpenGraph(ref)
            if (og != null && og.title.isNotEmpty()) {
                return og.copy(thumbnailUrl = og.thumbnailUrl ?: oeThumb)
            }
            if (oeTitle.isNotEmpty()) {
                return SpotifyTrack(
                    id = ref.id,
                    title = oeTitle,
                    artist = "",
                    durationSec = 0L,
                    thumbnailUrl = oeThumb,
                    canonicalUrl = ref.canonicalUrl
                )
            }
            throw IllegalStateException("Could not load Spotify track info")
        }
        val rawTitle = ent.optString("title").ifBlank { ent.optString("name") }
        var title = cleanSpace(rawTitle).ifEmpty { oeTitle }
        val artistsArr = ent.optJSONArray("artists")
        val names = mutableListOf<String>()
        if (artistsArr != null) {
            for (i in 0 until artistsArr.length()) {
                val n = cleanSpace(artistsArr.optJSONObject(i)?.optString("name"))
                if (n.isNotEmpty()) names.add(n)
            }
        }
        var artist = if (names.isNotEmpty()) names.joinToString(", ") else cleanSpace(ent.optString("subtitle"))
        val durMs = ent.optLong("duration", 0L)
        var durSec = if (durMs > 0L) durMs / 1000L else 0L
        var thumb = oeThumb
        if (title.isEmpty() || artist.isEmpty() || durSec == 0L) {
            val og = fetchOpenGraph(ref)
            if (og != null) {
                if (title.isEmpty()) title = og.title
                if (artist.isEmpty()) artist = og.artist
                if (durSec == 0L) durSec = og.durationSec
                if (thumb == null) thumb = og.thumbnailUrl
            }
        }
        if (title.isEmpty()) {
            throw IllegalStateException("Could not read Spotify track title")
        }
        return SpotifyTrack(
            id = ref.id,
            title = title,
            artist = artist,
            durationSec = durSec,
            thumbnailUrl = thumb,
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

    private fun tokens(s: String): List<String> {
        val folded = foldText(s)
        val out = mutableListOf<String>()
        val cur = StringBuilder()
        fun flush() {
            if (cur.isEmpty()) return
            val tok = cur.toString()
            if (tok.length > 1 || (tok.isNotEmpty() && tok[0].code > 127)) {
                out.add(tok)
            }
            cur.setLength(0)
        }
        for (ch in folded) {
            if (Character.isLetterOrDigit(ch) || Character.getType(ch) == Character.NON_SPACING_MARK.toInt() || Character.getType(ch) == Character.COMBINING_SPACING_MARK.toInt()) {
                cur.append(ch)
            } else {
                flush()
            }
        }
        flush()
        return out
    }

    internal fun scoreCandidate(cand: SearchResult, track: SpotifyTrack): Int {
        val candTitle = foldText(cand.TitleOrEmpty())
        val candUp = foldText(cand.uploader)
        val candTitleNoSp = candTitle.replace(" ", "")
        val candUpNoSp = candUp.replace(" ", "")
        val spTitle = foldText(track.title)
        val spTitleClean = foldText(cleanQueryTitle(track.title))
        val spArtist = foldText(track.artist)

        var score = 0

        // 1. Title token match (Unicode-aware, uses cleaned title)
        val titleToks = tokens(spTitleClean).ifEmpty { tokens(spTitle) }
        if (titleToks.isNotEmpty()) {
            val matched = titleToks.count { tok ->
                candTitle.contains(tok) || (tok.length >= 3 && candTitleNoSp.contains(tok))
            }
            score += (matched * 50) / titleToks.size
            if (matched == 0 && titleToks.size >= 2) {
                score -= 45
            }
        }

        // 2. Artist matching (supports collabs and spacing variants like "Sinn Si Samouth")
        val artists = spArtist.split(',').map { it.trim() }.filter { it.isNotEmpty() }
        val primary = artists.firstOrNull().orEmpty()
        var anyArtistMatched = false
        for (ar in artists) {
            val arNoSp = ar.replace(" ", "")
            val inTitle = candTitle.contains(ar) || (arNoSp.length >= 4 && candTitleNoSp.contains(arNoSp))
            val inUp = candUp.contains(ar) || (arNoSp.length >= 4 && candUpNoSp.contains(arNoSp))
            if (inTitle) {
                score += if (ar == primary) 22 else 10
                anyArtistMatched = true
            }
            if (inUp) {
                score += if (ar == primary) 28 else 14
                anyArtistMatched = true
            }
        }
        if (artists.isNotEmpty() && !anyArtistMatched) {
            score -= 50
        }

        // 3. Official artist / Topic / VEVO authenticity
        when {
            cand.officialArtist -> score += 30
            candUp.contains(" - topic") -> score += 28
            candUp.contains("vevo") -> score += 22
            cand.verified -> score += 6
        }

        // 4. Studio audio preference
        when {
            candTitle.contains("official audio") -> score += 20
            candTitle.contains("visualizer") -> score += 12
            candTitle.contains("official lyric") || candTitle.contains("lyric video") -> score += 10
            candTitle.contains("audio") || candTitle.contains("lyrics") -> score += 8
            candTitle.contains("official music video") || candTitle.contains("official video") -> score += 4
        }

        // 5. Strict duration closeness
        if (track.durationSec > 0L && cand.durationSec > 0L) {
            val diff = abs(cand.durationSec - track.durationSec)
            score += when {
                diff <= 3L -> 48
                diff <= 7L -> 38
                diff <= 15L -> 20
                diff <= 25L -> 5
                diff > 60L -> -55
                diff > 35L -> -35
                else -> -15
            }
        }

        // 6. Penalize covers, karaoke, slowed, nightcore, live, remixes, reactions, loops (title + channel)
        val penalties = listOf(
            Triple("cover", 55, true),
            Triple("karaoke", 65, true),
            Triple("instrumental", 45, false),
            Triple("nightcore", 60, true),
            Triple("slowed", 55, false),
            Triple("reverb", 40, false),
            Triple("sped up", 55, false),
            Triple("8d", 45, false),
            Triple("remix", 45, false),
            Triple("live", 35, false),
            Triple("reaction", 65, true),
            Triple("tutorial", 65, true),
            Triple("piano", 35, false),
            Triple("acoustic", 30, false),
            Triple("1 hour", 70, false),
            Triple("10 hours", 70, false),
            Triple("loop", 50, false),
            Triple("shorts", 50, false),
            Triple("parody", 60, true),
            Triple("mashup", 55, false),
            Triple("english version", 40, false),
            Triple("ringtone", 60, false),
            Triple("teaser", 55, false),
            Triple("trailer", 55, false),
            Triple("concert", 40, false),
            Triple("fancam", 55, false)
        )
        for ((word, pen, checkChan) in penalties) {
            val inTitle = candTitle.contains(word)
            val inChan = checkChan && candUp.contains(word)
            if ((inTitle || inChan) && !spTitle.contains(word)) {
                score -= pen
            }
        }
        return score
    }

    private fun SearchResult.TitleOrEmpty(): String = title

    suspend fun matchTrack(
        rawUrl: String,
        hintTitle: String,
        searchFn: suspend (query: String, limit: Int) -> List<SearchResult>
    ): SpotifyMatchResult {
        val norm = normalizeSpotifyInput(rawUrl)
        val cacheKey = parseSpotifyRef(norm)?.canonicalUrl ?: norm
        matchCache[cacheKey]?.let { (at, cached) ->
            if (System.currentTimeMillis() - at < MATCH_CACHE_TTL_MS) {
                return cached
            }
        }

        val fetched = runCatching {
            val ref = resolveSpotifyRef(norm)
            if (ref.type == "track") fetchTrack(ref.canonicalUrl) else null
        }.getOrNull()

        val track = fetched ?: run {
            val hint = cleanSpace(hintTitle)
            if (hint.isEmpty() || hint.startsWith("http", ignoreCase = true) || hint.startsWith("spotify:", ignoreCase = true)) {
                throw IllegalStateException("Could not load Spotify track details — check link & internet")
            }
            val splitIdx = hint.indexOf(" - ")
            if (splitIdx > 0) {
                SpotifyTrack(
                    id = "",
                    title = hint.substring(splitIdx + 3).trim(),
                    artist = hint.substring(0, splitIdx).trim(),
                    durationSec = 0L,
                    thumbnailUrl = null,
                    canonicalUrl = norm
                )
            } else {
                SpotifyTrack(
                    id = "",
                    title = hint,
                    artist = "",
                    durationSec = 0L,
                    thumbnailUrl = null,
                    canonicalUrl = norm
                )
            }
        }

        val cleanTitle = cleanQueryTitle(track.title)
        val primaryArtist = track.artist.substringBefore(',').trim()
        val baseQuery = if (primaryArtist.isNotEmpty() && !foldText(cleanTitle).contains(foldText(primaryArtist))) {
            "$primaryArtist $cleanTitle"
        } else {
            cleanTitle
        }

        val seen = LinkedHashMap<String, SearchResult>()
        fun addAll(items: List<SearchResult>) {
            for (it in items) {
                if (it.id.isNotBlank() && !seen.containsKey(it.id)) {
                    seen[it.id] = it
                }
            }
        }

        runCatching { searchFn(baseQuery, 12) }.getOrNull()?.let(::addAll)
        runCatching { searchFn("$baseQuery official audio", 12) }.getOrNull()?.let(::addAll)

        fun rankAll(): List<SpotifyCandidate> =
            seen.values.map { r ->
                SpotifyCandidate(
                    url = r.url,
                    id = r.id,
                    title = r.title,
                    uploader = r.uploader,
                    durationSec = r.durationSec,
                    officialArtist = r.officialArtist,
                    score = scoreCandidate(r, track)
                )
            }.sortedByDescending { it.score }

        var ranked = rankAll()
        if (ranked.isEmpty() || ranked[0].score < 85) {
            val altQuery = "${track.title} ${track.artist.replace(',', ' ')}".trim()
            if (altQuery.isNotEmpty() && !altQuery.equals(baseQuery, ignoreCase = true)) {
                runCatching { searchFn(altQuery, 12) }.getOrNull()?.let {
                    addAll(it)
                    ranked = rankAll()
                }
            }
        }
        if (ranked.isEmpty()) {
            throw IllegalStateException("No matching YouTube song found for this Spotify track")
        }

        val best = ranked[0]
        // Official Artist/Topic/VEVO uploads get +50-60 bonus points; cap the backup floor so exact-duration mirrors (e.g. lyric uploads scoring ~120-135) remain eligible when official uploads fail.
        val minBackupScore = minOf(maxOf(best.score - 45, 45), 90)
        val verified = mutableListOf<SpotifyCandidate>()
        for (c in ranked) {
            if (verified.isEmpty()) {
                verified.add(c)
                continue
            }
            if (verified.size >= 4) break
            if (c.score < minBackupScore) continue
            if (track.durationSec > 0L && c.durationSec > 0L) {
                val diff = abs(c.durationSec - track.durationSec)
                val maxDiff = if (c.officialArtist) 35L else 20L
                if (diff > maxDiff) continue
            }
            verified.add(c)
        }

        val result = SpotifyMatchResult(
            track = track,
            matchedUrl = best.url,
            matchedId = best.id,
            matchedTitle = best.title,
            uploader = best.uploader,
            durationSec = best.durationSec,
            score = best.score,
            candidates = verified
        )
        matchCache[cacheKey] = System.currentTimeMillis() to result
        return result
    }
}
