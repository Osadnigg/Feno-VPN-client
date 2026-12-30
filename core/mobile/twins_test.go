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
		"vless://" + user + "@own.example:443?type=ws&path=%2Fb&security=tls&sni=name.example#Another place",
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
			"streamSettings": object{"network": network, "security": "tls", "tlsSettings": tls, "wsSettings": object{"path": "/a?ed=2048"}}}}}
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
	text := NewEngine(nil).FetchSubscription(provider.URL, `{"User-Agent":"FenOsa/1.3.0","x-hwid":"abc"}`, "", false)
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if want := []string{"FenOsa/1.3.0 abc", "Happ/2.0 abc"}; strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Errorf("asked as %q instead of %q", asked, want)
	}
	if len(got.Servers) != 5 {
		t.Fatalf("%d servers instead of 5: %s", len(got.Servers), text)
	}
	for i, want := range []struct {
		name     string
		isPinned bool
	}{{"Own certificate", true}, {"Another way in", false}, {"Another place", false}, {"Authority", false}, {"Reality", false}} {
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
	var asked []string
	served := "Happ" // the app that gets whole configurations
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app, _, _ := strings.Cut(r.UserAgent(), "/")
		asked = append(asked, app)
		switch {
		case app == served:
			_, _ = w.Write(mustJSON(configs))
		case app != "FenOsa":
			w.WriteHeader(http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(strings.Join(links, "\n")))
		}
	}))
	defer provider.Close()
	fetch := func(want string) answer {
		t.Helper()
		got := answer{document: &document{}}
		text := NewEngine(nil).FetchSubscription(provider.URL, `{"User-Agent":"FenOsa/1.5.1"}`, "", false)
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.Error != "" || len(got.Servers) != len(links) || strings.Join(asked, " ") != want {
			t.Fatalf("%v, asked as %v: %s", err, asked, text)
		}
		asked = nil
		return got
	}

	got := fetch("FenOsa Happ")
	servers, first := got.Servers, got.Servers[0]
	if text := string(first.Xray); first.Name != auto || !first.JSON || first.Outbound != nil || strings.Contains(text, "silent.example") ||
		!strings.Contains(text, "one.example") || !strings.Contains(text, "two.example") || !strings.Contains(text, "burstObservatory") || len(first.Rules) != 1 {
		t.Errorf("the server that chooses by itself came as %s", mustJSON(first))
	}
	if first.From != "Happ/2.0" || first.Other == nil || first.Other.From != "" || first.Other.Address != "silent.example" || got.IsAlone {
		t.Errorf("the link of that server has to come along: %s", mustJSON(first))
	}
	for _, server := range servers[1:] {
		if server.JSON || server.From != "" {
			t.Errorf("%q was replaced: %s", server.Name, mustJSON(server))
		}
		// The app tries the other words when the server does not answer. Two servers of one name cannot be told apart.
		if hasOther := server.Other != nil; hasOther != (server.Name == "🇫🇮 Finland") || hasOther && (server.Other.From != "Happ/2.0" || !server.Other.JSON || server.Other.Other != nil) {
			t.Errorf("%q: %s", server.Name, mustJSON(server.Other))
		}
	}

	served = "INCY"
	if first = fetch("FenOsa Happ INCY").Servers[0]; !first.JSON || first.From != "INCY/2.1.0" {
		t.Errorf("INCY gets what Happ does not: %s", mustJSON(first))
	}
	served = ""
	if got = fetch("FenOsa Happ INCY"); got.Servers[0].JSON || got.Servers[0].Address != "silent.example" || got.Servers[0].Other != nil || !got.IsAlone {
		t.Errorf("without a second answer the link has to stay, and the app has to know: %s", mustJSON(got))
	}
}
