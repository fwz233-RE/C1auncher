#!/usr/bin/env python3
"""Pack a 32x32800 uint16 pixel_response C header into a verified C1RESP01 binary
(optionally gzip-compressed deterministically for embedding inside C1ancher)."""

import argparse
import gzip
import hashlib
import re
import struct
import sys
from pathlib import Path

MAGIC = b"C1RESP01"
VERSION = 1
ROWS = 32
COLS = 32800
EXPECTED_COUNT = ROWS * COLS
PAYLOAD_BYTES = EXPECTED_COUNT * 2
HEADER_BYTES = 48
FILE_BYTES = HEADER_BYTES + PAYLOAD_BYTES


def parse_u16_header(path: Path) -> bytes:
    text = path.read_text(encoding="utf-8", errors="strict")
    start = text.find("{")
    end = text.rfind("}")
    if start < 0 or end <= start:
        raise ValueError("missing array braces in header")
    tokens = re.findall(r"0x[0-9a-fA-F]+|\d+", text[start : end + 1])
    if len(tokens) != EXPECTED_COUNT:
        raise ValueError(f"expected {EXPECTED_COUNT} uint16 entries, found {len(tokens)}")
    values = [int(tok, 0) for tok in tokens]
    for idx, v in enumerate(values):
        if v < 0 or v > 0xFFFF:
            raise ValueError(f"entry {idx} out of uint16 range: {v}")
    return struct.pack(f"<{EXPECTED_COUNT}H", *values)


def pack_c1resp01(payload: bytes) -> tuple[bytes, str]:
    if len(payload) != PAYLOAD_BYTES:
        raise RuntimeError(f"unexpected payload length: {len(payload)}")
    digest = hashlib.sha256(payload).digest()
    header = MAGIC + struct.pack("<II", VERSION, PAYLOAD_BYTES) + digest
    if len(header) != HEADER_BYTES:
        raise RuntimeError("unexpected header length")
    return header + payload, digest.hex()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", type=Path, help="Input pixel_response.h C header")
    parser.add_argument("output", type=Path, help="Output .bin or .bin.gz path")
    parser.add_argument("--gzip", action="store_true",
                        help="Write deterministic gzip-compressed C1RESP01 binary (auto-enabled if output ends with .gz)")
    args = parser.parse_args()

    payload = parse_u16_header(args.input)
    blob, payload_sha = pack_c1resp01(payload)
    use_gzip = args.gzip or args.output.name.endswith(".gz")

    args.output.parent.mkdir(parents=True, exist_ok=True)
    if use_gzip:
        gz_bytes = gzip.compress(blob, compresslevel=9, mtime=0)
        args.output.write_bytes(gz_bytes)
        gz_sha = hashlib.sha256(gz_bytes).hexdigest()
        print(
            f"packed {args.output} ({len(gz_bytes)} gz bytes -> {len(blob)} raw bytes, "
            f"payload_sha256={payload_sha}, gz_sha256={gz_sha})"
        )
    else:
        args.output.write_bytes(blob)
        print(f"packed {args.output} ({len(blob)} bytes, sha256={payload_sha})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
