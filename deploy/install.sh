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
if [ ! -x /opt/tcpanel/ffmpeg/bin/ffmpeg ]; then
  read -rp "Our own FFmpeg (NVENC + CUDA filters) is not built yet. Build now (15-20 min)? Y/n: " B
  if [[ ! "${B,,}" == n* ]]; then ./build-ffmpeg-ubuntu20.sh; else warn "skipped: channels will not start until FFmpeg is built"; fi
else
  say "FFmpeg found: /opt/tcpanel/ffmpeg/bin/ffmpeg"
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
install -m 644 tcpanel-agent.service /etc/systemd/system/tcpanel-agent.service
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

SHOW_IP=$BIND; [ "$SHOW_IP" = 0.0.0.0 ] && SHOW_IP=$(ip -4 route get 1.1.1.1 2>/dev/null | grep -oP 'src \K[0-9.]+' || hostname -I | awk '{print $1}')
echo
say "Done. Open:  http://$SHOW_IP:$PANEL_PORT/   user: $PUSER"
echo "   Change port/user/password later in the panel (Settings), or:"
echo "   sudo -u tcpanel tcpanel-agent set -panel 0.0.0.0:9000 && systemctl reload tcpanel-agent"
echo "   sudo -u tcpanel tcpanel-agent passwd && systemctl reload tcpanel-agent"
echo "   Logs: journalctl -u tcpanel-agent -f"
echo "   Updates from GitHub: sudo tcpanel-agent remote-setup"
