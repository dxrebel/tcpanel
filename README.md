# tcpanel: GPU transcoder agent (version 1)

Go agent that runs one FFmpeg process per channel on the transcoder server.
Settings follow the XAccel stream and profile screens; outputs follow the
Flussonic list (see `docs/OUTPUTS.md`).

## What works now
- Inputs: UDP / multicast (with read-from card), RTP, HTTP-TS, HLS, DASH, RTMP, SRT, RTSP, RIST, file, capture card. Type is detected from the pasted address.
- MPTS split: `program: 101` takes one channel out of a multicast with 15-50 channels.
- Modes: copy, video copy + audio change, GPU transcode, GPU transcode + logo.
- Profiles with several variants (the `+` button in XAccel): 1080p/720p/480p ... from one decode.
- GPU per channel: `auto`, `0`, `1`, `cpu`. Auto picks the card with fewest channels.
- Logo (opacity, `W-w` style position), overlay text, delogo, deinterlace, frame rate, GOP, preset, profile, level, colour settings, aspect.
- Audio: several encoders, channels, sample rate, volume. Subtitle copy.
- MPEG-TS service id, name, provider, type, PMT/start PID.
- Supervisor: auto-restart with backoff, failover to URL #2, restart when too slow or too many errors.
- Web panel (design from the Claude Design mockup, all screens working):
  - Dashboard: live streams, input/output traffic, alerts, GPU cards (encoder, core, memory, temperature, sessions, streams assigned), stream table with filters and search, output cards, recent events.
  - Add/edit stream: address with auto-detected type, backup source, read-from card, scan (programs, lost packets), 4 modes, variants, codec, GPU per channel, speed profile, audio, logo (library, position, size, opacity), outputs (all formats), advanced XAccel fields, live "What will happen" + FFmpeg command.
  - Profiles, logos and audio presets.
  - Split input: scan an MPTS, pick channels, port+1 or IP+1 numbering, read/send cards, create N channels.
  - Network cards: roles, labels, live traffic, 4 protection switches, firewall rules (own chains, applied by tcpanel-netguard).
  - Logs and events, Settings (username, password, ports, API token).
- HTTP API, HTTP-TS fan-out, HLS/DASH/MSS/JPEG file serving, embed player.

## Files
```
cmd/agent            main program
internal/ffcmd       FFmpeg command builder + GPU choice  (tests run real FFmpeg)
internal/supervisor  runs and restarts channels
internal/httpts      MPEG-TS over HTTP
internal/api         HTTP API, login, settings, stream outputs
internal/settings    login/ports/token file (/var/lib/tcpanel/settings.json)
internal/auth        sessions, login lock
internal/web         panel pages (embedded in the binary)
internal/detect      input type detection
examples/config.json your ten1 hd stream + Hd_720 profile, ABR and copy examples
deploy/              install.sh (asks port/user/password), FFmpeg build, systemd, sysctl, ready binary
```

## Install on the server (Ubuntu 20.04)
```
cd tcpanel/deploy
sudo ./install.sh        # first time
sudo ./update.sh         # already installed: keeps login, ports and channels
```
The installer shows the GPUs and the ports already in use (XUI, Astra ...),
then asks: panel IP, panel port, optional separate stream port, username,
password. It offers to build FFmpeg (NVENC + CUDA filters) if missing.

Change later in the panel (Settings page), or on the server:
```
sudo -u tcpanel tcpanel-agent set -panel 0.0.0.0:9000     # new port
sudo -u tcpanel tcpanel-agent passwd                      # new password
sudo -u tcpanel tcpanel-agent show                        # port, user, API token
systemctl reload tcpanel-agent                            # apply; channels keep running
```
Show the command for one channel without running it:
```
tcpanel-agent -config /etc/tcpanel/config.json -print 1
```

## GPU numbers on this server
`nvidia-smi -L`: GPU 0 = RTX 2070 SUPER (Turing), GPU 1 = GTX 1080 Ti (Pascal).
The agent sets `CUDA_DEVICE_ORDER=PCI_BUS_ID`, so `gpu: "0"` / `"1"` in the
config mean the same cards. The 2070 SUPER has the newer encoder (better
quality per bitrate, HEVC with B-frames): give it the HD/HEVC channels.

## Panel security
- Login with username + password (PBKDF2-SHA256, 600,000 rounds), session cookie (HttpOnly, SameSite=Strict), CSRF token on every change.
- 5 wrong logins from one IP: locked for 15 minutes.
- Changing username, password or ports needs the current password; a password change logs everyone out.
- API for scripts: `Authorization: Bearer <API token>` (Settings page, "New token").
- Bind the panel to the management card's IP and allow only your own IP in the firewall.

## Notes
- `libfdk_aac` (as in XAccel) is built in, but plain `aac` is fine too.
- Overlay text and delogo run on the CPU: the frame goes down from the GPU and back. Logo-only stays on the GPU.
- Ubuntu 20.04 standard support ended in 2025; it works, but plan a move to 22.04/24.04.
