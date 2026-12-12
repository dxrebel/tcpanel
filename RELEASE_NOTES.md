Dashboard CPU card and live text.
- CPU card: model, sockets/cores/threads, total %, live graph (3 minutes), one bar per thread, RAM and load.
- Stream CPU % is 'of one thread' (like top); details show the share of the whole server.
- Bitrate now works for HTTP/HLS/RTMP inputs (was 0 kbps).
- New 'Text on video' section per channel: text, 6 positions, size, colour, dark box. Changing only the words updates the running channel live, no restart. Needs FFmpeg with drawtext (rebuild with libharfbuzz).
