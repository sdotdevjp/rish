#!/bin/sh
# Build the Web front-end into this directory: rish.wasm plus the
# wasm_exec.js support file from the Go installation in use.
# Serve the directory with any static file server afterwards.
set -eu
cd "$(dirname "$0")"
GOOS=js GOARCH=wasm go build -o rish.wasm ../cmd/rish-wasm
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" wasm_exec.js
echo "built web/rish.wasm and web/wasm_exec.js"
