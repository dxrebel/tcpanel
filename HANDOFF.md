# IPTV Transcoder Panel: handoff notes

Paste this file into the new Claude chat (or Claude Code project) and say: "Continue this project from these notes."

## About the person
- Prefers replies in **Roman Urdu** (Urdu written in English letters) for this project.
- Wants Claude to do the work: write code, set up, deploy. The person should only give instructions and approve.
- Works from a phone a lot, so short answers with a clear next step are best.
- Date of these notes: 2026-12-12 (updated after version 1 of the agent).

## Goal
Build an own IPTV streaming panel (like XUI.one / Xtream-style, with more advanced features) plus a separate, professional **GPU transcoder panel** (CRM-style) that also takes the streams in and sends them out to servers.

Wishes for the wider IPTV panel (stated by the person):
- Admin panel and stream servers are separate, so an attack cannot reach the main panel or the origin servers. Server IPs can be changed.
- GPU transcoding, watch folder, EPG, fast zap time, load balancers, live 24/7, movies, series, catchup.
- More than 100,000 concurrent viewers in the future.
- Panel itself must be fast and hard to hack or steal.

## Hardware and environment
- Two GPUs on one server (confirmed with nvidia-smi): **GPU 0 = RTX 2070 SUPER** (Turing), **GPU 1 = GTX 1080 Ti** (Pascal). NVIDIA driver already installed.
- The same server already runs the **XUI panel** and **Cesbo Astra**; tcpanel must not touch their ports. XAccel uses http 80 / rtmp 18880, primary interface 195.62.32.188 (eno49).
- Several network cards. UDP goes card to card over **direct cables, no switch**, same network on both ends of a cable, multicast kept.
- Already uses XUI.one's transcoder with hardware acceleration, and wants to replace it with an own system.
- The input is **UDP multicast from FTA receivers**: one IP:port carries 15 to 50 channels (MPTS).
- Ubuntu version: **20.04** (answered).

## What the transcoder panel must do
1. Inputs of every kind: UDP, UDP multicast, RTP, TCP, HTTP/HTTPS (TS), HLS (M3U8), DASH (MPD), RTMP/RTMPS, SRT, RTSP, RIST, file, capture card (SDI/HDMI). The panel **detects the type itself** from what is pasted; unclear http links are checked by a scan.
2. **Scan** an input and list every channel (program) inside it, with video, audio and lost packets. The person ticks the ones to take.
3. For each ticked channel choose: the card to read from, the card to send out through, and the output IP and port (first address, then +1 on port or +1 on IP).
4. Four modes per channel:
   - Copy to copy (no re-encode, no GPU)
   - Video copy + audio change (only audio re-encoded, no GPU)
   - Full GPU transcode (several variants such as 1080p, 720p, 480p, 360p, H.264 or HEVC)
   - GPU transcode + logo (logo overlay on the GPU)
5. Audio: codec (AAC, AC3, MP3), bitrate, channels, track choice.
6. **Manual GPU choice per channel**: Auto, RTX 2070 SUPER (0), or GTX 1080 Ti (1).
7. Low latency (NVENC low-latency preset, no B-frames, short GOP). Zero latency is not possible, 1 to 3 seconds is a fair target.
8. Output formats: **all of the Flussonic list** (HLS, Embed, MSS, MPEG-TS, DASH, RTMP, RTSP, M4F, M4S, SHOUTcast, SRT, JPEG, MSE-LD, API). See docs/OUTPUTS.md for how each is covered.
9. Splitting an MPTS must not damage data: use copy mode, one shared reader, and count lost packets per channel.

