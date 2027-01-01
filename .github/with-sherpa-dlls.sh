#!/usr/bin/env bash
# Runs a test binary on Windows (go test -exec) with the speech recognition
# DLLs beside it, as the packaged app has them. PATH would not do: Windows
# looks in System32 first, which may hold an onnxruntime.dll of its own.
set -euo pipefail
bin=${1//\\//}
cp -f "${SHERPA_DLLS//\\//}"/*.dll "$(dirname "$bin")/"
exec "$@"
