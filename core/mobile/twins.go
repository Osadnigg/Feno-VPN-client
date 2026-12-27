// FenOsa · 2026-12-26 · GPL-3.0

package mobile

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Some providers have servers with a certificate that no authority has signed. Their links do not say how to tell it, but the whole
// configurations that the same address gives to Happ do. So a server from a link takes the place of its twin there.
//
// Others have servers that choose the best of many by themselves. A link has room for one address alone, and the one in it need not answer. The
// whole configuration of the same name has all of them.

const nameWithConfigs = "Happ/2.0"

// peer is what a server is recognised by: one address, asked for one name in one way, is one server.
type peer struct{ protocol, address, port, name, network string }

// tlsPeer tells which server it is when it is reached over ordinary TLS, and whether anything but the authorities is there to check it by.
func tlsPeer(server *Server) (at peer, checked, ok bool) {
	at = peer{protocol: server.Type, address: strings.ToLower(server.Address), port: fmt.Sprint(server.Port), network: "tcp"}
	var out map[string]any
	if server.Xray != nil {
		var list []map[string]any
		if json.Unmarshal(server.Xray, &list) != nil || len(list) == 0 {
			return at, false, false // a balancer has servers of its own
		}
		out = list[0]
		tls, _ := dig(out, "streamSettings", "tlsSettings").(map[string]any)
		if textOf(dig(out, "streamSettings", "security")) != "tls" {
			return at, false, false
		}
		at.name = strings.ToLower(textOf(tls["serverName"]))
		if network := textOf(dig(out, "streamSettings", "network")); network != "" && network != "raw" {
			at.network = network
		}
		insecure, _ := tls["allowInsecure"].(bool)
		return at, insecure || textOf(tls["pinnedPeerCertSha256"]) != "" || textOf(tls["verifyPeerCertByName"]) != "", true
	}
	if json.Unmarshal(server.Outbound, &out) != nil {
		return at, false, false
	}
	tls, _ := out["tls"].(map[string]any)
	if enabled, _ := tls["enabled"].(bool); !enabled || tls["reality"] != nil {
		return at, false, false
	}
	at.name = strings.ToLower(textOf(tls["server_name"]))
	if network := textOf(dig(out, "transport", "type")); network != "" {
		at.network = network
	}
	insecure, _ := tls["insecure"].(bool)
	return at, insecure, true
}

func lacksPins(servers []*Server) bool {
	for _, server := range servers {
		if _, checked, ok := tlsPeer(server); ok && !checked {
			return true
		}
	}
	return false
}

// mayStandForMany tells of a link whether the provider may mean more than its one address.
func mayStandForMany(server *Server) bool { return server.Type == "VLESS" && !server.JSON }

// choosesItself tells whether a server measures several and takes the best.
func choosesItself(server *Server) bool {
	var config struct {
		Routing struct {
			Balancers []struct {
				Strategy struct {
					Type string `json:"type"`
				} `json:"strategy"`
			} `json:"balancers"`
		} `json:"routing"`
	}
	if !server.JSON || json.Unmarshal(server.Xray, &config) != nil {
		return false // a list of outbounds has no balancer
	}
	for _, balancer := range config.Routing.Balancers {
		if kind := strings.ToLower(balancer.Strategy.Type); kind == "leastping" || kind == "leastload" {
			return true
		}
	}
	return false
}

// byName leaves out the names that more than one server has: nobody could tell which is meant.
func byName(servers []*Server) map[string]*Server {
	known := make(map[string]*Server)
	for _, server := range servers {
		name := strings.TrimSpace(server.Name)
		if _, repeated := known[name]; repeated || name == "" {
			server = nil
		}
		known[name] = server
	}
	return known
}

// completeByChoosers puts the servers that choose by themselves in the places of the links that stand for them.
func completeByChoosers(servers, twins []*Server) {
	links, choosers := byName(servers), byName(twins)
	for i, server := range servers {
		name := strings.TrimSpace(server.Name)
		if chooser := choosers[name]; links[name] != nil && mayStandForMany(server) && chooser != nil && choosesItself(chooser) {
			servers[i] = chooser
		}
	}
}

// completeByTwins leaves the name and the rules of a server as they are.
func completeByTwins(servers, twins []*Server) {
	known := make(map[peer]*Server)
	for _, twin := range twins {
		if at, checked, ok := tlsPeer(twin); ok && checked && twin.Xray != nil && known[at] == nil {
			known[at] = twin
		}
	}
	for _, server := range servers {
		at, checked, ok := tlsPeer(server)
		if twin := known[at]; ok && !checked && twin != nil {
			server.Outbound, server.Xray = nil, twin.Xray
		}
	}
}