## Decisions and advice given so far
- Language: **Go** for the panel backend and the transcoder agent (single binary, easy to supervise processes). **Rust** only for a possible high-traffic edge relay / token-auth layer. Transcoding itself is FFmpeg + NVENC, so language does not change its speed. For 100k viewers the real limit is bandwidth (about 400 Gbps at 4 Mbps each), so many edge servers or a CDN are needed.
- Architecture: panel (web UI + API + database) with an agent on every server. The agent runs FFmpeg processes, restarts them on a crash, reports status and GPU load, and picks the GPU the person chose.
- Build FFmpeg commands as an **argument list, never a shell string** (prevents command injection).
- Panel security: admin panel only behind VPN / Cloudflare Tunnel / IP allow-list, 2FA, argon2 password hashing, login rate limits, CSRF protection, mTLS or secret token between panel and agent, firewall closed by default, panel and stream servers on different networks, secrets in env files, backups, no cracked/nulled panels.
- NVENC session limit on GeForce cards: the plan must not depend on it. Copy and audio-only modes use no encoder session. A community driver patch exists on GitHub; it changes NVIDIA's driver, it is the person's own risk, and it breaks on driver updates. Build the panel to work with and without it.
- GPU filters: `scale_cuda` for resizing, `overlay_cuda` for the logo (needs an FFmpeg build with CUDA filters).
- MPTS splitting: scan with ffprobe (`-show_programs`), then take each program with `-map 0:p:<id> -c copy`. TSDuck is a good alternative for demuxing. One reader should receive the multicast and share it locally, because 50 FFmpeg processes should not each read the network stream.
- Multicast details: choose the card with `localaddr=` on the udp URL; set `ttl=1` on outputs; enlarge socket buffers (`fifo_size`, `buffer_size`, `overrun_nonfatal=1`, `net.core.rmem_max`); IGMP snooping is not needed on direct cables.
- Keeping IGMP/multicast out of the main network: block multicast and IGMP on the management card with the firewall, do not forward multicast between cards, TTL 1 on outputs, bind every stream to a named card.
- Example commands (preview only, the panel builds the real ones):
  - Copy: `ffmpeg -i <input> -c copy -f mpegts udp://<ip>:<port>?pkt_size=1316`
  - Audio change: `ffmpeg -i <input> -c:v copy -c:a aac -b:a 128k -f mpegts <output>`
  - GPU: `ffmpeg -hwaccel cuda -hwaccel_output_format cuda -hwaccel_device N -i <input> -vf scale_cuda=1280:720 -c:v h264_nvenc -gpu N -preset p3 -tune ll -bf 0 -b:v 3000k -c:a aac -b:a 128k <output>`
  - GPU + logo: add `-i logo.png -filter_complex "[0:v]scale_cuda=...[bg];[1:v]format=yuva420p,hwupload_cuda[lg];[bg][lg]overlay_cuda=x=main_w-overlay_w-24:y=24"`

## UI mockup (done, sample data only)
Built as a Claude Design canvas with 5 screens. Source files are in the `mockup` folder of the zip (`.dc.html` files plus `canvas.json`). The link of the original canvas works only in the first account, so ask the new Claude to rebuild it from these files, or use them as a written spec.

| File | Screen |
| --- | --- |
| Main.dc.html | Dashboard: GPU cards (encoder, core, memory), stream table, output servers, events |
| StreamEditor.dc.html | Add stream: one address box with auto-detected type, scan button, 4 modes, variants, GPU choice, audio, logo, output format, live FFmpeg preview |
| SplitInput.dc.html | Split one multicast stream into channels: scan list, select, read-from card, send-out card, output address numbering |
| Network.dc.html | Network cards table and 4 protection switches (multicast/IGMP blocked on main card, no forwarding, TTL 1, stream tied to card) |
| Profiles.dc.html | Variant profiles, logo library, audio presets |

