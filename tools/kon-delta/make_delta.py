#!/usr/bin/env python3
"""
Generate and self-verify a compact KONP v1 binary delta patch between two APKs.

Format (gzip-compressed, level 9):
  - 4 bytes: magic b"KONP"
  - 1 byte : version (1)
  - 8 bytes: uint64 BE target APK size
  - Repeating opcodes:
      0x01 + uint64 BE offset + uint32 BE length  -> copy from base APK
      0x02 + uint32 BE length + <length bytes>    -> literal new bytes
      0x00                                        -> end of stream
"""

import argparse
import gzip
import hashlib
import json
import os
import struct
import sys
import zipfile
from typing import List, Tuple

MAGIC = b"KONP"
VERSION = 1
OP_END = 0
OP_COPY = 1
OP_DATA = 2


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while True:
            chunk = f.read(1024 * 1024)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def local_entry_span(data: bytes, info: zipfile.ZipInfo) -> Tuple[int, int]:
    """Return (start_offset, end_offset) covering local header + payload (+ optional data descriptor)."""
    start = info.header_offset
    if data[start:start + 4] != b"PK\x03\x04":
        return start, start
    flags = struct.unpack_from("<H", data, start + 6)[0]
    name_len, extra_len = struct.unpack_from("<HH", data, start + 26)
    payload_start = start + 30 + name_len + extra_len
    end = payload_start + info.compress_size
    if flags & 0x08:
        # Data descriptor present (12 or 16 bytes)
        if data[end:end + 4] == b"PK\x07\x08":
            end += 16
        else:
            end += 12
    return start, min(end, len(data))


def build_zip_payload_map(path: str, data: bytes) -> Tuple[dict, dict]:
    """Map (crc, compress_size, file_size) -> list of (payload_start, payload_end) and full span map."""
    by_payload = {}
    by_span = {}
    with zipfile.ZipFile(path, "r") as zf:
        for info in zf.infolist():
            s, e = local_entry_span(data, info)
            if e <= s:
                continue
            name_len, extra_len = struct.unpack_from("<HH", data, s + 26)
            p_start = s + 30 + name_len + extra_len
            p_end = p_start + info.compress_size
            key = (info.CRC, info.compress_size, info.file_size)
            by_payload.setdefault(key, []).append((p_start, p_end))
            by_span.setdefault((info.filename, key), []).append((s, e))
    return by_payload, by_span


def find_zip_matches(old_path: str, old_data: bytes, new_path: str, new_data: bytes) -> List[Tuple[int, int, int]]:
    """Return sorted non-overlapping (new_start, old_start, length) matches from identical ZIP entries."""
    old_payloads, _ = build_zip_payload_map(old_path, old_data)
    raw_matches = []
    with zipfile.ZipFile(new_path, "r") as zf:
        for info in zf.infolist():
            if info.compress_size < 64:
                continue
            s, e = local_entry_span(new_data, info)
            if e <= s:
                continue
            name_len, extra_len = struct.unpack_from("<HH", new_data, s + 26)
            np_start = s + 30 + name_len + extra_len
            np_end = np_start + info.compress_size
            key = (info.CRC, info.compress_size, info.file_size)
            candidates = old_payloads.get(key)
            if not candidates:
                continue
            new_slice = new_data[np_start:np_end]
            for op_start, op_end in candidates:
                if op_end - op_start == info.compress_size and old_data[op_start:op_end] == new_slice:
                    # Extend only across small local headers / alignment padding (max 4 KB)
                    ms, os_ = np_start, op_start
                    me, oe = np_end, op_end
                    min_ms = max(0, s - 64)
                    max_me = min(len(new_data), e + 64)
                    limit_back = min(ms - min_ms, os_, 4096)
                    while limit_back > 0 and new_data[ms - 1] == old_data[os_ - 1]:
                        ms -= 1
                        os_ -= 1
                        limit_back -= 1
                    limit_fwd = min(max_me - me, len(old_data) - oe, 4096)
                    while limit_fwd > 0 and new_data[me] == old_data[oe]:
                        me += 1
                        oe += 1
                        limit_fwd -= 1
                    raw_matches.append((ms, os_, me - ms))
                    break

    raw_matches.sort(key=lambda t: (t[0], -t[2]))
    merged: List[Tuple[int, int, int]] = []
    cursor = 0
    for ns, os_, ln in raw_matches:
        if ns + ln <= cursor:
            continue
        if ns < cursor:
            skip = cursor - ns
            ns += skip
            os_ += skip
            ln -= skip
        if ln <= 0:
            continue
        merged.append((ns, os_, ln))
        cursor = ns + ln
    return merged


