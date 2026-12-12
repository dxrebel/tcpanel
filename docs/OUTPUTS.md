# Outputs (Flussonic list) and how tcpanel covers each one

The video is encoded once per variant. One FFmpeg `tee` output then writes the
same packets to every target, so adding outputs costs almost no GPU.

| Flussonic | tcpanel `type` | URL on the agent | How | Status |
| --- | --- | --- | --- | --- |
| HLS | `hls` | `/stream/<id>/index.m3u8` (ABR master when `variant: -1`) | FFmpeg HLS, .ts segments | Done, tested |
| M4S | `hls_fmp4`, `dash` | `/stream/<id>/fmp4/index.m3u8`, `/stream/<id>/dash/manifest.mpd` | fMP4 (.m4s) segments | Done, tested |
| DASH | `dash` | `/stream/<id>/dash/manifest.mpd` | FFmpeg DASH, one adaptation set for video, one for audio | Done, tested |
| MSS | `mss` | `/stream/<id>/mss/Manifest` | FFmpeg Smooth Streaming (H.264 + AAC only) | Done, tested |
| MPEG-TS | `http_ts`, `udp`, `srt`, `file` | `/stream/<id>/index.ts`, `/stream/<id>/<variant>/index.ts` | HTTP-TS fan-out in the agent; UDP/multicast with `ttl=1` and send-out card | Done, tested |
| RTMP | `rtmp` | push to `rtmp://server/app/key` | FLV push (H.264 + AAC) | Done |
| RTSP | `rtsp` | push to `rtsp://mediamtx:8554/name` | RTSP push over TCP | Done |
| SRT | `srt` | `srt://host:port?mode=caller` | MPEG-TS over SRT | Caller done. Listener: via MediaMTX (see below) |
| SHOUTCast | `icecast` | `icecast://source:pass@host:8000/mount` | MP3 or AAC (ADTS) audio | Done |
| JPEG | `jpeg` | `/stream/<id>/preview.jpg` | One frame every N seconds (also used for the panel thumbnails) | Done, tested |
| Embed | built in | `/stream/<id>/embed.html` | Small hls.js player page for an `<iframe>` | Done |
| API | built in | `/api/...` (token) | Status, start/stop/restart, command preview, scan, detect, log | Done |
| M4F | - | - | Flussonic's own format, only their player reads it | Replaced by LL-HLS / fMP4 |
| MSE-LD | - | - | Flussonic's own low-latency player | Replaced by WebRTC via MediaMTX (under 1 s) |

## Why some outputs go through MediaMTX
An SRT listener, an RTSP server and an RTMP server must wait for viewers to
connect. Inside FFmpeg that wait would stop the whole channel. So the agent
pushes one RTSP feed to MediaMTX (free, one binary) on the same server, and
MediaMTX serves RTSP, RTMP, SRT (listener), LL-HLS and WebRTC to viewers.

## When an output target is down
Every target has `onfail=ignore`: if an RTMP server is down, HLS, UDP and the
rest keep running (tested). The failed target comes back on the next channel
restart; a later version will retry only that target.

## API
All `/api` calls need `Authorization: Bearer <TCPANEL_TOKEN>`.

| Method | Path | Does |
| --- | --- | --- |
| GET | `/api/status` | GPUs (nvidia-smi) + every channel: state, GPU, fps, speed, restarts, errors |
| GET | `/api/streams/<id>/command` | Exact FFmpeg argument list + readable preview |
| GET | `/api/streams/<id>/log` | Last 200 lines from FFmpeg |
| POST | `/api/streams/<id>/start` / `stop` / `restart` | Control one channel |
| POST | `/api/detect` `{"url": "..."}` | Input type from the pasted address |
| POST | `/api/scan` `{"url": "udp://@239.1.1.10:1234", "nic": "10.10.1.2"}` | Every program (channel) inside the input |
