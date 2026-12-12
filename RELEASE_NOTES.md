UDP input and scan.
- Astra-style addresses work: udp://card@239.1.1.1:1234 and udp://card@<this server IP>:port. A wrong card name shows the cards this server has.
- No packets for 10 s during a scan -> clear message with the command to check who uses the port.
- Scan shows Live / Off (no data) for every channel and 'N channels: x live, y off'; only live ones are preselected.
- 10-second countdown while scanning (Split input and Probe).
- Bitrate and lost packets are measured correctly even when some channels are off air.
