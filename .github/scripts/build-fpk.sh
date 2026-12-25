#!/usr/bin/env bash
set -euo pipefail

V="${1:?version required}"
LINUX_ASSETS="$(realpath "${2:?Linux artifact directory required}")"
OUTPUT="${3:?FPK output directory required}"
[[ "$V" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]
FNPACK_DIR="$HOME/.cache/fnpack/1.2.3"
FNPACK="$FNPACK_DIR/fnpack"
mkdir -p "$FNPACK_DIR" "$OUTPUT"
WORK="$(mktemp -d)"
DOWNLOAD=""
trap 'rm -rf "$WORK"; if [ -n "$DOWNLOAD" ]; then rm -f "$DOWNLOAD"; fi' EXIT

if [ ! -s "$FNPACK" ] || [ ! -x "$FNPACK" ]; then
  DOWNLOAD="$(mktemp "$FNPACK_DIR/fnpack.XXXXXX")"
  curl -fL --retry 5 --retry-all-errors --retry-delay 5 \
    --connect-timeout 15 --max-time 90 --retry-max-time 360 \
    "https://static2.fnnas.com/fnpack/fnpack-1.2.3-linux-amd64" -o "$DOWNLOAD"
  test -s "$DOWNLOAD"
  chmod +x "$DOWNLOAD"
  mv -f "$DOWNLOAD" "$FNPACK"
fi

mkdir -p "$WORK/packages"
for PAIR in amd64:x86 arm64:arm; do
  ARCH="${PAIR%%:*}"
  PLAT="${PAIR##*:}"
  FPK_DIR="$WORK/fpk_${PLAT}"
  cp -a deploy/fpk "$FPK_DIR"
  mkdir -p "$FPK_DIR/app/bin"
  tar -xzf "$LINUX_ASSETS/mooncast-v${V}-linux-${ARCH}.tar.gz" -C "$FPK_DIR/app/bin" mooncast
  chmod +x "$FPK_DIR/app/bin/mooncast" "$FPK_DIR/cmd/"*
  sed -i "s/^version=.*/version=${V}/" "$FPK_DIR/manifest"
  sed -i "s/^platform=.*/platform=${PLAT}/" "$FPK_DIR/manifest"
  (cd "$FPK_DIR" && "$FNPACK" build)
  test -s "$FPK_DIR/mooncast.fpk"
  mv "$FPK_DIR/mooncast.fpk" "$WORK/packages/mooncast_${V}_${PLAT}.fpk"
done

# Publish both architectures as one complete FPK artifact.
(cd "$WORK/packages" && sha256sum *.fpk > FPK-SHA256SUMS)
cp "$WORK/packages/"* "$OUTPUT/"
ls -lh "$OUTPUT/"
