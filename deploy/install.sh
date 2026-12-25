#!/usr/bin/env bash
# tcpanel installer (Ubuntu 20.04). Run as root from the unpacked folder:
#   sudo ./install.sh
# Asks for panel IP/port, stream port, username and password.
# Safe next to XUI / Astra: it only uses ports you choose and checks they are free.
set -euo pipefail
cd "$(dirname "$0")"
G='\033[1;32m'; Y='\033[1;33m'; R='\033[1;31m'; N='\033[0m'
say(){ echo -e "${G}>>${N} $*"; }
warn(){ echo -e "${Y}!!${N} $*"; }
die(){ echo -e "${R}xx${N} $*"; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root: sudo ./install.sh"
. /etc/os-release; say "System: $PRETTY_NAME"
[ -f tcpanel-agent ] || die "tcpanel-agent binary not found next to install.sh"

# The agent binary is statically linked (no glibc dependency), so the SAME
# binary runs on Ubuntu 18.04, 20.04, 22.04 and 24.04. We detect the version
# only to pick the right packages and to know if the NVENC build is supported.
UBU="${VERSION_ID:-}"
case "$UBU" in
  18.04|20.04|22.04|24.04) say "Detected Ubuntu $UBU (supported)";;
  "") warn "Could not read the OS version; assuming a Debian/Ubuntu-like system";;
  *) warn "Ubuntu $UBU is not one we test (18/20/22/24). The static binary should still run; system ffmpeg will be used.";;
esac
if ldd tcpanel-agent 2>&1 | grep -q "not a dynamic executable"; then
  say "Agent binary: static (runs on 18/20/22/24)"
else
  warn "Agent binary is NOT static; it may not run on a different Ubuntu version than it was built on"
fi

# ---------- upgrade in place (keep old port / user / password / config) ----------
if [ -f /var/lib/tcpanel/settings.json ] && [ -f /etc/systemd/system/tcpanel-agent.service ]; then
  echo; say "An existing tcpanel install was found."
  read -rp "Upgrade in place and KEEP the current port, login and config? Y/n: " UPG
  if [[ ! "${UPG,,}" == n* ]]; then
    # keep the ffmpeg path the running service already uses; else detect
    OLDFF=$(grep -oP '\-ffmpeg \K[^ ]+' /etc/systemd/system/tcpanel-agent.service || true)
    OLDFP=$(grep -oP '\-ffprobe \K[^ ]+' /etc/systemd/system/tcpanel-agent.service || true)
    if [ -n "$OLDFF" ]; then FFMPEG_BIN="$OLDFF"; FFPROBE_BIN="${OLDFP:-$(command -v ffprobe)}"
    elif [ -x /opt/tcpanel/ffmpeg/bin/ffmpeg ]; then FFMPEG_BIN=/opt/tcpanel/ffmpeg/bin/ffmpeg; FFPROBE_BIN=/opt/tcpanel/ffmpeg/bin/ffprobe
    else FFMPEG_BIN=$(command -v ffmpeg); FFPROBE_BIN=$(command -v ffprobe); fi
    say "Keeping config; FFmpeg: ${FFMPEG_BIN:-system}"
    install -m 755 tcpanel-agent /usr/local/bin/tcpanel-agent
    install -m 644 99-tcpanel.conf /etc/sysctl.d/99-tcpanel.conf; sysctl -q -p /etc/sysctl.d/99-tcpanel.conf || true
    if [ -n "$FFMPEG_BIN" ]; then
      sed "s#^ExecStart=.*#ExecStart=/usr/local/bin/tcpanel-agent run -config /var/lib/tcpanel/config.json -seed /etc/tcpanel/config.json -settings /var/lib/tcpanel/settings.json -ffmpeg $FFMPEG_BIN -ffprobe $FFPROBE_BIN#" tcpanel-agent.service > /etc/systemd/system/tcpanel-agent.service
    else
      install -m 644 tcpanel-agent.service /etc/systemd/system/tcpanel-agent.service
    fi
    chmod 644 /etc/systemd/system/tcpanel-agent.service
    for u in tcpanel-netguard.service tcpanel-netguard.path tcpanel-remote.service tcpanel-remote.path; do install -m 644 "$u" /etc/systemd/system/"$u"; done
    systemctl daemon-reload
    systemctl restart tcpanel-agent
    sleep 2
    systemctl is-active --quiet tcpanel-agent || { journalctl -u tcpanel-agent -n 30 --no-pager; die "service did not start after upgrade"; }
    V=$(/usr/local/bin/tcpanel-agent version 2>/dev/null)
    PORT=$(grep -oP '"panel_listen"\s*:\s*"[^"]*:\K[0-9]+' /var/lib/tcpanel/settings.json | head -1)
    say "Upgraded to $V. Port, login and config kept (panel port ${PORT:-unchanged})."
    echo "   Updates: $( [ -f /etc/tcpanel/update.env ] && echo 'already set up (use the panel Updates page)' || echo 'run sudo tcpanel-agent remote-setup' )"
    exit 0
  fi
  warn "Doing a fresh setup. The service will be stopped so its port frees up."
  systemctl stop tcpanel-agent 2>/dev/null || true
