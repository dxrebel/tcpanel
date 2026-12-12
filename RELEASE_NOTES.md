Real fix for Star plus (v9 was released without its code, sorry).
- GPU decoding now uses 1 decoder thread: fixes 'cuvidCreateDecoder failed ... more than 32 decode surfaces' that broke NVDEC on 1080i inputs.
- Per-channel Decoder Auto / GPU / CPU (Edit > Advanced > Input); Auto switches a channel to CPU decode + GPU encode if GPU decoding still fails.
- Error box shows the line with the real cause first.
- Stream details show where the video is decoded.
