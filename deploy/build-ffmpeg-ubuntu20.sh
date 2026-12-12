#!/usr/bin/env bash
# Builds FFmpeg with NVENC/NVDEC and CUDA filters (scale_cuda, yadif_cuda,
# overlay_cuda) on Ubuntu 20.04. Result: /opt/tcpanel/ffmpeg/bin/ffmpeg
# Run as root. Takes 10-20 minutes.
set -euo pipefail
FFMPEG_VER=7.1.1
PREFIX=/opt/tcpanel/ffmpeg
SRC=/usr/local/src/tcpanel

. /etc/os-release
[ "$VERSION_ID" = "20.04" ] || echo "WARNING: written for Ubuntu 20.04, this is $VERSION_ID"

if ! command -v nvidia-smi >/dev/null; then
  echo ">> installing NVIDIA driver 535 (reboot needed afterwards, then run this script again)"
  apt-get update
  apt-get install -y nvidia-driver-535-server
  echo "Reboot now, then run this script again."; exit 0
fi
nvidia-smi -L
# pick nv-codec-headers that the installed driver supports
DRV=$(nvidia-smi --query-gpu=driver_version --format=csv,noheader | head -1 | cut -d. -f1)
if   [ "$DRV" -ge 530 ]; then NVHDR_VER=n12.1.14.0
elif [ "$DRV" -ge 520 ]; then NVHDR_VER=n12.0.16.1
elif [ "$DRV" -ge 470 ]; then NVHDR_VER=n11.1.5.3
else NVHDR_VER=n11.0.10.3; fi
echo ">> driver $DRV -> nv-codec-headers $NVHDR_VER"

apt-get install -y software-properties-common
add-apt-repository -y multiverse   # libfdk-aac lives here
apt-get update
apt-get install -y build-essential pkg-config git nasm yasm clang curl \
  libx264-dev libx265-dev libmp3lame-dev libfdk-aac-dev libfreetype6-dev libfontconfig1-dev libharfbuzz-dev \
  libsrt-dev libssl-dev libzvbi-dev fonts-dejavu-core

mkdir -p "$SRC" && cd "$SRC"
[ -d nv-codec-headers ] || git clone --depth 1 -b "$NVHDR_VER" https://github.com/FFmpeg/nv-codec-headers.git
make -C nv-codec-headers install PREFIX=/usr/local

[ -d "ffmpeg-$FFMPEG_VER" ] || curl -fsSL "https://ffmpeg.org/releases/ffmpeg-$FFMPEG_VER.tar.xz" | tar xJ
cd "ffmpeg-$FFMPEG_VER"
export PKG_CONFIG_PATH=/usr/local/lib/pkgconfig:${PKG_CONFIG_PATH:-}
./configure --prefix="$PREFIX" \
  --enable-gpl --enable-nonfree --enable-version3 \
  --enable-ffnvcodec --enable-cuda-llvm --enable-cuvid --enable-nvenc --enable-nvdec \
  --enable-libx264 --enable-libx265 --enable-libmp3lame --enable-libfdk-aac \
  --enable-libfreetype --enable-libfontconfig --enable-libharfbuzz --enable-libsrt --enable-openssl --enable-libzvbi \
  --disable-doc --disable-ffplay
make -j"$(nproc)"
make install

"$PREFIX/bin/ffmpeg" -hide_banner -filters | grep -E "scale_cuda|yadif_cuda|overlay_cuda| drawtext | delogo "
"$PREFIX/bin/ffmpeg" -hide_banner -encoders | grep -E "h264_nvenc|hevc_nvenc|libfdk_aac"
echo ">> done: $PREFIX/bin/ffmpeg"
systemctl is-active --quiet tcpanel-agent && systemctl restart tcpanel-agent && echo ">> tcpanel-agent restarted to use the new FFmpeg" || true
