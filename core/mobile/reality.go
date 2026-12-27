// FenOsa · 2026-12-27 · GPL-3.0

package mobile

import (
	"encoding/json"
	"strings"
)

// Over REALITY a client says which version of Xray it is, and a provider may let in only the recent ones ("minClientVer"). sing-box always
// says 1.8.2. Such a server then answers like the site that it hides behind: "reality verification failed". So Xray itself goes to these
// servers, which is also what computers do, see src/configs/common/XrayChoice.cpp.
//
// The app keeps a server as it was read, and the way is chosen when it is used: the lists that a phone has saved need no update for it.

// throughXray returns the server itself when nothing has to change.
func throughXray(server *Server) *Server {
	if server == nil || len(server.Xray) > 0 || len(server.Outbound) == 0 {
		return server
	}
	var from map[string]any
	if json.Unmarshal(server.Outbound, &from) != nil {
		return server
	}
	outbound := realityOutbound(from)
	if outbound == nil {
		return server
	}
	other := *server
	other.Outbound, other.Xray = nil, mustJSON([]any{outbound})
	return &other
}

func allThroughXray(servers []*Server) []*Server {
	others := make([]*Server, len(servers))
	for i, server := range servers {
		others[i] = throughXray(server)
	}
	return others
}

// realityOutbound writes an outbound of sing-box the way Xray wants it. It returns nil when that is not over REALITY, and when it has a
// setting that Xray would lose.
func realityOutbound(from object) object {
	tls, _ := from["tls"].(map[string]any)
	reality, _ := tls["reality"].(map[string]any)
	if tls["enabled"] != true || reality["enabled"] != true {
		return nil
	}
	if !hasOnly(from, "type", "tag", "server", "server_port", "uuid", "flow", "packet_encoding", "password", "security", "tls", "transport") ||
		!hasOnly(tls, "enabled", "server_name", "insecure", "alpn", "utls", "reality") || !hasOnly(reality, "enabled", "public_key", "short_id") ||
		textOf(from["packet_encoding"]) == "packetaddr" {
		return nil
	}
	s := stream{
		network: "tcp", security: "reality", sni: textOf(tls["server_name"]), publicKey: textOf(reality["public_key"]),
		shortID: textOf(reality["short_id"]), fingerprint: textOf(dig(tls, "utls", "fingerprint")),
	}
	// sing-box has several names for Chrome, and an empty one stands for it too.
	if s.fingerprint == "" || strings.HasPrefix(s.fingerprint, "chrome") {
		s.fingerprint = "chrome"
	}
	if transport, found := from["transport"].(map[string]any); found {
		// Of the transports of sing-box, Xray has only this one over REALITY.
		if transport["type"] != "grpc" || !hasOnly(transport, "type", "service_name") {
			return nil
		}
		s.network, s.service = "grpc", textOf(transport["service_name"])
	}
	address := textOf(from["server"])
	settings := object{"address": address, "port": numberOf(from["server_port"])}
	protocol := textOf(from["type"])
	switch protocol {
	case "vless":
		settings["id"], settings["encryption"] = from["uuid"], "none"
		if flow := textOf(from["flow"]); flow != "" {
			// Without this ending Xray refuses QUIC to port 443, which sing-box carries. The server does not get to see it.
			settings["flow"] = strings.TrimSuffix(flow, "-udp443") + "-udp443"
		}
	case "vmess":
		settings["id"], settings["security"] = from["uuid"], from["security"]
	case "trojan":
		settings["password"] = from["password"]
	default:
		return nil
	}
	return object{"tag": proxyTag, "protocol": protocol, "settings": settings, "streamSettings": s.xrayStream(address)}
}

func hasOnly(from map[string]any, keys ...string) bool {
	known := 0
	for _, key := range keys {
		if _, found := from[key]; found {
			known++
		}
	}
	return known == len(from)
}
