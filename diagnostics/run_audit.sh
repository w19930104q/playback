#!/usr/bin/env bash
set -euo pipefail

# Reproduce the IT PCM block/channel/rate diagnosis.
# Run from the repository root: ./diagnostics/run_audit.sh

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

echo "== Go audit matrix: OpenMPT-style adaptive IT214/IT215 encoder =="
go run ./diagnostics/itpcm_audit --encoder-profile reference --out diagnostics/out

echo "== Independent libopenmpt reference check (adaptive matrix) =="
python3 diagnostics/verify_reference.py

echo "== Go audit matrix: minimal fixed-width block control =="
go run ./diagnostics/itpcm_audit --encoder-profile fixed --out diagnostics/out-fixed

echo "== Independent libopenmpt reference check (fixed-width control) =="
IT_PCM_AUDIT_OUT=diagnostics/out-fixed python3 diagnostics/verify_reference.py

echo "== Regression tests for the touched conversion areas =="
go test ./format/it/... ./voice/pcm/... ./instrument/... ./player/feature/...

cat <<'EOF'

Diagnostic artifacts:
  diagnostics/out/reports.json
  diagnostics/out/summary.csv
  diagnostics/out/matrix-table.md
  diagnostics/out/traces/<case>.csv
  diagnostics/out/files/<case>.it
  diagnostics/out/payloads/<case>.bin
  diagnostics/out/openmpt-reference-check.json
  diagnostics/out-fixed/ (same evidence for the fixed-width control profile)

Full repository test log from this investigation:
  diagnostics/out/full-tests.log
EOF
