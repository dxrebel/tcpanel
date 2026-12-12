package ffcmd

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// ResolveUDP turns the UDP/RTP addresses people paste into one FFmpeg reads:
//
//	udp://eno3@239.1.1.1:1234        Astra style: card name @ multicast group
//	udp://eno3@192.168.22.39:40309   Astra style: card name @ this server's IP (unicast)
//	udp://@239.1.1.1:1234            FFmpeg style
//	udp://239.1.1.1:1234 / udp://:1234
//
// It returns the FFmpeg URL (always "@host:port" = listen) with buffer
// options, and the card IP to use (from the card name, or nic).
func ResolveUDP(src, nic string, timeoutSec int) (string, string, error) {
	scheme, rest, ok := strings.Cut(src, "://")
	if !ok {
		return "", "", fmt.Errorf("not a udp:// address")
	}
	hostpart, query, _ := strings.Cut(rest, "?")
	var addr string
	if before, after, found := strings.Cut(hostpart, "@"); found {
		addr = after
		if before != "" && net.ParseIP(before) == nil { // Astra: card name before @
			ip, err := cardIPv4(before)
			if err != nil {
				return "", "", err
			}
			if nic == "" {
				nic = ip
			}
		}
	} else {
		addr = hostpart
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("address %q: use udp://239.1.1.1:1234 or udp://card@239.1.1.1:1234", src)
	}
	ip := net.ParseIP(host)
	if host != "" && ip == nil {
		return "", "", fmt.Errorf("address %q: %q is not an IP address", src, host)
	}
	bind := host
	if ip != nil && !ip.IsMulticast() && !isLocalIP(ip) {
		bind = "" // a remote sender's IP: listen on all cards of this server
	}
	opts := []string{"fifo_size=1000000", "overrun_nonfatal=1", "buffer_size=8388608", "reuse=1"}
	if timeoutSec > 0 {
		opts = append(opts, fmt.Sprintf("timeout=%d", timeoutSec*1000000))
	}
	if nic != "" && ip != nil && ip.IsMulticast() && !strings.Contains(query, "localaddr=") {
		opts = append(opts, "localaddr="+nic)
	}
	if query != "" {
		opts = append([]string{query}, opts...)
	}
	return fmt.Sprintf("%s://@%s?%s", scheme, net.JoinHostPort(bind, port), strings.Join(opts, "&")), nic, nil
}

func cardIPv4(name string) (string, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return "", fmt.Errorf("network card %q is not on this server (cards here: %s)", name, strings.Join(cardNames(), ", "))
	}
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.String(), nil
		}
	}
	return "", fmt.Errorf("network card %q has no IPv4 address", name)
}

func cardNames() []string {
	ifs, _ := net.Interfaces()
	var out []string
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback == 0 {
			out = append(out, i.Name)
		}
	}
	sort.Strings(out)
	return out
}

func isLocalIP(ip net.IP) bool {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}
