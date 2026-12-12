#!/usr/bin/env bash
# Update an installed tcpanel to this version. Keeps login, ports, channels.
#   sudo ./update.sh
set -euo pipefail
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] || { echo "run as root: sudo ./update.sh"; exit 1; }
[ -f /var/lib/tcpanel/settings.json ] || { echo "tcpanel is not installed yet: run ./install.sh"; exit 1; }
echo ">> backup to /var/lib/tcpanel/backup-$(date +%Y%m%d-%H%M%S)"
B=/var/lib/tcpanel/backup-$(date +%Y%m%d-%H%M%S); mkdir -p "$B"
cp -a /var/lib/tcpanel/settings.json "$B/"; cp -a /usr/local/bin/tcpanel-agent "$B/" 2>/dev/null || true
[ -f /var/lib/tcpanel/config.json ] && cp -a /var/lib/tcpanel/config.json "$B/"
[ -f /etc/tcpanel/config.json ] && cp -a /etc/tcpanel/config.json "$B/etc-config.json"
install -d -o tcpanel -g tcpanel -m 750 /var/lib/tcpanel/logos
# first update from v2: the panel now saves channels in /var/lib/tcpanel/config.json
if [ ! -f /var/lib/tcpanel/config.json ] && [ -f /etc/tcpanel/config.json ]; then
  install -m 640 -o tcpanel -g tcpanel /etc/tcpanel/config.json /var/lib/tcpanel/config.json
fi
install -m 755 tcpanel-agent /usr/local/bin/tcpanel-agent
install -m 644 tcpanel-agent.service /etc/systemd/system/tcpanel-agent.service
install -m 644 tcpanel-netguard.service /etc/systemd/system/tcpanel-netguard.service
install -m 644 tcpanel-netguard.path /etc/systemd/system/tcpanel-netguard.path
install -m 644 tcpanel-remote.service /etc/systemd/system/tcpanel-remote.service
install -m 644 tcpanel-remote.path /etc/systemd/system/tcpanel-remote.path
install -d -o tcpanel -g tcpanel -m 750 /var/lib/tcpanel/remote
install -d -o root -g root -m 755 /var/lib/tcpanel-remote
install -m 644 99-tcpanel.conf /etc/sysctl.d/99-tcpanel.conf
sysctl -q -p /etc/sysctl.d/99-tcpanel.conf || true
systemctl daemon-reload
systemctl enable --now tcpanel-netguard.path >/dev/null
systemctl enable --now tcpanel-remote.path >/dev/null
systemctl enable tcpanel-netguard.service >/dev/null
systemctl restart tcpanel-agent
sleep 2
systemctl is-active --quiet tcpanel-agent && echo ">> updated, panel is running" || { journalctl -u tcpanel-agent -n 30 --no-pager; exit 1; }
sudo -u tcpanel /usr/local/bin/tcpanel-agent show | head -2
echo ">> version: $(/usr/local/bin/tcpanel-agent version)"
[ -f /etc/tcpanel/update.env ] || echo ">> next: sudo tcpanel-agent remote-setup   (GitHub repo + token, for the Update button)"
