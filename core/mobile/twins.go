// FenOsa · 2026-12-26 · GPL-3.0

package mobile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Some providers have servers with a certificate that no authority has signed. Their links do not say how to tell it, but the whole
// configurations that the same address gives to Happ do. So a server from a link takes the place of its twin there.
//
// Others have servers that choose the best of many by themselves. A link has room for one address alone, and the one in it need not answer. The
// whole configuration of the same name has all of them.
//
// Whatever else a link may lack: a server goes to the app together with the words that the provider has for it in another app. When the server
// does not answer, the app tries those.

// peer is what a server is recognised by: one address, asked for one name in one way, is one server.
type peer struct{ protocol, address, port, name, network, path, host string }

// wayIn sets what tells apart servers behind one address: of tcp nothing.
func (p *peer) wayIn(network, path, host string) {
	switch network {
	case "", "raw", "tcp", "hysteria":
		return
	case "splithttp":
		network = "xhttp"
	}
	path, _, _ = strings.Cut(path, "?") // Xray has the early data there
	p.network, p.path = network, strings.Trim(path, "/")
	if p.host = strings.ToLower(host); p.host == "" {
		p.host = p.name
	}
}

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
		network := textOf(dig(out, "streamSettings", "network"))
		way, _ := dig(out, "streamSettings", map[string]string{"http": "httpSettings", "h2": "httpSettings", "splithttp": "splithttpSettings"}[network]).(map[string]any)
		if way == nil {
			way, _ = dig(out, "streamSettings", network+"Settings").(map[string]any)
		}
		at.wayIn(network, firstText(way["path"], way["serviceName"]), firstText(way["host"], dig(way, "headers", "Host")))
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
	way, _ := out["transport"].(map[string]any)
	at.wayIn(textOf(way["type"]), firstText(way["path"], way["service_name"]), firstText(way["host"], dig(way, "headers", "Host")))
	insecure, _ := tls["insecure"].(bool)
	return at, insecure || tls["certificate_sha256"] != nil, true
}

func firstText(values ...any) string {
	for _, value := range values {
		if texts := textsOf(value); len(texts) > 0 && texts[0] != "" {
			return texts[0]
		}
	}
	return ""
}

// isFromLink tells whether the provider may know more about a server than it has said.
func isFromLink(server *Server) bool { return !server.JSON }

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

func nameKey(server *Server) string {
	return strings.ToLower(strings.Join(strings.Fields(server.Name), " "))
}

// byName leaves out the names that more than one server has: nobody could tell which is meant.
func byName(servers []*Server) map[string]*Server {
	known := make(map[string]*Server)
	for _, server := range servers {
		name := nameKey(server)
		if _, repeated := known[name]; repeated || name == "" {
			server = nil
		}
		known[name] = server
	}
	return known
}

// completeByName gives each link the words that the provider has for the same server in the app from. Where they mean a server that chooses by
// itself, they come first.
func completeByName(servers, twins []*Server, from string) {
	links, others := byName(servers), byName(twins)
	for i, server := range servers {
		name := nameKey(server)
		if links[name] == nil || others[name] == nil || !isFromLink(server) {
			continue
		}
		link, other := *server, *others[name]
		if bytes.Equal(link.Outbound, other.Outbound) && bytes.Equal(link.Endpoint, other.Endpoint) && bytes.Equal(link.Xray, other.Xray) {
			continue
		}
		other.Name, other.From = link.Name, from
		if choosesItself(&other) {
			other.Other = &link
			servers[i] = &other
		} else {
			server.Other = &other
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