Look: dark theme, green accent (#4ade80), Inter + Space Grotesk fonts, large touch targets. The person liked this design.

## Open questions (ask the person)
1. The person wrote "12 se 7 BCT" about resolutions and it was unclear. Probably a list of resolutions or bitrates. Ask again.
2. Which network card does the FTA receiver send multicast to, and is that card input-only?
3. Should every channel's output address be editable by hand later (yes in the real panel, not in the mockup)?
4. The person shared XAccel stream/profile screenshots and the Flussonic output list; all their fields are now in the data model. Any more panels to copy from?

## Next steps
1. Get answers to the open questions.
2. Build version 1 in Go: agent + FFmpeg command builder + GPU scheduler + channel supervisor (auto-restart) + scan/split of multicast streams.
3. Build the panel (API, database, login with 2FA, the screens above).
4. Test with the two GPUs, then deploy to the server and set up the firewall and network protection rules.
5. Later: the wider IPTV panel (users, packages, EPG, movies and series, catchup, load balancers, separate stream servers).

## Progress (2026-12-12)
- Version 1 of the Go agent is written and tested (CPU test with real FFmpeg; GPU path not yet run on the real cards).
- Data model copies every XAccel stream/profile field (video/audio encoders with + variants, preset, profile, level, fps, keyframe, deinterlace, pixel format, aspect, overlay image with x/y/opacity, overlay text, delogo, audio channels/sample rate/volume, subtitle map/copy, PID/service fields, colour, limits, EPG id, logo, offline video, outputs).
- Not done yet: timeshift/catchup, sleep/restart/stop schedules (fields exist), computer-vision delogo, memory limit, offline video, retrying one failed output, the web panel itself (login, 2FA, database, screens), TSDuck lost-packet counting in scan.
- Next: run deploy/build-ffmpeg-ubuntu20.sh on the server, then `tcpanel-agent -print <id>` and a first real channel on each GPU.

## Progress (2026-12-12, second step)
- Phase 1 focus: transcoder only.
- Added web panel with login (PBKDF2-SHA256), sessions, CSRF, login lock, Settings page (username, password, email, panel port, stream port, API token) like XAccel's Account/Server settings. Port changes apply without stopping channels.
- Added deploy/install.sh: asks panel IP, port (checks it is free; XUI/Astra ports listed), optional stream port, username, password; builds FFmpeg if missing; installs systemd service.
- CLI: `tcpanel-agent set|passwd|show` + `systemctl reload tcpanel-agent`.
- Next: person runs install.sh on the server; then build the stream editor and profile pages in the panel (today channels are edited in /etc/tcpanel/config.json).

## Progress (2026-12-12, third step: v3)
- The person wants the real panel to look and work like the 5-screen mockup (they sent Transcoder_Panel_UI.html). Done: sidebar layout, Dashboard, Streams, Add/Edit stream, Profiles/logos/audio, Split input, Network cards + protection, Logs, Settings.
- Channels are now edited in the panel and saved to /var/lib/tcpanel/config.json (seeded once from /etc/tcpanel/config.json). Saving a running channel restarts only that channel.
- Scan counts lost packets (MPEG-TS continuity errors) and bitrate per program by reading the input for 5 s.
- Network protection: tcpanel-netguard.path/.service (root) rebuild only the TCPANEL_IN/OUT/FWD iptables chains when the panel saves network.json.
- deploy/update.sh upgrades v2 -> v3 keeping settings (backup in /var/lib/tcpanel/backup-*).
- Not done yet: 2FA, one shared multicast reader for split channels (each channel joins the group itself today), edge/output servers concept, timeshift/catchup, schedules.

## Progress (2026-12-12, v4)
- Person asked: inputs like XAccel (Input #1/#2/#3 with the active one ticked, expandable row with CPU, memory, GPU DEC/SM/ENC, graphics memory, input and output stream lines). Done: click a row on Streams/Dashboard.
  - Stats: /proc/<pid>/stat + /io (CPU %, RSS, rchar/wchar as input/output traffic), nvidia-smi pmon per PID; FFmpeg now runs with -loglevel info and the start-up dump is parsed (HLS "Opening ..." noise filtered).
  - Editor: any number of inputs; failover after 3 quick failures to the next one.
- Person said the logo channel does not transcode. Added: logo file must exist (clear error), FFmpeg capability check at start (NVENC + scale_cuda/overlay_cuda/yadif_cuda + libfdk_aac); dashboard banner when missing; GPU channels fall back to CPU and libfdk_aac to aac when unsupported. Waiting for the real FFmpeg log from the server to find the exact cause.
- v5: the error box shows the real FFmpeg error lines instead of 'exit status N'.

## Progress (2026-12-12, v6): GitHub updates + diagnostics
- Person agreed: updates through GitHub with an Update button, a diagnostics tool, and Claude in Chrome so Claude can look at the panel.
- Panel page "Updates, diagnostics": running/newest version, Check for update, Install; diagnostics report (redacted) with Create / Download / Copy / Send to GitHub (as an issue).
- Root helper: `tcpanel-agent remote` via tcpanel-remote.path watching /var/lib/tcpanel/remote/request (panel only writes check/install/diag). Token + repo in /etc/tcpanel/update.env (root 0600) set by `sudo tcpanel-agent remote-setup`. Install checks the .sha256 of the release and that the binary prints the release tag on `version`, backs up the old binary to /var/lib/tcpanel-remote/backup, then restarts tcpanel-agent.
- Release format for Claude to publish: tag vN, assets `tcpanel-agent-linux-amd64` (built with -X main.version=vN) and `tcpanel-agent-linux-amd64.sha256`.
- Waiting for the person: connect GitHub in claude.ai, create a private repo, make a fine-grained token (that repo only: Contents read, Issues read+write), install Claude in Chrome.

## Progress (2026-12-12, v7/v8)
- Code lives in private repo dxrebel/tcpanel (branch main). Releases: `deploy/make-release.sh vN "notes"` pushes main + the `release` branch; .github/workflows/release.yml builds and publishes the release (this session cannot create releases or push tags directly; the person allowed the workflow route).
- v7 was published by hand by the person and installed through the panel's Update button: the update system works end to end, token OK.
- First diagnostics issue (#1) showed the "Star plus" error: `No such filter: 'drawtext'`. Our FFmpeg 7.1.1 build lacked libharfbuzz, which drawtext needs since FFmpeg 6.1. Server: Ubuntu 20.04.6, driver 535.230.02, GPU0 RTX 2070 SUPER, GPU1 GTX 1080 Ti (XUI uses ~11 NVENC sessions on it). Cards: enp129s0f0 192.168.22.39, enp129s0f1 103.76.111.178 (public).
- v8: caps detect drawtext/delogo; overlay text is skipped with a warning when drawtext is missing (channel keeps running); build script adds libharfbuzz-dev + --enable-libharfbuzz and restarts the agent after a rebuild.
- v9: "Star plus" root cause: input http://pak.atdloc.com:8000/play/a1hl?ts (clear MPEG-TS, H.264 Main 1080i, AC3+MP2) breaks NVDEC at start (no SPS/PPS until first IDR) -> "Impossible to convert between the formats ... Error reinitializing filters" -> "Could not open encoder before EOF". CPU decode + NVENC works (tested by the person). Fix: per-stream Decoder auto/gpu/cpu; auto switches the channel to CPU decode (format=nv12,hwupload_cuda, then yadif_cuda/scale_cuda/NVENC) after that error; resets after an edit. Error box prefers the line naming the cause. NVENC sessions are NOT limited (8 extra sessions opened on GPU0 next to 3 of XUI: driver already patched).
- v9 MISTAKE: released without the code (make-release.sh only committed VERSION). Script now refuses to release with uncommitted changes.
- v10: report #2 showed the real NVDEC error: `cuvidCreateDecoder failed -> CUDA_ERROR_INVALID_VALUE ... more than 32 (37) decode surfaces ... Using 16 threads`. Fix: `-threads 1` before -i and -extra_hw_frames 4 when decoding on GPU. Also contains the v9 features (Decoder auto/gpu/cpu with automatic CPU-decode fallback, cause-first error lines) and waits for the last stderr lines before reading the error.
- v10 confirmed working: Star plus Live on RTX 2070, 1.04x, CPU 7.9% (of ONE thread, like top).
- v11: dashboard CPU card (model, sockets/cores/threads, total %, 3-minute graph, per-thread bars, RAM, load) from /proc/stat; stream CPU % labelled "of 1 thread" with share of the whole server; input bitrate for TCP inputs from `ss -tinpH` bytes_received (rchar does not count sockets; UDP inputs still have no per-process counter); "Text on video" section per channel (stream-level overlay_text: text, 6 positions, size, colour, box); changing only the words writes overlay.txt and drawtext (reload=25) picks it up live without restart. Text still needs FFmpeg rebuilt with libharfbuzz on the server.
- v12: the "4.2-4.5 Mbps" the person saw was the INPUT bitrate (source 1080i ~4.3 Mbps). Now: table shows "in / out", output measured exactly from the HTTP-TS feeds (hub byte counters) or HLS/DASH file writes; details show the profile target (video+audio, plus 5-8% TS overhead). Tested: 720p 2200k + AAC 128k -> out 2486 kbps. CPU card: one coloured line per thread (80 colours, golden-angle hues) + thick white total, legend with hover highlight; per-thread bars kept.
- v13: XAccel-style grouped sidebar (SYSTEM, SERVER, STREAM, PROFILE, DVB, CAM, VOD, PROXY, CATEGORY, NGINX, FILE, USER, BOUQUET, PACKAGE, ACCOUNT, TOOLS, SETTINGS); DVB/CAM/VOD/PROXY/NGINX/FILE/USER/PACKAGE are "soon" pages describing phase 2. Editor "Stream N settings" block in XAccel order: ID, name, category (select), bouquets (chips), URL #1..n with Probe and gear (user agent, headers, proxy, timeout), read card, program, format flags, sleep schedule (HH:MM-HH:MM windows), timeshift (rolling HLS at /stream/<id>/timeshift/index.m3u8), restart/stop schedules (weekdays/hours/minutes, several each), direct source (302 to URL #1, no FFmpeg), on demand (first viewer starts, 60 s idle stops), rate emulation, enabled. Categories and Bouquets pages with CRUD (rename updates channels). Renaming/category/bouquet/schedule changes no longer restart channels (procKey). Tested: on-demand start + idle stop, direct redirect, timeshift playlist, category rename keeps pid.
- v14: the person scanned `udp://eno3@192.168.22.39:40309` (Cesbo Astra syntax; eno3 is not on this server, cards are enp129s0f0/1). ffcmd.ResolveUDP converts `udp://CARD@ADDR:PORT`, `udp://@ADDR:PORT`, `udp://ADDR:PORT` to FFmpeg form (@ = listen; multicast gets localaddr from the card; remote unicast IP -> listen on all cards), adds timeout (10 s scan, 15 s live) and names the real cards when the card is missing. Scan: per-program Live/Off (bytes seen during the measurement), summary "N channels: x live, y off", 10 s countdown in Split and Probe; only live programs preselected. Measuring now lists packets with ffprobe (short probing, wall-clock window for live, PID matching via the stderr dump, csv lines may carry side data) because the old muxing run failed when any program was off air. Tested with a 5-program MPTS (3 off) over UDP unicast: 2 live / 3 off, stable over 3 runs. Note: if XUI/Astra already listens on a unicast UDP port, only one program receives the packets; multicast avoids that.

## v15
- Split: "Output for the new channels" default (UDP / HTTP-TS / HLS / HTTP-TS + HLS) plus a per-channel Output select; UDP addresses are numbered only over UDP rows; UDP address/card fields hide when no row uses UDP.
- Split: tick boxes (header = select all, "Select live", "Select none") instead of On/Off toggles; editable channel name per row.
- Scan: channel names/provider read from the DVB SDT (internal/scan/sdt.go, PID 0x11, table 0x42, descriptor 0x48) when ffprobe gives none. Works for file, http and udp (multicast/unicast, RTP stripped).

## v16
- Fix: channels split from one *unicast* UDP input kept restarting. Linux gives each unicast packet to only one of the sockets bound with SO_REUSEADDR (the newest), so every FFmpeg starved the others, hit the 15 s timeout and restarted (reproduced: v15 restarts 5, in 0, speed 0.61x).
- New internal/udprelay: one reader per UDP/RTP input (host:port|card), copies packets to each channel over 127.0.0.1 (own port per channel, RTP header stripped). Supervisor sets Env.UDPIn per stream, Detach when the channel loop ends. Scan also reads through it (temporary negative id), so scanning doesn't steal packets from running channels.
- UDP input bitrate now shown (measured by the relay).
- Still true: if another program (XUI, Astra) binds the same unicast port, it can steal packets; use multicast then.

## v17
- Relay fix: unicast inputs share one socket whatever card was named (key = host:port; card only for multicast). v16 opened two sockets when one channel had udp://card@ip:port and another udp://@ip:port -> stealing again. Test: internal/udprelay/udprelay_test.go.
- Outputs: HTTP-type outputs (HTTP-TS, HLS, DASH, MSS, JPEG) get "Viewers come in through card" (Output.NIC). When set, only requests arriving on that card's IP (or loopback) are served (api.cardAllowed), and links show that IP. UDP keeps "Send out through card" (localaddr; Linux picks the card of the source IP for multicast).
- Split: "Inputs already in the panel" list (grouped by SourceKey: udp host:port ignoring card/query), Rescan/Edit buttons; after a scan, channels already added (same input+program, or same name) are marked "Already added · #id", left unticked; server skips them unless force=true and returns "skipped". Output card applies to HTTP outputs too. /api/config returns stream_listen.

## v18 — DVB tuners (no descrambling)
- internal/dvb: Linux DVB v5 ioctls (FE_SET_PROPERTY with dtv_property 76 bytes, legacy FE_READ_* stats, tone/voltage, DiSEqC 1.0 committed), demux pid 0x2000 -> dvr0 full transponder. Devices() lists /dev/dvb/adapter*, name via FE_GET_INFO, busy = RDWR open gives EBUSY (Astra). Peek() reads signal read-only (works on Astra's cards).
- model.Config.Adapters (dvb://<adapter id> as stream source). udprelay.AttachReader shares one tuner between channels; Reset on settings change; a dead reader is dropped and reopened.
- API /api/dvb (devices + adapters + stats), POST/PUT/DELETE /api/dvb/adapters, POST /api/dvb/test (tune 8 s, lock + S/Q + kbps). Scan of dvb:// goes through the relay.
- scan.ReadInfo: PAT/PMT/SDT, scrambled programs (TSC bits on ES packets) and CA descriptors; UI shows "Scrambled", split does not select them.
- CAM/softcam menu removed: user asked for NewCAMd/OSCam with a third-party Tata Play share; declined (card sharing, no redistribution rights). Do not add descrambling.
- Not tested on real hardware yet (sandbox has no tuner). First test: adapter 12 (TBS 6909, free in Astra), 12000 H 32720 DVB-S2, universal LNB.

## v19
- DVB page stuck on "Loading...": /api/dvb probed 32 tuners inline (RDWR open, FE_GET_INFO, /proc fd walk, Peek). Now dvb.Monitor probes in the background every 3 s (2 s limit per tuner, a stuck tuner is skipped and marked "driver slow"), API answers from the snapshot instantly; editor fills the tuner list when the first round is ready.

## v20 — never touch tuners from the panel process
- v18/v19 on the real server: opening tuner devices (RDWR probe, FE_GET_INFO, FE_READ_* on TBS 6909/6904 while Astra uses other tuners of the card) hung the agent inside the driver; v19 probed at start every 3 s -> agent stuck, systemd stop timed out (SIGKILL could not end it) -> panel down. User rolled back to v18 from /var/lib/tcpanel-remote/backup.
- Now: dvb.List() only reads /dev/dvb and /sys (no open, no ioctl). No busy detection, no signal of Astra's tuners.
- All tuning runs in a child process `tcpanel-agent dvb-tune stream|test '<tune json>'` (Setpgid, Pdeathsig): TS on stdout, JSON status lines on stderr. Test has a 20 s limit, then the child is killed/abandoned. Manager.DVBStatus(aid) keeps the last status for the UI.
- Never add device probing back into the main process.
- Server state 2026-12-12: v18 agent (pid 2558318, zombie) and v19 agent (pid 2857798, D state in dvb_device_open) are stuck in the TBS driver (mxl58x/tbsecp3, dvb_frontend_release / dvb_device_open hung-task traces). They stay in the cgroup, so every stop waits for the timeouts; only a reboot clears them. Unit now has TimeoutStopSec=20 (needs install or drop-in on the server).
- Advice given: keep tuning in Astra (stable) and feed the panel by UDP; test panel tuning only on a TBS card with no tuner used by Astra.

## v21 — Astra-style channel detail in scan
- scan.ReadInfo now also reads each program's PMT: video/audio/other PIDs with codec (stream_type + AC-3/teletext/subtitle descriptors), ISO-639 language (desc 0x0A), and CA_system_id list (desc 0x09). PMT rebuilt per section (was appending duplicates). scan.Program gains CAS []string (hex) and PMT *ProgInfo.
- Split channel rows get a "details" expander showing PNR, free/encrypted/scrambled, CAS: 0x.., VPID, APID+lang — like Astra's scan list.
- CAM: declined again (incl. "tell me how / link a separate panel to descramble"); not providing the method. Only legitimate tuner + scan + info display built.

## v22 — faster restart/update
- Shutdown closed channels one by one then slept a fixed 2 s → every update/restart paused that long even with no stuck process. Now: close listeners first (frees ports at once), stop all channels in parallel, wait at most 3 s. Combined with the TimeoutStopSec=20 drop-in, a normal update is a ~2-3 s channel blip.
- Long outages earlier were the stuck TBS driver processes (dvb_device_open); cleared only by the reboot the user did.

## v23 — safe live tuner monitoring (Astra-aware)
- dvb-probe subcommand: opens each adapter O_RDONLY for signal/lock; only if NOT locked does it try O_RDWR to tell free vs busy (never opens Astra's locked tuners read-write, so Astra is undisturbed). Runs as a short-lived CHILD (Setpgid/Pdeathsig, 8 s limit). dvb.ProbeAll abandons a hung child.
- api dvbProbe monitor: polls every 10 s in the child; after ONE hang it sets probe_stalled and STOPS (never piles up stuck children). /api/dvb devices now carry state (free|busy|panel|unknown) + signal; UI shows "Free / Used by Astra / Panel", signal S/Q, and a banner if the driver stalled.
- Device table "Add" hidden for busy tuners. Signal of Astra's cards shown read-only.

## v24 — tuner has its own scan page (separated from Input/Split)
- User complaint: DVB scan reused the Input/Split (MPTS) page, mixing the two. Now "Scan channels" on an adapter opens #/dvb/<id>/scan — the tuner's OWN page: Signal card (live S/Q/lock/kbps, polls /api/dvb while scanning), "How to send the channels out" (output default + per-channel override + card + UDP addressing), and the channel list with tick boxes, editable names and Astra-style details (PNR/CAS/VPID/APID). "Add N channels" creates them from dvb://<id>.
- Split page (#/split) is now only for UDP/HTTP MPTS inputs; its "inputs already in the panel" list hides dvb:// sources. OUTS and detailLines hoisted to module scope (shared).
- adapter editor Save now goes to the tuner scan page.

## v25 — tuner model + Available/Taken grouping
- Probe child now reads FE_GET_INFO name (O_RDONLY, already open) -> real model "TurboSight TBS 6904/6909 DVB-S/S2". Device view uses it.
- Adapter dropdown grouped <optgroup> Available / Taken (do not pick), each option labelled with model + "used by Astra"/"in the panel". select() helper now supports ["group",label,opts].
- Device table signal column shows S/Q/ber/unc/LOCK.

## v26 — fix tuner probe (was timing out) + model from sysfs
- v25 probe opened 32 tuners sequentially in one 8 s child → never finished → no model, all "Available". Now RunProbe probes all adapters CONCURRENTLY and prints whatever answered within 4 s (partial OK); ProbeAll returns ok on partial so a few hung tuners don't blank the UI.
- Probe is now READ-ONLY only (no O_RDWR). Busy = frontend is locked (Astra tuned it) or EBUSY; Free = opens read-only and not locked. Avoids the write-open/close path that hangs the TBS driver and cannot disturb Astra.
- Model also read from /sys/.../subsystem_device (TBS 6904/6909) with no device open, so the model shows even if the probe stalls.
- Caveat: if read-only open also hangs on this TBS driver, probe stalls (banner shown, panel safe) and busy/free can't be read; model still shows from sysfs. User's Astra already lists which adapters are taken (0,1,4,5,6,7,...).

## 1.27 — version scheme 1.xx; reveal tuner PCI ids
- Version numbering switched to 1.xx (user request). Update compares tag != current (string), so the jump from v26 to 1.27 works.
- List(): model from sysfs subsystem id -> "TBS 6904/6909"; if unknown, Name shows "DVB tuner [subvendor:subdevice]" so the raw id is visible in the UI and can be mapped. Reads subsystem_vendor/subsystem_device/device.
- Still open: on this TBS driver, reading Astra's busy tuners may hang even read-only; then the probe stalls (banner) and busy/free is unknown, but the model now shows from sysfs. Need one dump of /sys/class/dvb/dvbN.frontend0/device/{subsystem_vendor,subsystem_device} to confirm mapping.

## 1.28 — DVB scan returned nothing (lock timing) + selected list
- Bug: tuner locks in ~7-8 s but scan started ffprobe immediately, reading an empty stream before lock → 0 programs. Fix: scanInput for dvb:// waits (up to 15 s) for DVBStatus lock AND relay kbps>0 before scanning, and uses >=8 s scan duration. Clear 502 if locked but no data.
- Tuner scan page: a "Will be saved (N)" table shows the selected channels (name, PNR, output, address) with Remove, before Save — only ticked channels are created.

## 1.30 — DVB scan without ffprobe (ffprobe got killed on live stream)
- Real error was "ffprobe: signal: killed": ffprobe -show_programs on the never-ending live UDP relay hung until the 25 s timeout. 
- New scan.RunReader reads the TS itself (openTS + PAT/PMT/SDT parse, bytes-per-PID for kbps) for `seconds` and always terminates. scanInput uses it for dvb:// instead of scan.Run. Gives program number, SDT name/provider, video/audio codec+language, kbps, live, scrambled, CAS, PMT detail. Test: internal/scan RunReaderFile.
- The second ReadInfo pass is skipped for dvb:// (RunReader already fills everything).

## 1.31 — delete a tuner together with its channels
- dvbDelete: without force, returns 409 {channels:[{id,name}], needs_force:true} listing the channels that use the adapter. With ?force=1, stops and removes those channels and the adapter in one UpdateConfig. UI delAdapter() asks to confirm, lists the channels, then re-calls with force=1.

## 1.33 — Restart button; running vs installed mismatch
- Server showed "Running version: dev" while on-disk was 1.32 and update_available=false (so Install was greyed) and the Delete feature was missing: the running PROCESS was a stale dev build, on-disk BinPath was 1.32. Fix for user: systemctl restart tcpanel-agent.
- Added remote "restart" action (allowed word -> systemctl restart tcpanel-agent) and a "Restart panel" button on the Updates page. When status.current (on-disk) != running, a note tells the user to Restart to run the installed version.

## 1.34 — Split (Read UDP) defaults to HTTP-TS output
- User: read a UDP/multicast input, list its programs, output each as HTTP by default (UDP still an option). Changed pageSplit default st.out "udp" -> "http_ts". Backend: empty program Output now defaults to http_ts (not udp); anyUDP/address numbering only counts explicit udp. The DVB scan page already defaulted to udp; left as is unless asked.

## 1.37 — fix old ffmpeg: -stats_period only on FFmpeg >= 4.3
- Second server had a distro ffmpeg (<4.3) -> "Unrecognized option 'stats_period'" -> every channel restart-looped. caps.go detects version; Env.StatsPeriod gates the "-stats_period 5" flag; supervisor sets it from Probe. Older ffmpeg now works for copy/CPU.

## 1.38 — installer upgrade-in-place
- Re-running install.sh on an existing install now detects it and offers "Upgrade in place": keeps settings.json (port, login), config, logos; only swaps the binary + units (preserving the -ffmpeg path from the old service) and restarts. No re-asking port/user/pass; no "port 8899 used by tcpanel-agent" rejection. Decline -> fresh setup, and the service is stopped first so the port frees.
- Panel self-update (Updates page) already preserved config; this covers the manual re-install path too.

## 1.39 — HLS flags for old ffmpeg
- Old distro ffmpeg (<4.3) rejected hls_flags independent_segments / temp_file ("Unable to parse option value"). hlsFlags(modern,extra) now uses only delete_segments on old ffmpeg, adds independent_segments+temp_file (and program_date_time for timeshift) on modern. Gated by env.StatsPeriod. The mp3/0-channel "could not find codec parameters" line is a harmless probe warning (that junk stream is not mapped; copy maps v:0,a:0).

## 1.40 — fix copy mapping: 2 videos / no audio on MPTS program
- Server (old ffmpeg) copy of one MPTS program gave 2 video streams and no audio: ffmpeg mis-handled -map 0:p:N:v:0 / 0:p:N:a:0 (mapped all program videos, dropped audio). Fix: for plain copy of a program (Program>0, default maps), map the whole program (-map 0:p:N); the per-output tee select (v:0,a for TS, v:0,a:0 for HLS) trims to one video + audio. Verified: a 2-video program -> output 1 video + 1 audio with audio kept. Also lowers CPU (only one video copied). Transcode and audio-change paths unchanged.

## 1.41 — audio track picker (silent-first-track) 
- Channel plays but no sound = its first audio track is silent/broken (e.g. the "mp3 0 channels" junk track ordered first). Added Stream.AudioTrack (0=all, N=Nth 1-based) wired into every output select via audSpec(). Editor has an "Audio track" dropdown (All / Track 1..6). Verified a:1 selects the 2nd audio. muxdelay/muxpreload are NOT valid tee-slave options (rejected) — not used.
- "Slightly slow" over HLS/HTTP-TS in VLC is usually VLC network caching (~1s); HTTP-TS has less latency than HLS.

## 1.42 — copy by PID (fixes 2x speed / A/V drift / audio on 2-video programs)
- Root cause of 2x speed + slow/no-audio: some programs (e.g. ARYZindagi 5001) have TWO video PIDs. Whole-program copy (1.40) mapped both; ffmpeg processed 2 videos -> speed ~2x and broken A/V timing; tee select then dropped audio in some cases.
- Fix: scan stores each program's VideoPID + AudioPIDs (model.Stream, sent by split/DVB-scan UI). Copy now maps by PID: 0:#0x<video> + 0:#0x<chosen audio> -> exactly one video + one audio, works on every ffmpeg. AudioTrack picks which audio PID (chosenAudioPID); audSpec stops re-filtering when byPID. Fallback (no stored PID) still uses whole-program.
- Existing channels have no stored PIDs -> delete and re-add via Split scan to get the fix.
