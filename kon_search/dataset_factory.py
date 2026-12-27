"""Dataset Factory generating high-quality, de-biased graded relevance training examples for KON Search Rei."""

import logging
import random
import re
from pathlib import Path
from typing import List, Optional, Tuple
from kon_search.schema import (
    CandidateRecord,
    LabeledExample,
    ProvenanceType,
    QueryRecord,
    RelevanceGrade,
)

log = logging.getLogger("kon_search_dataset_factory")

_NOISE_SUFFIXES = [
    "[Official Video]",
    "(Official Music Video)",
    "[Official Audio]",
    "(Official MV) [4K]",
    "(4K Remastered)",
    "[HD]",
]

_EDIT_SUFFIXES = [
    "(Slowed + Reverb)",
    "[Nightcore]",
    "(Sped Up Version)",
    "(8D Audio)",
]

_VIDEO_NEG_TEMPLATES = [
    ("{q} (1997) Movie Clip 4K Ending Scene", "Movie Clips Vault"),
    ("{q} Detailed Review & Breakdown", "Film Analysis"),
    ("{q} First Time Hearing! Reaction", "React Channel"),
    ("{q} Full Gameplay Walkthrough Part 1", "Gamer Hub"),
    ("{q} Podcast Discussion & Analysis", "Media Talk"),
]


def introduce_realistic_typos(s: str) -> str:
    """Introduce a plausible typo (transposed adjacent letters)."""
    if len(s) < 4:
        return s
    chars = list(s)
    mid = len(chars) // 2
    chars[mid], chars[mid + 1] = chars[mid + 1], chars[mid]
    return "".join(chars)


def drop_char_typo(s: str) -> str:
    """Simulate a dropped character typo near the middle of a query."""
    if len(s) < 6:
        return s
    idx = len(s) // 2
    if s[idx] == " " and idx + 1 < len(s):
        idx += 1
    return s[:idx] + s[idx + 1 :]


def _log_uniform_views(rng: random.Random, lo: float = 4.0, hi: float = 7.9) -> int:
    """Sample realistic YouTube view counts overlapping across all relevance grades."""
    return int(10 ** rng.uniform(lo, hi))