def match_gap_with_blocks(
    old_data: bytes,
    new_data: bytes,
    gap_start: int,
    gap_end: int,
    block_index: dict,
    block_size: int = 512,
    min_match: int = 256,
) -> List[Tuple[int, int, int]]:
    """Find matching byte spans inside an unmatched gap using a fixed-block index."""
    ops: List[Tuple[int, int, int]] = []
    pos = gap_start
    olen = len(old_data)
    while pos + block_size <= gap_end:
        chunk = new_data[pos:pos + block_size]
        hit = block_index.get(chunk)
        if hit is not None:
            # Extend backward (within gap_start) and forward (within gap_end)
            ms, os_ = pos, hit
            me, oe = pos + block_size, hit + block_size
            while ms > gap_start and os_ > 0 and new_data[ms - 1] == old_data[os_ - 1]:
                ms -= 1
                os_ -= 1
            while me < gap_end and oe < olen and new_data[me] == old_data[oe]:
                me += 1
                oe += 1
            if ops and ms < ops[-1][0] + ops[-1][2]:
                prev_ns, prev_os, prev_ln = ops[-1]
                trim = (prev_ns + prev_ln) - ms
                ms += trim
                os_ += trim
            ln = me - ms
            if ln >= min_match:
                ops.append((ms, os_, ln))
                pos = me
                continue
        pos += 64 if gap_end - pos < 256_000 else block_size // 2
    return ops