fi

# ---------- GPUs ----------
if command -v nvidia-smi >/dev/null; then
  say "GPUs (driver $(nvidia-smi --query-gpu=driver_version --format=csv,noheader | head -1)):"
  CUDA_DEVICE_ORDER=PCI_BUS_ID nvidia-smi -L | sed 's/ (UUID.*//;s/^/   /'
else
  warn "nvidia-smi not found: GPU transcoding will not work until the NVIDIA driver is installed"
fi

# ---------- other panels on this server ----------
pgrep -f -a "xui|xtream" >/dev/null 2>&1 && warn "XUI found on this server: its ports stay untouched"
pgrep -x astra >/dev/null 2>&1 && warn "Cesbo Astra found on this server: its ports stay untouched"
say "TCP ports already in use here:"
ss -ltnH | awk '{print $4}' | sed 's/.*://' | sort -n | uniq | tr '\n' ' ' | fold -w 76 | sed 's/^/   /'; echo

port_used(){ ss -ltnH "( sport = :$1 )" | grep -q .; }
first_free(){ local p=$1; while port_used "$p"; do p=$((p+1)); done; echo "$p"; }
ask_port(){ # $1 prompt, $2 default
  local p
  while true; do
    read -rp "$1 [$2]: " p; p=${p:-$2}
    [[ "$p" =~ ^[0-9]+$ ]] && [ "$p" -ge 1 ] && [ "$p" -le 65535 ] || { warn "1-65535 only" >&2; continue; }
    port_used "$p" && { warn "port $p is used by: $(ss -ltnpH "( sport = :$p )" | grep -o 'users:(("[^"]*' | cut -d'"' -f2 | head -1)" >&2; continue; }
    echo "$p"; return
  done
}

# ---------- questions ----------
echo; say "This server's IPv4 addresses:"
ip -4 -o addr show | awk '{print "   " $4 "  (" $2 ")"}'
echo "   Tip: use the management card's IP, not 0.0.0.0, so the panel is not on every card."
while true; do
  read -rp "Panel IP to listen on [0.0.0.0 = all cards]: " BIND; BIND=${BIND:-0.0.0.0}
  [ "$BIND" = 0.0.0.0 ] || ip -4 -o addr show | grep -q " ${BIND}/" && break
  warn "$BIND is not an address of this server"
done
PANEL_PORT=$(ask_port "Panel port (web panel + API)" "$(first_free 8899)")
read -rp "Separate port for stream outputs (HLS/HTTP-TS)? y/N: " SEP
STREAM=""
if [[ "${SEP,,}" == y* ]]; then
  read -rp "Stream IP [0.0.0.0]: " SBIND; SBIND=${SBIND:-0.0.0.0}
  while true; do
    SP=$(ask_port "Stream port" "$(first_free $((PANEL_PORT+1)))")
    [ "$SP" != "$PANEL_PORT" ] && break; warn "must differ from the panel port"
  done
  STREAM="$SBIND:$SP"
fi
while true; do
  read -rp "Panel username [admin]: " PUSER; PUSER=${PUSER:-admin}
  [[ "$PUSER" =~ ^[A-Za-z0-9_.-]{3,32}$ ]] && break; warn "3-32 letters, digits, _ . -"
done
while true; do
  read -rsp "Panel password (min 10 chars): " P1; echo
  read -rsp "Repeat password: " P2; echo
  [ "$P1" = "$P2" ] || { warn "passwords differ"; continue; }
  [ "${#P1}" -ge 10 ] || { warn "too short"; continue; }
  break
done

# ---------- FFmpeg ----------
# The panel needs an ffmpeg. For GPU transcode you want our NVENC+CUDA build;
# for a copy / CPU test (reading UDP and passing it through) the system ffmpeg
# is enough, so a test server does not have to wait 15-20 min for the build.
FFMPEG_BIN=""; FFPROBE_BIN=""
if [ -x /opt/tcpanel/ffmpeg/bin/ffmpeg ]; then
  FFMPEG_BIN=/opt/tcpanel/ffmpeg/bin/ffmpeg; FFPROBE_BIN=/opt/tcpanel/ffmpeg/bin/ffprobe
  say "FFmpeg found: $FFMPEG_BIN (NVENC build)"
else
  echo; warn "Our NVENC FFmpeg is not built on this server."
  echo "   1) Build it now (15-20 min) - needed for GPU transcode"
  echo "   2) Use the system ffmpeg - fine for copy / CPU test (no GPU transcode)"
  read -rp "Choose [2]: " FM; FM=${FM:-2}
  if [ "$FM" = 1 ]; then
    [ "$UBU" = 20.04 ] || warn "The NVENC build script is written for Ubuntu 20.04; on $UBU it may need changes. For a copy/CPU test, choose 2 instead."
    ./build-ffmpeg-ubuntu20.sh
    FFMPEG_BIN=/opt/tcpanel/ffmpeg/bin/ffmpeg; FFPROBE_BIN=/opt/tcpanel/ffmpeg/bin/ffprobe
  else
    command -v ffmpeg >/dev/null || { say "Installing system ffmpeg"; apt-get update -qq && apt-get install -y ffmpeg; }
    FFMPEG_BIN=$(command -v ffmpeg); FFPROBE_BIN=$(command -v ffprobe)
    [ -n "$FFMPEG_BIN" ] || die "ffmpeg not found and could not be installed"
    warn "Using system ffmpeg ($FFMPEG_BIN): copy and CPU work; GPU transcode will not."
  fi
fi

# ---------- install ----------
say "Installing"
id tcpanel >/dev/null 2>&1 || useradd --system --home /var/lib/tcpanel --shell /usr/sbin/nologin tcpanel
usermod -aG video tcpanel
install -d -o tcpanel -g tcpanel -m 750 /var/lib/tcpanel /var/lib/tcpanel/logos
install -d -m 750 -o root -g tcpanel /etc/tcpanel
install -m 755 tcpanel-agent /usr/local/bin/tcpanel-agent
[ -f /etc/tcpanel/config.json ] || install -m 640 -o root -g tcpanel config.json /etc/tcpanel/config.json
install -m 644 99-tcpanel.conf /etc/sysctl.d/99-tcpanel.conf
sysctl -q -p /etc/sysctl.d/99-tcpanel.conf || warn "some network settings could not be applied (see above)"
sed "s#^ExecStart=.*#& -ffmpeg $FFMPEG_BIN -ffprobe $FFPROBE_BIN#" tcpanel-agent.service > /etc/systemd/system/tcpanel-agent.service
chmod 644 /etc/systemd/system/tcpanel-agent.service
install -m 644 tcpanel-netguard.service /etc/systemd/system/tcpanel-netguard.service
install -m 644 tcpanel-netguard.path /etc/systemd/system/tcpanel-netguard.path
install -m 644 tcpanel-remote.service /etc/systemd/system/tcpanel-remote.service
install -m 644 tcpanel-remote.path /etc/systemd/system/tcpanel-remote.path
install -d -o tcpanel -g tcpanel -m 750 /var/lib/tcpanel/remote
install -d -o root -g root -m 755 /var/lib/tcpanel-remote

# password goes through stdin, never on the command line (ps would show it)
sudo -u tcpanel /usr/local/bin/tcpanel-agent init -force -settings /var/lib/tcpanel/settings.json \
  -panel "$BIND:$PANEL_PORT" -stream "$STREAM" -user "$PUSER" <<<"$P1"
unset P1 P2

# ---------- firewall (only if ufw is active) ----------
if command -v ufw >/dev/null && ufw status | grep -q "Status: active"; then
  read -rp "ufw is active. Your own IP to allow for the panel (empty = allow all): " MYIP
  if [ -n "$MYIP" ]; then ufw allow from "$MYIP" to any port "$PANEL_PORT" proto tcp; else ufw allow "$PANEL_PORT/tcp"; fi
  [ -n "$STREAM" ] && ufw allow "${STREAM##*:}/tcp"
fi

systemctl daemon-reload
systemctl enable --now tcpanel-netguard.path
systemctl enable --now tcpanel-remote.path
systemctl enable tcpanel-netguard.service
systemctl enable --now tcpanel-agent
sleep 2
systemctl is-active --quiet tcpanel-agent || { journalctl -u tcpanel-agent -n 30 --no-pager; die "service did not start"; }

# ---------- updates from GitHub (so the panel's Update button works) ----------
if [ -f /etc/tcpanel/update.env ]; then
  say "Auto-updates already set up."
else
  echo; say "Auto-updates: the panel can pull new releases from your private GitHub repo."
  read -rp "Set this up now? (needs the repo and a read-only token) Y/n: " U
  if [[ ! "${U,,}" == n* ]]; then
    read -rp "GitHub repo [${TCPANEL_REPO:-dxrebel/tcpanel}]: " REPO; REPO=${REPO:-${TCPANEL_REPO:-dxrebel/tcpanel}}
    # remote-setup asks for the token on its own (hidden); it never appears on screen or in this script
    if /usr/local/bin/tcpanel-agent remote-setup -repo "$REPO"; then
      say "Updates set up. The panel's Updates page will now show new releases."
    else
      warn "Updates setup did not finish. You can run it later: sudo tcpanel-agent remote-setup"
    fi
  else
    warn "Skipped. Later: sudo tcpanel-agent remote-setup"
  fi
fi

SHOW_IP=$BIND; [ "$SHOW_IP" = 0.0.0.0 ] && SHOW_IP=$(ip -4 route get 1.1.1.1 2>/dev/null | grep -oP 'src \K[0-9.]+' || hostname -I | awk '{print $1}')
echo
say "Done. Open:  http://$SHOW_IP:$PANEL_PORT/   user: $PUSER"
echo "   Change port/user/password later in the panel (Settings), or:"
echo "   sudo -u tcpanel tcpanel-agent set -panel 0.0.0.0:9000 && systemctl reload tcpanel-agent"
echo "   sudo -u tcpanel tcpanel-agent passwd && systemctl reload tcpanel-agent"
echo "   Logs: journalctl -u tcpanel-agent -f"
echo "   Updates from GitHub: sudo tcpanel-agent remote-setup"
