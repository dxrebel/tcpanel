Fix for 'No such filter: drawtext' (Star plus).
- Channels with Overlay text keep running when FFmpeg has no drawtext; the dashboard shows a warning.
- FFmpeg build script now includes libharfbuzz, so a rebuild brings Overlay text back.
- Diagnostics report shows drawtext/delogo support.