def build_delta(old_path: str, new_path: str, delta_path: str) -> dict:
    with open(old_path, "rb") as f:
        old_data = f.read()
    with open(new_path, "rb") as f:
        new_data = f.read()

    old_sha = sha256_bytes(old_data)
    new_sha = sha256_bytes(new_data)

    zip_matches = find_zip_matches(old_path, old_data, new_path, new_data)

    # Only build block index if there are meaningful unmatched gaps (keeps runtime tiny!)
    gaps = []
    cursor = 0
    for ns, os_, ln in zip_matches:
        if ns > cursor:
            gaps.append((cursor, ns))
        cursor = ns + ln
    if cursor < len(new_data):
        gaps.append((cursor, len(new_data)))

    total_gap = sum(e - s for s, e in gaps)
    all_matches: List[Tuple[int, int, int]] = list(zip_matches)

    if total_gap > 4096:
        block_size = 512
        # Build index only on non-huge spans to avoid wasted memory; still covers classes.dex & resources.arsc
        block_index = {}
        olen = len(old_data)
        for off in range(0, olen - block_size + 1, block_size):
            chunk = old_data[off:off + block_size]
            if chunk not in block_index:
                block_index[chunk] = off
        for gs, ge in gaps:
            if ge - gs >= block_size:
                extra = match_gap_with_blocks(old_data, new_data, gs, ge, block_index, block_size=block_size)
                all_matches.extend(extra)
        all_matches.sort(key=lambda t: (t[0], -t[2]))

    # Emit coalesced COPY / DATA ops covering [0, len(new_data))
    out = bytearray()
    out.extend(MAGIC)
    out.append(VERSION)
    out.extend(struct.pack(">Q", len(new_data)))

    copied_bytes = 0
    literal_bytes = 0
    cursor = 0
    pending_data = bytearray()
    pending_copy = None  # (old_start, length)

    def flush_data():
        nonlocal literal_bytes
        if pending_data:
            out.append(OP_DATA)
            out.extend(struct.pack(">I", len(pending_data)))
            out.extend(pending_data)
            literal_bytes += len(pending_data)
            pending_data.clear()

    def flush_copy():
        nonlocal pending_copy, copied_bytes
        if pending_copy is not None:
            cs, cl = pending_copy
            out.append(OP_COPY)
            out.extend(struct.pack(">QI", cs, cl))
            copied_bytes += cl
            pending_copy = None

    for ns, os_, ln in all_matches:
        if ns + ln <= cursor:
            continue
        if ns < cursor:
            skip = cursor - ns
            ns += skip
            os_ += skip
            ln -= skip
        if ln <= 0:
            continue
        if ns > cursor:
            flush_copy()
            pending_data.extend(new_data[cursor:ns])
        flush_data()
        if pending_copy is not None and pending_copy[0] + pending_copy[1] == os_:
            pending_copy = (pending_copy[0], pending_copy[1] + ln)
        else:
            flush_copy()
            pending_copy = (os_, ln)
        cursor = ns + ln

    if cursor < len(new_data):
        flush_copy()
        pending_data.extend(new_data[cursor:])
    flush_copy()
    flush_data()
    out.append(OP_END)

    os.makedirs(os.path.dirname(os.path.abspath(delta_path)), exist_ok=True)
    with gzip.open(delta_path, "wb", compresslevel=9) as gz:
        gz.write(out)

    # Self-verify patch reconstruction byte-for-byte
    reconstructed = apply_delta_bytes(old_data, delta_path)
    rec_sha = sha256_bytes(reconstructed)
    if rec_sha != new_sha:
        raise RuntimeError(f"Delta verification failed! expected {new_sha}, got {rec_sha}")

    delta_size = os.path.getsize(delta_path)
    delta_sha = sha256_file(delta_path)
    savings_pct = (1.0 - (delta_size / len(new_data))) * 100.0 if new_data else 0.0
    return {
        "baseSize": len(old_data),
        "baseSha256": old_sha,
        "targetSize": len(new_data),
        "targetSha256": new_sha,
        "deltaSize": delta_size,
        "deltaSha256": delta_sha,
        "copiedBytes": copied_bytes,
        "literalBytes": literal_bytes,
        "savingsPercent": round(savings_pct, 2),
    }


def apply_delta_bytes(old_data: bytes, delta_path: str) -> bytes:
    with gzip.open(delta_path, "rb") as gz:
        raw = gz.read()
    if raw[:4] != MAGIC:
        raise ValueError("Invalid KONP magic")
    if raw[4] != VERSION:
        raise ValueError(f"Unsupported KONP version {raw[4]}")
    target_size = struct.unpack_from(">Q", raw, 5)[0]
    pos = 13
    out = bytearray()
    while pos < len(raw):
        op = raw[pos]
        pos += 1
        if op == OP_END:
            break
        elif op == OP_COPY:
            off, ln = struct.unpack_from(">QI", raw, pos)
            pos += 12
            out.extend(old_data[off:off + ln])
        elif op == OP_DATA:
            ln = struct.unpack_from(">I", raw, pos)[0]
            pos += 4
            out.extend(raw[pos:pos + ln])
            pos += ln
        else:
            raise ValueError(f"Unknown opcode {op} at {pos - 1}")
    if len(out) != target_size:
        raise ValueError(f"Size mismatch: {len(out)} != {target_size}")
    return bytes(out)


def main():
    parser = argparse.ArgumentParser(description="Build & verify KONP v1 APK delta patch")
    parser.add_argument("old_apk")
    parser.add_argument("new_apk")
    parser.add_argument("delta_out")
    args = parser.parse_args()

    meta = build_delta(args.old_apk, args.new_apk, args.delta_out)
    print(json.dumps(meta, indent=2))


if __name__ == "__main__":
    main()
