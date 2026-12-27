// FenOsa · 2026-12-28 · GPL-3.0

package mobile

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// reachTime is how long a server has for taking a plain connection.
const reachTime = 4 * time.Second

// asking keeps a long list of silent servers from being asked all at once.
var asking = make(chan struct{}, 6)

// reason says why a server is silent, as far as a phone can find out: whether its network reaches the server at all, or the server is there and
// refuses. The same server may well answer over another network.
func reason(platform Platform, server *Server, problem error) string {
	asking <- struct{}{}
	defer func() { <-asking }()
	details := " (" + problem.Error() + ")"
	if server.Address == "" || server.Port == 0 || isOverUDP(server) || choosesItself(server) {
		return "проверка не прошла" + details
	}
	ctx, cancel := context.WithTimeout(context.Background(), reachTime)
	defer cancel()
	addresses := addressesOf(ctx, platform, server.Address)
	if len(addresses) == 0 {
		return "эта сеть не знает его адреса" + details
	}
	for _, address := range addresses {
		conn, err := (&net.Dialer{Timeout: reachTime / time.Duration(len(addresses))}).DialContext(ctx, "tcp", net.JoinHostPort(address.String(), strconv.Itoa(server.Port)))
		if err == nil {
			_ = conn.Close()
			return "адрес доступен, но сервер не пропускает" + details
		}
	}
	return "его адрес недоступен в этой сети" + details
}

func addressesOf(ctx context.Context, platform Platform, host string) []netip.Addr {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address}
	}
	if platform == nil {
		addresses, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		return addresses
	}
	var addresses []netip.Addr
	for _, family := range []int32{4, 6} {
		text, _ := platform.Lookup(family, host)
		addresses = append(addresses, addressesIn(text)...)
	}
	return addresses[:min(len(addresses), 3)]
}

// isOverUDP tells about the servers that never take a plain connection.
func isOverUDP(server *Server) bool {
	if slices.Contains([]string{"Hysteria", "Hysteria2", "TUIC", "WireGuard"}, server.Type) {
		return true
	}
	var outbounds []map[string]any
	return json.Unmarshal(server.Xray, &outbounds) == nil && len(outbounds) > 0 &&
		slices.Contains([]string{"kcp", "mkcp", "quic", "hysteria"}, textOf(dig(outbounds[0], "streamSettings", "network")))
}
