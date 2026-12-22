#!/usr/bin/env sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT_DIR=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
cd "$ROOT_DIR"

mkdir -p bin

TARGETS="${TARGETS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64}"

for target in $TARGETS; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  OUT="bin/agy-account-${GOOS}-${GOARCH}"
  echo "Building $OUT ..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$OUT" ./cmd/agy-account
done

HOST_OS=$(go env GOOS)
HOST_ARCH=$(go env GOARCH)
if [ -x "bin/agy-account-${HOST_OS}-${HOST_ARCH}" ]; then
  cp "bin/agy-account-${HOST_OS}-${HOST_ARCH}" bin/agy-account
fi

echo "Done. Binaries in $ROOT_DIR/bin/"
