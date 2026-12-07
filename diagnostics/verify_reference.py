#!/usr/bin/env python3
"""Independent reference check for the generated IT matrix.

This uses the system libopenmpt C API, not the Go playback conversion chain.
It verifies that every generated file loads and that the hand-written IT2.14
and IT2.15 payloads render identically to the uncompressed reference payloads.
"""

from __future__ import annotations

import ctypes
import ctypes.util
import json
import os
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
OUT = Path(os.environ.get("IT_PCM_AUDIT_OUT", str(ROOT / "diagnostics" / "out")))
FILES = OUT / "files"


def load_libopenmpt() -> ctypes.CDLL:
    name = ctypes.util.find_library("openmpt") or "libopenmpt.so.0"
    return ctypes.CDLL(name)


def setup_api(lib: ctypes.CDLL) -> None:
    lib.openmpt_module_create_from_memory2.restype = ctypes.c_void_p
    lib.openmpt_module_create_from_memory2.argtypes = [
        ctypes.c_void_p,
        ctypes.c_size_t,
        ctypes.c_void_p,
        ctypes.c_void_p,
        ctypes.c_void_p,
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_int),
        ctypes.POINTER(ctypes.c_char_p),
        ctypes.c_void_p,
    ]
    lib.openmpt_module_read_float_mono.restype = ctypes.c_size_t
    lib.openmpt_module_read_float_mono.argtypes = [
        ctypes.c_void_p,
        ctypes.c_int,
        ctypes.c_size_t,
        ctypes.POINTER(ctypes.c_float),
    ]
    lib.openmpt_module_read_float_stereo.restype = ctypes.c_size_t
    lib.openmpt_module_read_float_stereo.argtypes = [
        ctypes.c_void_p,
        ctypes.c_int,
        ctypes.c_size_t,
        ctypes.POINTER(ctypes.c_float),
        ctypes.POINTER(ctypes.c_float),
    ]
    lib.openmpt_module_destroy.argtypes = [ctypes.c_void_p]


def read_module(path: Path, channels: int, rate: int = 8363, count: int = 4096):
    lib = load_libopenmpt()
    setup_api(lib)
    data = path.read_bytes()
    buffer = ctypes.create_string_buffer(data)
    error = ctypes.c_int(0)
    error_message = ctypes.c_char_p()
    module = lib.openmpt_module_create_from_memory2(
        buffer,
        len(data),
        None,
        None,
        None,
        None,
        ctypes.byref(error),
        ctypes.byref(error_message),
        None,
    )
    if not module:
        raise RuntimeError(f"libopenmpt load failed: {error.value} {error_message.value}")
    try:
        if channels == 1:
            samples = (ctypes.c_float * count)()
            n = lib.openmpt_module_read_float_mono(module, rate, count, samples)
            return [samples[i] for i in range(n)]
        left = (ctypes.c_float * count)()
        right = (ctypes.c_float * count)()
        n = lib.openmpt_module_read_float_stereo(module, rate, count, left, right)
        return [left[i] for i in range(n)], [right[i] for i in range(n)]
    finally:
        lib.openmpt_module_destroy(module)


def main() -> int:
    reports_path = OUT / "reports.json"
    if not reports_path.exists():
        print("missing reports.json; run the Go audit first", file=sys.stderr)
        return 2
    reports = json.loads(reports_path.read_text())
    results = []
    decoded: dict[tuple, dict[str, object]] = {}

    for report in reports:
        spec = report["spec"]
        case_id = spec["ID"]
        path = FILES / f"{case_id}.it"
        channels = int(spec["Channels"])
        try:
            audio = read_module(path, channels)
        except Exception as exc:  # noqa: BLE001 - report all reference failures
            results.append({"id": case_id, "ok": False, "error": str(exc)})
            print(f"FAIL {case_id}: {exc}")
            continue

        group_key = (int(spec["BitDepth"]), int(spec["Frames"]), channels)
        encoding = spec["Encoding"]
        decoded.setdefault(group_key, {})[encoding] = audio
        if channels == 1:
            n = len(audio)
            detail = {"frames": n, "first": audio[:12]}
        else:
            left, right = audio
            n = len(left)
            detail = {"frames": n, "left_first": left[:12], "right_first": right[:12]}
        results.append({"id": case_id, "ok": True, "decode": detail})
        print(f"PASS {case_id}: decoded {n} output frames with libopenmpt")

    equivalence = []
    for key, group in sorted(decoded.items()):
        bit_depth, frames, channels = key
        raw = group.get("raw")
        for encoding in ("it214", "it215"):
            packed = group.get(encoding)
            if raw is None or packed is None:
                continue
            if channels == 1:
                equal = raw == packed
                max_delta = max((abs(a - b) for a, b in zip(raw, packed)), default=0.0)
            else:
                raw_l, raw_r = raw
                packed_l, packed_r = packed
                equal = raw_l == packed_l and raw_r == packed_r
                deltas = [abs(a - b) for a, b in zip(raw_l, packed_l)]
                deltas.extend(abs(a - b) for a, b in zip(raw_r, packed_r))
                max_delta = max(deltas, default=0.0)
            item = {
                "bit_depth": bit_depth,
                "frames": frames,
                "channels": channels,
                "encoding": encoding,
                "identical_to_raw_render": equal,
                "max_float_delta": max_delta,
            }
            equivalence.append(item)
            status = "PASS" if equal and max_delta == 0.0 else "FAIL"
            print(f"{status} {bit_depth}bit/{frames}/{channels}ch {encoding} == raw: {equal}")

    output = {"reference": "libopenmpt.so.0 via ctypes", "cases": results, "equivalence": equivalence}
    (OUT / "openmpt-reference-check.json").write_text(json.dumps(output, indent=2) + "\n")
    failed = [r for r in results if not r["ok"]]
    failed_equivalence = [e for e in equivalence if not e["identical_to_raw_render"]]
    if failed or failed_equivalence:
        print(f"reference check failed: {len(failed)} load failures, {len(failed_equivalence)} equivalence failures")
        return 1
    print(f"reference check passed: {len(results)} files, {len(equivalence)} compressed/raw comparisons")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
