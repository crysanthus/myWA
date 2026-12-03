#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

MODE="copy"
for arg in "$@"; do
  case "$arg" in
    --in-place) MODE="in-place" ;;
    --uninstall) MODE="uninstall" ;;
    -h|--help)
      echo "Usage: $0 [--in-place | --uninstall]"
      echo "  (default)    Install myWA into ~/.local/share/mywa and add desktop launcher"
      echo "  --in-place   Point launcher directly at $ROOT_DIR/dist/mywa-linux-amd64"
      echo "  --uninstall  Remove desktop launcher and installed icons"
      exit 0
      ;;
    *)
      echo "Unknown option: $arg" >&2
      exit 1
      ;;
  esac
done

DESKTOP_FILE="$HOME/.local/share/applications/mywa.desktop"
SVG_ICON_DEST="$HOME/.local/share/icons/hicolor/scalable/apps/mywa.svg"
PNG_ICON_DEST="$HOME/.local/share/icons/hicolor/256x256/apps/mywa.png"
APP_DIR="$HOME/.local/share/mywa"

if [[ "$MODE" == "uninstall" ]]; then
  rm -f "$DESKTOP_FILE" "$SVG_ICON_DEST" "$PNG_ICON_DEST"
  rm -rf "$APP_DIR/mywa" "$APP_DIR/mywa.svg"
  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true
  command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -f -t "$HOME/.local/share/icons/hicolor" 2>/dev/null || true
  echo "myWA desktop launcher removed (any data in $APP_DIR/data or $ROOT_DIR/dist/data was kept)."
  exit 0
fi

ARCH="$(uname -m)"
BIN_NAME="mywa-linux-amd64"
if [[ "$ARCH" == "aarch64" || "$ARCH" == "arm64" ]]; then
  BIN_NAME="mywa-linux-arm64"
fi

SRC_BIN="$ROOT_DIR/dist/$BIN_NAME"
if [[ ! -f "$SRC_BIN" ]]; then
  SRC_BIN="$SCRIPT_DIR/$BIN_NAME"
fi
if [[ ! -f "$SRC_BIN" ]]; then
  echo "Binary $BIN_NAME not found. Run ./build.sh first." >&2
  exit 1
fi

SVG_SRC="$ROOT_DIR/assets/icons/mywa.svg"
PNG_SRC="$ROOT_DIR/assets/icons/mywa-256.png"
[[ -f "$SVG_SRC" ]] || SVG_SRC="$ROOT_DIR/internal/web/static/logo.svg"

mkdir -p "$(dirname "$DESKTOP_FILE")" "$(dirname "$SVG_ICON_DEST")" "$(dirname "$PNG_ICON_DEST")"
cp "$SVG_SRC" "$SVG_ICON_DEST"
[[ -f "$PNG_SRC" ]] && cp "$PNG_SRC" "$PNG_ICON_DEST"

if [[ "$MODE" == "in-place" ]]; then
  TARGET_BIN="$SRC_BIN"
  TARGET_ICON="$SVG_SRC"
else
  mkdir -p "$APP_DIR"
  TARGET_BIN="$APP_DIR/mywa"
  TARGET_ICON="$APP_DIR/mywa.svg"
  cp "$SRC_BIN" "$TARGET_BIN"
  cp "$SVG_SRC" "$TARGET_ICON"
  chmod +x "$TARGET_BIN"
fi

cat > "$DESKTOP_FILE" <<DESKTOP
[Desktop Entry]
Type=Application
Name=myWA
Comment=Personal WhatsApp Daily Greeting Sender
Exec="$TARGET_BIN"
Icon=mywa
Terminal=false
Categories=Network;InstantMessaging;Utility;
StartupNotify=false
DESKTOP
chmod +x "$DESKTOP_FILE"

if command -v gio >/dev/null 2>&1; then
  gio set "$TARGET_BIN" metadata::custom-icon "file://$TARGET_ICON" 2>/dev/null || true
fi

command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -f -t "$HOME/.local/share/icons/hicolor" 2>/dev/null || true
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$HOME/.local/share/applications" 2>/dev/null || true

echo "Installed myWA for Linux!"
echo "  Executable: $TARGET_BIN"
echo "  Launcher:   $DESKTOP_FILE"
echo "  Icon:       $SVG_ICON_DEST"