class DatasetFactory:
    """Repeatable, de-biased data generation pipeline for media search ranking datasets."""

    def __init__(self, seed_knowledge_path: Optional[Path] = None, seed: int = 42):
        self.seed_knowledge_path = seed_knowledge_path
        self.seed = seed
        self.raw_records: List[Tuple[str, str, str]] = []  # (query, title, artist)
        self._load_seed_knowledge()

    def _load_seed_knowledge(self) -> None:
        """Parse master music knowledge markdown into canonical triplets."""
        if not self.seed_knowledge_path or not self.seed_knowledge_path.exists():
            default_path = (
                Path(__file__).resolve().parent.parent
                / "data"
                / "knowledge"
                / "master_music_knowledge.md"
            )
            if default_path.exists():
                self.seed_knowledge_path = default_path

        if self.seed_knowledge_path and self.seed_knowledge_path.exists():
            with open(self.seed_knowledge_path, "r", encoding="utf-8") as f:
                for line in f:
                    line = line.strip()
                    if not line.startswith("|") or line.startswith("| :") or "Associated Track" in line:
                        continue
                    parts = [p.strip() for p in line.split("|") if p.strip()]
                    if len(parts) >= 2:
                        query = parts[0]
                        media = parts[1]
                        artist = ""
                        title = media
                        if " - " in media:
                            m_parts = media.split(" - ", 1)
                            artist = m_parts[0].strip()
                            title = m_parts[1].strip()
                        self.raw_records.append((query, title, artist))

        log.info("Loaded %d raw seed records for dataset factory.", len(self.raw_records))

    def generate_pilot_dataset(self, target_clusters: int = 40) -> List[LabeledExample]:
        """Generate a focused pilot dataset for quick verification."""
        return self._generate_dataset_internal(max_clusters=target_clusters, variants_per_cluster=3)

    def generate_expanded_dataset(self, target_clusters: int = 500) -> List[LabeledExample]:
        """Generate a production-scale de-biased dataset across all available curated clusters."""
        return self._generate_dataset_internal(max_clusters=target_clusters, variants_per_cluster=8)

    def _generate_dataset_internal(
        self, max_clusters: int = 100, variants_per_cluster: int = 4
    ) -> List[LabeledExample]:
        """Build graded relevance pairs with zero-leakage cluster grouping and overlapping view counts."""
        rng = random.Random(self.seed)
        examples: List[LabeledExample] = []

        seen_media = set()
        clusters = []
        for q, title, artist in self.raw_records:
            media_key = f"{artist}::{title}".lower()
            if media_key not in seen_media:
                seen_media.add(media_key)
                clusters.append((q, title, artist))
                if len(clusters) >= max_clusters:
                    break

        all_artists = [c[2] for c in clusters if c[2]]
        all_titles = [c[1] for c in clusters if c[1]]

        for cluster_idx, (base_query, title, artist) in enumerate(clusters):
            cluster_id = f"cluster_{cluster_idx}_{re.sub(r'[^a-zA-Z0-9]', '_', title)[:20].lower()}"
            full_canonical_title = f"{artist} - {title}" if artist else title
            noise_tag = _NOISE_SUFFIXES[cluster_idx % len(_NOISE_SUFFIXES)]
            edit_tag = _EDIT_SUFFIXES[cluster_idx % len(_EDIT_SUFFIXES)]

            # Overlapping realistic view counts across ALL grades so the model CANNOT shortcut on popularity
            canon_views = _log_uniform_views(rng, 4.0, 8.2)
            noisy_views = _log_uniform_views(rng, 4.2, 8.2)
            live_views = _log_uniform_views(rng, 3.8, 7.6)
            remix_views = _log_uniform_views(rng, 3.8, 7.5)
            lyric_views = _log_uniform_views(rng, 4.0, 7.6)
            cover_views = _log_uniform_views(rng, 3.8, 7.4)
            edit_views = _log_uniform_views(rng, 4.0, 7.6)
            neg_clip_views = _log_uniform_views(rng, 4.5, 8.1)
            neg_review_views = _log_uniform_views(rng, 4.0, 7.5)
            neg_same_artist_views = _log_uniform_views(rng, 4.2, 8.0)
            neg_noise_views = _log_uniform_views(rng, 4.5, 8.2)

            canonical_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_canon",
                title=full_canonical_title,
                artist_or_uploader=artist,
                duration_seconds=240.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=canon_{cluster_idx:04d}",
                view_count=canon_views,
            )

            official_noisy_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_canon_mv",
                title=f"{full_canonical_title} {noise_tag}",
                artist_or_uploader=f"{artist} VEVO" if artist and cluster_idx % 2 == 0 else artist,
                duration_seconds=245.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=mv_{cluster_idx:04d}",
                view_count=noisy_views,
            )

            # --- A. Verified Positives (Grade 3) ---
            q_exact_media = QueryRecord(
                query_id=f"q_{cluster_idx}_exact",
                raw_query=base_query,
                normalized_query=base_query.lower(),
                media_type="audio",
                target_media_id=canonical_cand.candidate_id,
                variation_type="original",
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_canon_exact",
                    query=q_exact_media,
                    candidate=canonical_cand,
                    grade=RelevanceGrade.EXACT_MATCH,
                    provenance=ProvenanceType.VERIFIED_CANONICAL,
                    confidence=1.0,
                    group_id=cluster_id,
                    notes="Canonical media match for query",
                )
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_canon_mv_exact",
                    query=q_exact_media,
                    candidate=official_noisy_cand,
                    grade=RelevanceGrade.EXACT_MATCH,
                    provenance=ProvenanceType.VERIFIED_CANONICAL,
                    confidence=0.98,
                    group_id=cluster_id,
                    notes="Official upload with YouTube noise brackets",
                )
            )

            if base_query.lower() != full_canonical_title.lower():
                q_full = QueryRecord(
                    query_id=f"q_{cluster_idx}_full",
                    raw_query=full_canonical_title,
                    normalized_query=full_canonical_title.lower(),
                    media_type="audio",
                    target_media_id=canonical_cand.candidate_id,
                    variation_type="full_title",
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_canon_full",
                        query=q_full,
                        candidate=canonical_cand,
                        grade=RelevanceGrade.EXACT_MATCH,
                        provenance=ProvenanceType.VERIFIED_CANONICAL,
                        confidence=1.0,
                        group_id=cluster_id,
                        notes="Full title match",
                    )
                )

            # --- B. Query Variations ---
            clean_q = re.sub(r"[^\w\s]", "", base_query).lower().strip()
            if clean_q and clean_q != base_query:
                q_var_clean = QueryRecord(
                    query_id=f"q_{cluster_idx}_nopunct",
                    raw_query=clean_q,
                    normalized_query=clean_q,
                    media_type="audio",
                    target_media_id=canonical_cand.candidate_id,
                    variation_type="punctuation_removed",
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_var_clean",
                        query=q_var_clean,
                        candidate=canonical_cand,
                        grade=RelevanceGrade.EXACT_MATCH,
                        provenance=ProvenanceType.SYNTHETIC_VARIATION,
                        confidence=0.98,
                        group_id=cluster_id,
                        notes="Punctuation stripped variant",
                    )
                )

            typo_q = introduce_realistic_typos(base_query)
            if typo_q != base_query:
                q_var_typo = QueryRecord(
                    query_id=f"q_{cluster_idx}_typo",
                    raw_query=typo_q,
                    normalized_query=typo_q.lower(),
                    media_type="audio",
                    target_media_id=canonical_cand.candidate_id,
                    variation_type="typo",
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_var_typo",
                        query=q_var_typo,
                        candidate=canonical_cand,
                        grade=RelevanceGrade.EXACT_MATCH,
                        provenance=ProvenanceType.SYNTHETIC_VARIATION,
                        confidence=0.95,
                        group_id=cluster_id,
                        notes="Adjacent-swap typo variant",
                    )
                )

            if variants_per_cluster >= 6:
                drop_q = drop_char_typo(base_query)
                if drop_q != base_query and drop_q != typo_q:
                    q_var_drop = QueryRecord(
                        query_id=f"q_{cluster_idx}_drop",
                        raw_query=drop_q,
                        normalized_query=drop_q.lower(),
                        media_type="audio",
                        target_media_id=canonical_cand.candidate_id,
                        variation_type="char_drop",
                    )
                    examples.append(
                        LabeledExample(
                            example_id=f"ex_{cluster_idx}_var_drop",
                            query=q_var_drop,
                            candidate=canonical_cand,
                            grade=RelevanceGrade.EXACT_MATCH,
                            provenance=ProvenanceType.SYNTHETIC_VARIATION,
                            confidence=0.93,
                            group_id=cluster_id,
                            notes="Dropped character typo variant",
                        )
                    )

                if artist and title:
                    reordered_q = f"{title} {artist}"
                    if reordered_q.lower() != base_query.lower():
                        q_reorder = QueryRecord(
                            query_id=f"q_{cluster_idx}_reorder",
                            raw_query=reordered_q,
                            normalized_query=reordered_q.lower(),
                            media_type="audio",
                            target_media_id=canonical_cand.candidate_id,
                            variation_type="reordered",
                        )
                        examples.append(
                            LabeledExample(
                                example_id=f"ex_{cluster_idx}_var_reorder",
                                query=q_reorder,
                                candidate=canonical_cand,
                                grade=RelevanceGrade.EXACT_MATCH,
                                provenance=ProvenanceType.SYNTHETIC_VARIATION,
                                confidence=0.97,
                                group_id=cluster_id,
                                notes="Reordered title+artist query",
                            )
                        )

                if len(title) >= 8:
                    prefix_q = title[: max(5, int(len(title) * 0.6))].strip()
                    if prefix_q and prefix_q.lower() != base_query.lower():
                        q_prefix = QueryRecord(
                            query_id=f"q_{cluster_idx}_prefix",
                            raw_query=prefix_q,
                            normalized_query=prefix_q.lower(),
                            media_type="audio",
                            target_media_id=canonical_cand.candidate_id,
                            variation_type="prefix",
                        )
                        examples.append(
                            LabeledExample(
                                example_id=f"ex_{cluster_idx}_var_prefix",
                                query=q_prefix,
                                candidate=canonical_cand,
                                grade=RelevanceGrade.RELEVANT,
                                provenance=ProvenanceType.SYNTHETIC_VARIATION,
                                confidence=0.90,
                                group_id=cluster_id,
                                notes="Autocomplete prefix query",
                            )
                        )

            title_words = title.split()
            if len(title_words) >= 2:
                partial_q = " ".join(title_words[:2])
                q_var_partial = QueryRecord(
                    query_id=f"q_{cluster_idx}_partial",
                    raw_query=partial_q,
                    normalized_query=partial_q.lower(),
                    media_type="audio",
                    target_media_id=canonical_cand.candidate_id,
                    variation_type="partial",
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_var_partial",
                        query=q_var_partial,
                        candidate=canonical_cand,
                        grade=RelevanceGrade.RELEVANT,
                        provenance=ProvenanceType.SYNTHETIC_VARIATION,
                        confidence=0.90,
                        group_id=cluster_id,
                        notes="Partial title variant",
                    )
                )

            # --- C. Graded Alternate Releases (Grade 2) ---
            live_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_live",
                title=f"{full_canonical_title} (Live in Concert)",
                artist_or_uploader=artist,
                duration_seconds=310.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=live_{cluster_idx:04d}",
                view_count=live_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_alt_live",
                    query=q_exact_media,
                    candidate=live_cand,
                    grade=RelevanceGrade.RELEVANT,
                    provenance=ProvenanceType.VERIFIED_CANONICAL,
                    confidence=0.95,
                    group_id=cluster_id,
                    notes="Live release of target media",
                )
            )

            remix_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_remix",
                title=f"{full_canonical_title} (Official Club Remix)",
                artist_or_uploader=artist,
                duration_seconds=220.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=remix_{cluster_idx:04d}",
                view_count=remix_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_alt_remix",
                    query=q_exact_media,
                    candidate=remix_cand,
                    grade=RelevanceGrade.RELEVANT,
                    provenance=ProvenanceType.VERIFIED_CANONICAL,
                    confidence=0.90,
                    group_id=cluster_id,
                    notes="Official remix candidate",
                )
            )

            lyric_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_lyrics",
                title=f"{full_canonical_title} (Lyric Video)",
                artist_or_uploader="Lyrics Hub",
                duration_seconds=240.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=lyric_{cluster_idx:04d}",
                view_count=lyric_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_alt_lyrics",
                    query=q_exact_media,
                    candidate=lyric_cand,
                    grade=RelevanceGrade.RELEVANT,
                    provenance=ProvenanceType.SYNTHETIC_VARIATION,
                    confidence=0.88,
                    group_id=cluster_id,
                    notes="Third-party lyric video",
                )
            )

            # --- D. Partially Relevant / Covers / Edits (Grade 1) ---
            cover_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_cover",
                title=f"{title} - Acoustic Guitar Cover",
                artist_or_uploader="Acoustic Sessions",
                duration_seconds=230.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=cover_{cluster_idx:04d}",
                view_count=cover_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_part_cover",
                    query=q_exact_media,
                    candidate=cover_cand,
                    grade=RelevanceGrade.PARTIALLY_RELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=0.88,
                    group_id=cluster_id,
                    notes="Acoustic cover version",
                )
            )

            piano_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_piano",
                title=f"{title} (Piano Tutorial with Synthesia)",
                artist_or_uploader="Piano Master",
                duration_seconds=190.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=piano_{cluster_idx:04d}",
                view_count=_log_uniform_views(rng, 3.6, 7.1),
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_part_piano",
                    query=q_exact_media,
                    candidate=piano_cand,
                    grade=RelevanceGrade.PARTIALLY_RELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=0.85,
                    group_id=cluster_id,
                    notes="Piano tutorial candidate",
                )
            )

            edit_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_edit",
                title=f"{title} {edit_tag}",
                artist_or_uploader="Night Vibes",
                duration_seconds=265.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=edit_{cluster_idx:04d}",
                view_count=edit_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_part_edit",
                    query=q_exact_media,
                    candidate=edit_cand,
                    grade=RelevanceGrade.PARTIALLY_RELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=0.88,
                    group_id=cluster_id,
                    notes="Fan edit (slowed/reverb/nightcore/sped-up/8D)",
                )
            )

            # --- E. Hard Negatives (Grade 0) ---
            neg_tpl, neg_uploader = _VIDEO_NEG_TEMPLATES[cluster_idx % len(_VIDEO_NEG_TEMPLATES)]
            clip_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_clip",
                title=neg_tpl.format(q=base_query),
                artist_or_uploader=neg_uploader,
                duration_seconds=180.0,
                media_type="video",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=clip_{cluster_idx:04d}",
                view_count=neg_clip_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_neg_clip",
                    query=q_exact_media,
                    candidate=clip_cand,
                    grade=RelevanceGrade.IRRELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=0.98,
                    group_id=cluster_id,
                    notes="Non-music clip/reaction/gameplay when audio requested",
                )
            )

            review_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_review",
                title=f"{base_query} Detailed Movie Review & Plot Breakdown",
                artist_or_uploader="Film Analysis",
                duration_seconds=900.0,
                media_type="video",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=review_{cluster_idx:04d}",
                view_count=neg_review_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_neg_review",
                    query=q_exact_media,
                    candidate=review_cand,
                    grade=RelevanceGrade.IRRELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=0.98,
                    group_id=cluster_id,
                    notes="Video review / analysis",
                )
            )

            other_title = all_titles[(cluster_idx + 1) % len(all_titles)]
            if artist:
                same_artist_diff_track = CandidateRecord(
                    candidate_id=f"cand_{cluster_idx}_diff_track",
                    title=f"{artist} - {other_title}",
                    artist_or_uploader=artist,
                    duration_seconds=210.0,
                    media_type="audio",
                    source_platform="youtube",
                    source_url=f"https://www.youtube.com/watch?v=same_artist_{cluster_idx:04d}",
                    view_count=neg_same_artist_views,
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_neg_artist_diff",
                        query=q_exact_media,
                        candidate=same_artist_diff_track,
                        grade=RelevanceGrade.IRRELEVANT,
                        provenance=ProvenanceType.HARD_NEGATIVE,
                        confidence=0.95,
                        group_id=cluster_id,
                        notes="Same artist, different song (high confusion hard negative)",
                    )
                )

            unrelated_artist = all_artists[(cluster_idx + 3) % len(all_artists)]
            unrelated_title = all_titles[(cluster_idx + 3) % len(all_titles)]
            noise_cand = CandidateRecord(
                candidate_id=f"cand_{cluster_idx}_noise",
                title=f"{unrelated_artist} - {unrelated_title}",
                artist_or_uploader=unrelated_artist,
                duration_seconds=200.0,
                media_type="audio",
                source_platform="youtube",
                source_url=f"https://www.youtube.com/watch?v=noise_{cluster_idx:04d}",
                view_count=neg_noise_views,
            )
            examples.append(
                LabeledExample(
                    example_id=f"ex_{cluster_idx}_neg_noise",
                    query=q_exact_media,
                    candidate=noise_cand,
                    grade=RelevanceGrade.IRRELEVANT,
                    provenance=ProvenanceType.HARD_NEGATIVE,
                    confidence=1.0,
                    group_id=cluster_id,
                    notes="Unrelated cross-cluster candidate",
                )
            )

            # --- F. Video-mode alignment pairs so media_type_video_match is actively trained ---
            if variants_per_cluster >= 6 and cluster_idx % 2 == 0:
                q_vid = QueryRecord(
                    query_id=f"q_{cluster_idx}_vid",
                    raw_query=f"{full_canonical_title} video",
                    normalized_query=f"{full_canonical_title} video".lower(),
                    media_type="video",
                    target_media_id=f"cand_{cluster_idx}_vid_mv",
                    variation_type="video_mode",
                )
                vid_mv_cand = CandidateRecord(
                    candidate_id=f"cand_{cluster_idx}_vid_mv",
                    title=f"{full_canonical_title} (Official Music Video)",
                    artist_or_uploader=artist,
                    duration_seconds=245.0,
                    media_type="video",
                    source_platform="youtube",
                    source_url=f"https://www.youtube.com/watch?v=vidmv_{cluster_idx:04d}",
                    view_count=_log_uniform_views(rng, 4.2, 8.2),
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_vid_exact",
                        query=q_vid,
                        candidate=vid_mv_cand,
                        grade=RelevanceGrade.EXACT_MATCH,
                        provenance=ProvenanceType.VERIFIED_CANONICAL,
                        confidence=0.98,
                        group_id=cluster_id,
                        notes="Official video match in video mode",
                    )
                )
                examples.append(
                    LabeledExample(
                        example_id=f"ex_{cluster_idx}_vid_noise",
                        query=q_vid,
                        candidate=noise_cand,
                        grade=RelevanceGrade.IRRELEVANT,
                        provenance=ProvenanceType.HARD_NEGATIVE,
                        confidence=1.0,
                        group_id=cluster_id,
                        notes="Unrelated video negative",
                    )
                )

        return examples
