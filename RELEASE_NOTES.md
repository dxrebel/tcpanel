Fix: channels split from one UDP input kept restarting (they stole packets from each other). Now one reader per input shares the packets with all channels. UDP input bitrate is shown.
