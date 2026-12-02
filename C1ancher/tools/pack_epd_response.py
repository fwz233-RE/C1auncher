#!/usr/bin/env python3
"""Pack a 32x32800 uint16 pixel_response C header into a verified C1RESP01 binary."""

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


def main() -> int:
    if len(sys.argv) != 3:
        print(f"usage: {sys.argv[0]} INPUT_PIXEL_RESPONSE.h OUTPUT_PIXEL_RESPONSE.bin", file=sys.stderr)
        return 2
    src = Path(sys.argv[1])
    dst = Path(sys.argv[2])
    payload = parse_u16_header(src)
    if len(payload) != PAYLOAD_BYTES:
        raise RuntimeError("unexpected payload length")
    digest = hashlib.sha256(payload).digest()
    header = MAGIC + struct.pack("<II", VERSION, PAYLOAD_BYTES) + digest
    if len(header) != 48:
        raise RuntimeError("unexpected header length")
    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_bytes(header + payload)
    print(f"packed {dst} ({len(header) + len(payload)} bytes, sha256={digest.hex()})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
