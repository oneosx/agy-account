#!/usr/bin/env sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PLUGIN_DIR=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH_RAW=$(uname -m)
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) ARCH="$ARCH_RAW" ;;
esac

CANDIDATE_PLATFORM="$PLUGIN_DIR/bin/agy-account-${OS}-${ARCH}"
CANDIDATE_LOCAL="$PLUGIN_DIR/bin/agy-account"

if [ -x "$CANDIDATE_PLATFORM" ]; then
  exec "$CANDIDATE_PLATFORM" "$@"
fi

if [ -x "$CANDIDATE_LOCAL" ]; then
  exec "$CANDIDATE_LOCAL" "$@"
fi

if command -v agy-account >/dev/null 2>&1; then
  exec agy-account "$@"
fi

# Auto-build on first invocation when installed directly from source with Go available.
if [ -d "$PLUGIN_DIR/cmd/agy-account" ] && [ -f "$PLUGIN_DIR/go.mod" ] && command -v go >/dev/null 2>&1; then
  mkdir -p "$PLUGIN_DIR/bin"
  TMP_BIN="${CANDIDATE_PLATFORM}.tmp.$$"
  if (cd "$PLUGIN_DIR" && CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$TMP_BIN" ./cmd/agy-account) >/dev/null 2>&1; then
    chmod 0755 "$TMP_BIN"
    mv -f "$TMP_BIN" "$CANDIDATE_PLATFORM"
    exec "$CANDIDATE_PLATFORM" "$@"
  fi
  rm -f "$TMP_BIN"
fi

# Keep hooks fail-open if binaries have not been built yet.
if [ "${1:-}" = "hook" ]; then
  printf '{}\n'
  exit 0
fi

LOCALE="${AGY_ACCOUNT_LANG:-${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}}"
case "$(printf '%s' "$LOCALE" | tr '[:upper:]' '[:lower:]')" in
  zh*)
    printf '未找到适用于 %s/%s 的 agy-account 二进制文件，请先运行 ./scripts/build.sh。\n' "$OS" "$ARCH" >&2
    ;;
  *)
    printf 'agy-account binary not found for %s/%s. Run ./scripts/build.sh first.\n' "$OS" "$ARCH" >&2
    ;;
esac
exit 1
