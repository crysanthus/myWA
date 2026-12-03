#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

DEST_DIR="$HOME/Applications"
ACTION="install"

for arg in "$@"; do
  case "$arg" in
    --system) DEST_DIR="/Applications" ;;
    --uninstall) ACTION="uninstall" ;;
    -h|--help)
      echo "Usage: $0 [--system | --uninstall]"
      echo "  (default)    Install myWA.app into ~/Applications/myWA.app"
      echo "  --system     Install into /Applications/myWA.app"
      echo "  --uninstall  Remove myWA.app"
      exit 0
      ;;
    *)
      echo "Unknown option: $arg" >&2
      exit 1
      ;;
  esac
done

TARGET_APP="$DEST_DIR/myWA.app"

if [[ "$ACTION" == "uninstall" ]]; then
  rm -rf "$TARGET_APP"
  echo "Removed $TARGET_APP"
  exit 0
fi

ARCH="$(uname -m)"
APP_NAME="myWA-macos-amd64.app"
if [[ "$ARCH" == "arm64" ]]; then
  APP_NAME="myWA-macos-arm64.app"
fi

SRC_APP="$ROOT_DIR/dist/$APP_NAME"
[[ -d "$SRC_APP" ]] || SRC_APP="$SCRIPT_DIR/$APP_NAME"

if [[ ! -d "$SRC_APP" ]]; then
  echo "$APP_NAME not found. Run ./build.sh first." >&2
  exit 1
fi

mkdir -p "$DEST_DIR"
rm -rf "$TARGET_APP"
cp -R "$SRC_APP" "$TARGET_APP"
xattr -dr com.apple.quarantine "$TARGET_APP" 2>/dev/null || true

echo "Installed $TARGET_APP"
echo "Launch it from Spotlight or Finder -> Applications."
