// FenOsa · 2026-12-26 · GPL-3.0

package mobile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTwinsBringPins(t *testing.T) {
	const (
		user = "11111111-2222-3333-4444-555555555555"
		pin  = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	)
	links := strings.Join([]string{
		"vless://" + user + "@own.example:443?type=ws&path=%2Fa&security=tls&sni=name.example#Own certificate",
		"vless://" + user + "@own.example:443?type=xhttp&path=%2Fa&security=tls&sni=name.example#Another way in",
		"vless://" + user + "@plain.example:443?type=tcp&security=tls&sni=plain.example#Authority",
		"vless://" + user + "@own.example:443?type=tcp&security=reality&pbk=Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw&sni=name.example#Reality",
	}, "\n")
	config := func(host, network, pin string) object {
		tls := object{"serverName": strings.Replace(host, "own.", "name.", 1)}
		if pin != "" {
			tls["pinnedPeerCertSha256"] = pin
		}
		return object{"remarks": "whole " + host, "outbounds": []object{{"tag": "proxy", "protocol": "vless",
			"settings":       object{"vnext": []object{{"address": host, "port": 443, "users": []object{{"id": user, "encryption": "none"}}}}},
			"streamSettings": object{"network": network, "security": "tls", "tlsSettings": tls}}}}
	}
	configs := mustJSON([]object{config("own.example", "ws", pin), config("plain.example", "tcp", "")})

	var asked []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.UserAgent()+" "+r.Header.Get("x-hwid"))
		if strings.HasPrefix(r.UserAgent(), "Happ/") {
			_, _ = w.Write(configs)
			return
		}
		_, _ = w.Write([]byte(links))
	}))
	defer provider.Close()

	got := answer{document: &document{}}
	text := NewEngine(nil).FetchSubscription(provider.URL, `{"User-Agent":"FenOsa/1.3.0","x-hwid":"abc"}`, false)
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if want := []string{"FenOsa/1.3.0 abc", "Happ/2.0 abc"}; strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Errorf("asked as %q instead of %q", asked, want)
	}
	if len(got.Servers) != 4 {
		t.Fatalf("%d servers instead of 4: %s", len(got.Servers), text)
	}
	for i, want := range []struct {
		name     string
		isPinned bool
	}{{"Own certificate", true}, {"Another way in", false}, {"Authority", false}, {"Reality", false}} {
		server := got.Servers[i]
		if pinned := strings.Contains(string(server.Xray), pin); server.Name != want.name || pinned != want.isPinned {
			t.Errorf("%q: pinned %v instead of %q: %v", server.Name, pinned, want.name, want.isPinned)
		}
		if (server.Outbound != nil) == (server.Xray != nil) {
			t.Errorf("%q has to have one way out: %s", server.Name, mustJSON(server))
		}
	}

}

// A provider gives a link with one silent address for a server that chooses the best of many, and the whole choice to Happ alone.
func TestChoosersReplaceTheirLinks(t *testing.T) {
	const user = "11111111-2222-3333-4444-555555555555"
	link := func(host, name string) string {
		return "vless://" + user + "@" + host + ":443?type=tcp&security=reality&pbk=Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw&sni=name.example#" + url.PathEscape(name)
	}
	config := func(name, strategy string, hosts ...string) object {
		var outbounds []object
		for i, host := range hosts {
			outbounds = append(outbounds, object{"tag": "proxy" + strings.Repeat("+", i), "protocol": "vless",
				"settings":       object{"vnext": []object{{"address": host, "port": 443, "users": []object{{"id": user, "encryption": "none"}}}}},
				"streamSettings": object{"network": "tcp", "security": "reality", "realitySettings": object{"serverName": "name.example", "publicKey": "Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw"}}})
		}
		return object{"remarks": name, "outbounds": append(outbounds, object{"tag": "direct", "protocol": "freedom"}),
			"routing": object{
				"balancers": []object{{"tag": "best", "selector": []string{"proxy"}, "fallbackTag": "proxy", "strategy": object{"type": strategy}}},
				"rules":     []object{{"type": "field", "domain": []string{"domain:home.example"}, "outboundTag": "direct"}, {"type": "field", "network": "tcp,udp", "balancerTag": "best"}},
			},
			"burstObservatory": object{"subjectSelector": []string{"proxy"}, "pingConfig": object{"destination": "https://probe.example/generate_204"}}}
	}
	const auto = "🇪🇺 ⚡️ Best of all"
	links := []string{link("silent.example", auto), link("one.example", "🇫🇮 Finland"), link("two.example", "Twice"), link("three.example", "Twice"), link("four.example", "Alone")}
	configs := []object{
		config(auto, "leastPing", "one.example", "two.example"), config("🇫🇮 Finland", "random", "one.example", "one.example"),
		config("Twice", "leastPing", "two.example", "three.example"),
	}
	asked, isRefused := 0, false
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		switch isHapp := strings.HasPrefix(r.UserAgent(), "Happ/"); {
		case isHapp && isRefused:
			w.WriteHeader(http.StatusBadGateway)
		case isHapp:
			_, _ = w.Write(mustJSON(configs))
		default:
			_, _ = w.Write([]byte(strings.Join(links, "\n")))
		}
	}))
	defer provider.Close()
	fetch := func() []*Server {
		t.Helper()
		got := answer{document: &document{}}
		text := NewEngine(nil).FetchSubscription(provider.URL, `{"User-Agent":"FenOsa/1.5.1"}`, false)
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.Error != "" || len(got.Servers) != len(links) || asked != 2 {
			t.Fatalf("%v, asked %d times: %s", err, asked, text)
		}
		asked = 0
		return got.Servers
	}

	servers := fetch()
	first := servers[0]
	if text := string(first.Xray); first.Name != auto || !first.JSON || first.Outbound != nil || strings.Contains(text, "silent.example") ||
		!strings.Contains(text, "one.example") || !strings.Contains(text, "two.example") || !strings.Contains(text, "burstObservatory") || len(first.Rules) != 1 {
		t.Errorf("the server that chooses by itself came as %s", mustJSON(first))
	}
	for _, server := range servers[1:] {
		if server.JSON {
			t.Errorf("%q was replaced: %s", server.Name, mustJSON(server))
		}
	}

	isRefused = true
	if first = fetch()[0]; first.JSON || first.Address != "silent.example" {
		t.Errorf("without a second answer the link has to stay: %s", mustJSON(first))
	}
}
