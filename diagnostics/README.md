# IT PCM conversion diagnosis harness

This directory contains a reproducible diagnostic for the IT instrument-to-internal-PCM
chain. It does not modify production code or implement a fix.

Run the full matrix and independent reference check:

```bash
./diagnostics/run_audit.sh
```

Useful outputs:

- `IT_PCM_DIAGNOSIS.md` — final diagnosis, causal separation, fix boundary, and regression plan.
- `out/reports.json` — machine-readable stage trace for the adaptive OpenMPT-style encoder.
- `out/summary.csv` — one row per primary matrix case.
- `out/matrix-table.md` — condensed result table for the adaptive profile.
- `out/traces/<case-id>.csv` — every canonical and converted normalized sample frame.
- `out/files/<case-id>.it` — generated legal IT modules.
- `out/payloads/<case-id>.bin` — exact sample payload bytes placed in the IT files.
- `out/openmpt-reference-check.json` / `.log` — independent libopenmpt validation.
- `out-fixed/` — same evidence for the minimal fixed-width block-control encoder.
- `out/full-tests.log` — `go test ./...` output from the investigation baseline.

The Go audit uses the public IT loader and then reads the converted internal PCM through
the same `voice/pcm.Sample` interface used by playback. The Python checker optionally uses
the system `libopenmpt.so.0`; the Go matrix itself has no external runtime dependency.
