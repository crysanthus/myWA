#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT_DIR"

export PATH="$HOME/.local/bin:$PATH"

RELEASE_MODE=false
for arg in "$@"; do
  case "$arg" in
    --release)
      RELEASE_MODE=true
      ;;
    *)
      echo "Unknown option: $arg" >&2
      echo "Usage: $0 [--release]" >&2
      exit 1
      ;;
  esac
done

mkdir -p dist

echo "Generating platform icons..."
go run ./tools/genicons

if [[ ! -f cmd/mywa/rsrc_windows_amd64.syso || assets/icons/mywa.ico -nt cmd/mywa/rsrc_windows_amd64.syso ]]; then
  echo "Generating Windows resource (.syso)..."
  go run github.com/akavel/rsrc@latest -ico assets/icons/mywa.ico -arch amd64 -o cmd/mywa/rsrc_windows_amd64.syso
fi

APP_VERSION="1.2.0"
LDFLAGS="-s -w -X mywa/internal/version.Current=$APP_VERSION"

echo "Building mywa-linux-amd64..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$LDFLAGS" -o dist/mywa-linux-amd64 ./cmd/mywa

echo "Building mywa-linux-arm64..."
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="$LDFLAGS" -o dist/mywa-linux-arm64 ./cmd/mywa

echo "Building mywa-windows-amd64.exe (GUI + embedded icon)..."
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$LDFLAGS -H windowsgui" -o dist/mywa-windows-amd64.exe ./cmd/mywa

echo "Building mywa-darwin-arm64..."
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="$LDFLAGS" -o dist/mywa-darwin-arm64 ./cmd/mywa

echo "Building mywa-darwin-amd64..."
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags="$LDFLAGS" -o dist/mywa-darwin-amd64 ./cmd/mywa

package_macos_app() {
  local bin_path="$1"
  local app_dir="$2"
  rm -rf "$app_dir"
  mkdir -p "$app_dir/Contents/MacOS" "$app_dir/Contents/Resources"
  cp "$bin_path" "$app_dir/Contents/MacOS/myWA"
  chmod +x "$app_dir/Contents/MacOS/myWA"
  cp assets/icons/AppIcon.icns "$app_dir/Contents/Resources/AppIcon.icns"
  cat > "$app_dir/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>myWA</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>io.github.mywa.app</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>myWA</string>
  <key>CFBundleDisplayName</key>
  <string>myWA</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${APP_VERSION}</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSMinimumSystemVersion</key>
  <string>11.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST
}

write_sha256sums() {
  local dir="$1"
  shift
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$dir" && sha256sum "$@" > SHA256SUMS.txt)
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$dir" && shasum -a 256 "$@" > SHA256SUMS.txt)
  else
    echo "Warning: neither sha256sum nor shasum found; skipping SHA256SUMS.txt in $dir" >&2
  fi
}

make_zip_dir() {
  local src_dir="$1"
  local out_zip="$2"
  if command -v zip >/dev/null 2>&1; then
    (cd "$src_dir" && zip -rq "$out_zip" .)
  else
    python3 - "$src_dir" "$out_zip" <<'PY'
import os, stat, sys, zipfile

src_dir, out_zip = os.path.abspath(sys.argv[1]), os.path.abspath(sys.argv[2])
with zipfile.ZipFile(out_zip, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
    for root, dirs, files in os.walk(src_dir):
        dirs.sort()
        files.sort()
        for name in files:
            full = os.path.join(root, name)
            rel = os.path.relpath(full, src_dir)
            st = os.stat(full)
            zi = zipfile.ZipInfo(rel)
            zi.date_time = (2026, 1, 1, 0, 0, 0)
            zi.create_system = 3  # Unix permissions
            zi.external_attr = (stat.S_IFREG | (st.st_mode & 0o777)) << 16
            with open(full, "rb") as f:
                zf.writestr(zi, f.read(), compress_type=zipfile.ZIP_DEFLATED)
PY
  fi
}

echo "Packaging macOS .app bundles..."
package_macos_app dist/mywa-darwin-arm64 dist/myWA-macos-arm64.app
package_macos_app dist/mywa-darwin-amd64 dist/myWA-macos-amd64.app

echo "Writing dist/SHA256SUMS.txt..."
write_sha256sums dist \
  mywa-linux-amd64 \
  mywa-linux-arm64 \
  mywa-windows-amd64.exe \
  mywa-darwin-arm64 \
  mywa-darwin-amd64

if [[ "$RELEASE_MODE" == "true" ]]; then
  echo "Packaging release archives in dist/release/..."
  rm -rf dist/release
  mkdir -p dist/release

  STAGE_ROOT="$(mktemp -d)"
  trap 'rm -rf "$STAGE_ROOT"' EXIT

  for arch in amd64 arm64; do
    stage="$STAGE_ROOT/linux-$arch"
    mkdir -p "$stage"
    cp "dist/mywa-linux-$arch" "$stage/mywa-linux-$arch"
    cp install/install-linux.sh "$stage/install-linux.sh"
    chmod +x "$stage/mywa-linux-$arch" "$stage/install-linux.sh"
    cp LICENSE THIRD_PARTY_LICENSES.md "$stage/"
    tar -C "$stage" -czf "dist/release/mywa-linux-$arch.tar.gz" .
  done

  win_stage="$STAGE_ROOT/windows-amd64"
  mkdir -p "$win_stage"
  cp dist/mywa-windows-amd64.exe "$win_stage/mywa-windows-amd64.exe"
  cp install/Install-myWA-Windows.bat install/Uninstall-myWA-Windows.bat install/install-windows.ps1 "$win_stage/"
  cp LICENSE THIRD_PARTY_LICENSES.md "$win_stage/"
  make_zip_dir "$win_stage" "$ROOT_DIR/dist/release/mywa-windows-amd64.zip"
  cp dist/mywa-windows-amd64.exe "$ROOT_DIR/dist/release/mywa-windows-amd64.exe"

  for arch in arm64 amd64; do
    stage="$STAGE_ROOT/macos-$arch"
    mkdir -p "$stage"
    cp -R "dist/myWA-macos-$arch.app" "$stage/myWA-macos-$arch.app"
    cp install/install-macos.sh "$stage/install-macos.sh"
    chmod +x "$stage/install-macos.sh"
    cp LICENSE THIRD_PARTY_LICENSES.md "$stage/"
    make_zip_dir "$stage" "$ROOT_DIR/dist/release/mywa-macos-$arch.zip"
  done

  write_sha256sums dist/release \
    mywa-windows-amd64.zip \
    mywa-windows-amd64.exe \
    mywa-macos-arm64.zip \
    mywa-macos-amd64.zip \
    mywa-linux-amd64.tar.gz \
    mywa-linux-arm64.tar.gz

  echo "Release artifacts:"
  ls -lh dist/release/
fi

if command -v gio >/dev/null 2>&1; then
  gio set "$ROOT_DIR/dist/mywa-linux-amd64" metadata::custom-icon "file://$ROOT_DIR/assets/icons/mywa.svg" 2>/dev/null || true
fi

ls -lh dist/
