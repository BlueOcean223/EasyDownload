#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
  echo "Usage: $0 <path/to/EasyDownload.app> <output.dmg> [volume-name]" >&2
  exit 1
fi

APP_PATH="$1"
OUTPUT_DMG="$2"
VOL_NAME="${3:-EasyDownload}"

if [ ! -d "$APP_PATH" ] || [ ! -f "$APP_PATH/Contents/Info.plist" ]; then
  echo "Error: invalid macOS .app bundle: $APP_PATH" >&2
  exit 1
fi

APP_NAME="$(basename "$APP_PATH")"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/easydownload-dmg.XXXXXX")"
STAGE_DIR="$WORK_DIR/stage"
RW_DMG="$WORK_DIR/temp.dmg"
MOUNT_DIR=""
DEVICE=""

cleanup() {
  if [ -n "$DEVICE" ]; then
    hdiutil detach "$DEVICE" -quiet 2>/dev/null || hdiutil detach "$DEVICE" -force -quiet 2>/dev/null || true
  elif [ -n "$MOUNT_DIR" ] && [ -d "$MOUNT_DIR" ]; then
    hdiutil detach "$MOUNT_DIR" -quiet 2>/dev/null || hdiutil detach "$MOUNT_DIR" -force -quiet 2>/dev/null || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

mkdir -p "$STAGE_DIR"
ditto "$APP_PATH" "$STAGE_DIR/$APP_NAME"
ln -s /Applications "$STAGE_DIR/Applications"

# Compute comfortable read-write image size (app size + 32 MiB headroom).
APP_SIZE_KB="$(du -sk "$STAGE_DIR" | awk '{print $1}')"
DMG_SIZE_KB="$((APP_SIZE_KB + 32768))"

hdiutil create \
  -srcfolder "$STAGE_DIR" \
  -volname "$VOL_NAME" \
  -fs HFS+ \
  -fsargs "-c c=64,a=16,e=16" \
  -format UDRW \
  -size "${DMG_SIZE_KB}k" \
  -ov \
  "$RW_DMG" >/dev/null

ATTACH_OUT="$(hdiutil attach -readwrite -noverify -noautoopen "$RW_DMG")"
DEVICE="$(echo "$ATTACH_OUT" | awk 'NR==1 {print $1}')"
MOUNT_DIR="$(echo "$ATTACH_OUT" | awk -F'\t' '/\/Volumes\// {print $NF; exit}')"

if [ -z "$MOUNT_DIR" ] || [ ! -d "$MOUNT_DIR" ]; then
  echo "Error: failed to determine mounted DMG path" >&2
  exit 1
fi

# Set custom volume icon when the bundle icon exists.
ICON_SRC="$APP_PATH/Contents/Resources/iconfile.icns"
if [ -f "$ICON_SRC" ]; then
  cp "$ICON_SRC" "$MOUNT_DIR/.VolumeIcon.icns"
  if command -v SetFile >/dev/null 2>&1; then
    SetFile -c icnC "$MOUNT_DIR/.VolumeIcon.icns" 2>/dev/null || true
    SetFile -a C "$MOUNT_DIR" 2>/dev/null || true
  fi
fi

# Best-effort Finder window layout polish (skipped safely on headless CI).
if [ "${SKIP_FINDER_LAYOUT:-0}" != "1" ] && pgrep -qx Finder 2>/dev/null; then
  osascript >/dev/null 2>&1 <<EOF || true
tell application "Finder"
  tell disk "$VOL_NAME"
    open
    set current view of container window to icon view
    set toolbar visible of container window to false
    set statusbar visible of container window to false
    set the bounds of container window to {200, 140, 740, 480}
    set viewOptions to the icon view options of container window
    set arrangement of viewOptions to not arranged
    set icon size of viewOptions to 96
    set position of item "$APP_NAME" of container window to {150, 165}
    set position of item "Applications" of container window to {390, 165}
    close
    open
    update without registering applications
    delay 1
    close
  end tell
end tell
EOF
fi

sync

# Detach with brief retry in case Spotlight/mds briefly inspects the volume.
DETACHED=0
for _ in 1 2 3 4 5; do
  if hdiutil detach "$DEVICE" -quiet 2>/dev/null; then
    DETACHED=1
    DEVICE=""
    break
  fi
  sleep 1
done
if [ "$DETACHED" -ne 1 ]; then
  hdiutil detach "$DEVICE" -force -quiet
  DEVICE=""
fi

mkdir -p "$(dirname "$OUTPUT_DMG")"
rm -f "$OUTPUT_DMG"
hdiutil convert "$RW_DMG" -format UDZO -imagekey zlib-level=9 -o "$OUTPUT_DMG" >/dev/null
hdiutil verify "$OUTPUT_DMG" >/dev/null

echo "Created verified DMG: $OUTPUT_DMG"
