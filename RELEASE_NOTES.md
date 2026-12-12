Fix for Star plus ('Could not open encoder before EOF').
- New per-channel Decoder: Auto / GPU / CPU (Edit > Advanced > Input).
- Auto: when an input breaks GPU decoding ('Impossible to convert between the formats'), the channel switches by itself to CPU decode + GPU encode (one upload per frame; deinterlace, scale and NVENC stay on the GPU).
- The error box shows the line with the real cause first.
- Stream details show where the video is decoded (GPU/CPU).
