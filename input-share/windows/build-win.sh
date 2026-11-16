#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")" && pwd)"
OUT_DIR="${MACTAB_DESKTOP_OUT:-$(cd "$ROOT_DIR/.." && pwd)/.build}"
mkdir -p "$OUT_DIR"

echo "Running Windows agent unit tests..."
(cd "$ROOT_DIR" && GOTOOLCHAIN=local go test -race -count=1 -v ./...)

echo "Cross-compiling Windows amd64 binary..."
(cd "$ROOT_DIR" && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$OUT_DIR/mactab-input-win.exe" .)
cp "$ROOT_DIR/mactab-input-win.exe.manifest" "$OUT_DIR/mactab-input-win.exe.manifest"
(cd "$ROOT_DIR" && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.defaultDesktopMode=native-drag-probe" -o "$OUT_DIR/MacTab-G0.exe" .)
cp "$ROOT_DIR/mactab-input-win.exe.manifest" "$OUT_DIR/MacTab-G0.exe.manifest"
cp "$ROOT_DIR/native-drag-probe.cmd" "$ROOT_DIR/native-drag-probe.ps1" "$OUT_DIR/"

echo "Built:"
ls -lh "$OUT_DIR/mactab-input-win.exe" "$OUT_DIR/mactab-input-win.exe.manifest"
