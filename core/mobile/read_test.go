// FenOsa · 2026-12-24 · GPL-3.0

package mobile

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

const id = "11111111-2222-3333-4444-555555555555"
const realityKey = "jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0"
const wireKey = "yAnz5TF%2BlXXJte14tji3zlMNq%2Bhd2rYUIgJBgB3fBmk%3D"

func pack(value any) string { return base64.StdEncoding.EncodeToString(mustJSON(value)) }

// Every link must become something that the core accepts, not merely something that looks right.
func TestLinks(t *testing.T) {
	ws := object{"v": "2", "ps": "Имя ws", "add": "a.example.com", "port": "443", "id": id, "aid": 0, "net": "ws", "host": "h.example.com", "path": "/p?ed=2048", "tls": "tls"}
	for _, c := range []struct {
		link, name, kind string
		xray             bool
	}{
		{"vless://" + id + "@a.example.com:443?type=tcp&security=reality&pbk=" + realityKey + "&fp=chrome&sni=b.com&sid=ab&flow=xtls-rprx-vision#%F0%9F%87%A9%F0%9F%87%AA%20Берлин", "🇩🇪 Берлин", "VLESS", false},
		{"vless://" + id + "@a.example.com:443?type=ws&security=tls&path=%2Fx&host=h.com#a", "a", "VLESS", false},
		{"vless://" + id + "@a.example.com:443?type=grpc&security=tls&serviceName=s#a", "a", "VLESS", false},
		{"vless://" + id + "@a.example.com:443?type=grpc&security=reality&pbk=" + realityKey + "&sni=b.com&serviceName=s&mode=gun&authority=#a", "a", "VLESS", false},
		{"vless://" + id + "@a.example.com:443?type=grpc&security=reality&pbk=" + realityKey + "&sni=b.com&serviceName=s&mode=multi#a", "a", "VLESS", true},
		{"vless://" + id + "@a.example.com:443?type=grpc&security=reality&pbk=" + realityKey + "&sni=b.com&serviceName=s&authority=c.com#a", "a", "VLESS", true},
		{"vless://" + id + "@a.example.com:443?type=httpupgrade&security=tls&path=%2Fx#a", "a", "VLESS", false},
		{"vless://" + id + "@a.example.com:443?type=xhttp&security=reality&pbk=" + realityKey + "&sni=b.com&path=%2Fx&mode=auto#a", "a", "VLESS", true},
		{"vless://" + id + "@[2001:db8::1]:443?type=kcp&security=none#v6", "v6", "VLESS", true},
		{"vmess://" + pack(ws), "Имя ws", "VMess", false},
		{"trojan://p%40ss@a.example.com:443?sni=b.com&type=tcp#t", "t", "Trojan", false},
		{"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@a.example.com:8388#s", "s", "Shadowsocks", false},
		{"ss://" + base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:secret@a.example.com:8388")) + "#s2", "s2", "Shadowsocks", false},
		{"hysteria2://pw@a.example.com:443?sni=b.com&insecure=1&obfs=salamander&obfs-password=x#h", "h", "Hysteria2", false},
		{"hy2://pw@a.example.com:443,5000-6000?sni=b.com#hop", "hop", "Hysteria2", false},
		{"tuic://" + id + ":pw@a.example.com:443?congestion_control=bbr&alpn=h3&sni=b.com#u", "u", "TUIC", false},
		{"anytls://pw@a.example.com:443?sni=b.com#y", "y", "AnyTLS", false},
		{"socks5://user:pw@a.example.com:1080#k", "k", "SOCKS", false},
		{"wireguard://" + wireKey + "@a.example.com:51820?publickey=" + wireKey + "&address=10.0.0.2%2F32&reserved=1,2,3&mtu=1280#w", "w", "WireGuard", false},
	} {
		d := readDocument([]byte(c.link))
		if len(d.Servers) != 1 {
			t.Errorf("%s: %s", c.link, d.Problem)
			continue
		}
		s := d.Servers[0]
		if s.Name != c.name || s.Type != c.kind || (len(s.Xray) > 0) != c.xray {
			t.Errorf("%s: got %q %s, xray %v", c.link, s.Name, s.Type, len(s.Xray) > 0)
		}
		if s.Port == 0 || !strings.Contains(s.Address, "example.com") && s.Address != "2001:db8::1" {
			t.Errorf("%s: address %s:%d", c.link, s.Address, s.Port)
		}
		if problem := checkServer(s); problem != "" {
			t.Errorf("%s: the core refuses it: %s", c.link, problem)
		}
	}
}

// Computers give these settings to Xray too.
func TestLinkOfGRPC(t *testing.T) {
	d := readDocument([]byte("vless://" + id + "@a.example.com:443?type=grpc&security=reality&pbk=" + realityKey + "&sni=b.com&serviceName=s&mode=multi&authority=c.com#a"))
	var outbounds []object
	if len(d.Servers) != 1 || json.Unmarshal(d.Servers[0].Xray, &outbounds) != nil {
		t.Fatalf("%s", mustJSON(d))
	}
	if got := string(mustJSON(dig(outbounds[0]["streamSettings"], "grpcSettings"))); got != `{"authority":"c.com","multiMode":true,"serviceName":"s"}` {
		t.Error(got)
	}
}

func TestBadLinksAreSkipped(t *testing.T) {
	for _, link := range []string{
		"vless://@a.example.com:443", "vless://" + id + "@a.example.com:0", "vless://" + id + "@a.example.com:99999", "ss://@@@", "foo://bar",
		"vmess://not-base64!", "vless://" + id + "@0.0.0.0:1?type=tcp#Приложение%20не%20поддерживается", "https://example.com/sub",
	} {
		if d := readDocument([]byte(link)); len(d.Servers) != 0 || d.Skipped != 1 || d.Problem == "" {
			t.Errorf("%s: %d servers, %d skipped, %q", link, len(d.Servers), d.Skipped, d.Problem)
		}
	}
}

func TestVLESSCase(t *testing.T) {
	for _, raw := range []string{
		"vless://" + id + "@a.example.com:443#CaseTag",
		`{"type":"vless","tag":"CaseTag","server":"a.example.com","server_port":443,"uuid":"` + id + `"}`,
		`{"outbounds":[{"protocol":"vless","tag":"CaseTag","settings":{"vnext":[{"address":"a.example.com","port":443,"users":[{"id":"` + id + `","encryption":"none"}]}]}}]}`,
		"proxies:\n  - {name: CaseTag, type: vless, server: a.example.com, port: 443, uuid: " + id + "}",
	} {
		var baseline string
		for _, kind := range []string{"vless", "VLESS", "Vless"} {
			d := readDocument([]byte(strings.Replace(raw, "vless", kind, 1)))
			if len(d.Servers) != 1 || d.Servers[0].Type != "VLESS" || d.Servers[0].Name != "CaseTag" {
				t.Fatalf("%s (%s): unexpected server or name, %s", raw, kind, d.Problem)
			}
			if problem := checkServer(d.Servers[0]); problem != "" {
				t.Fatal(problem)
			}
			got := string(mustJSON(d.Servers[0]))
			if baseline != "" && got != baseline {
				t.Errorf("%s (%s): different configuration", raw, kind)
			}
			baseline = got
		}
	}
}

func TestProtocolCase(t *testing.T) {
	for _, raw := range []string{
		"trojan://PaSsWoRd@a.example.com:443#CaseTag",
		`{"type":"trojan","tag":"CaseTag","server":"a.example.com","server_port":443,"password":"PaSsWoRd"}`,
		`{"protocol":"trojan","tag":"CaseTag","settings":{"servers":[{"address":"a.example.com","port":443,"password":"PaSsWoRd"}]}}`,
		"proxies:\n  - {name: CaseTag, type: trojan, server: a.example.com, port: 443, password: PaSsWoRd}",
	} {
		lower := readDocument([]byte(raw))
		mixed := readDocument([]byte(strings.Replace(raw, "trojan", "TrOjAn", 1)))
		if len(lower.Servers) != 1 || len(mixed.Servers) != 1 || string(mustJSON(lower.Servers)) != string(mustJSON(mixed.Servers)) {
			t.Error("protocol spelling changed the imported Trojan server")
		}
	}
}

func TestDocuments(t *testing.T) {
	trojan := "trojan://pw@a.example.com:443?sni=b.com#"
	happ := "happ://routing/onadd/" + pack(object{"Name": "x", "GlobalProxy": "true", "DirectSites": []string{"geosite:ru"}})
	lines := "#profile-title: Имя\n" + happ + "\n" + trojan + "1\n\n// comment\r\n" + trojan + "2\r\n"
	clash := `
port: 7890
proxies:
  - {name: "Клэш 1", type: vless, server: a.example.com, port: 443, uuid: ` + id + `, network: ws, tls: true, servername: b.com, ws-opts: {path: /x, headers: {Host: h.com}}}
  - {name: r, type: vless, server: a.example.com, port: 443, uuid: ` + id + `, tls: true, flow: xtls-rprx-vision, client-fingerprint: chrome, reality-opts: {public-key: ` + realityKey + `, short-id: ab}}
  - {name: s, type: ss, server: a.example.com, port: 8388, cipher: aes-128-gcm, password: pw}
  - {name: h, type: hysteria2, server: a.example.com, port: 443, password: pw, sni: b.com}
  - {name: t, type: trojan, server: a.example.com, port: 443, password: pw}
  - {name: pinned, type: hysteria2, server: a.example.com, port: 443, password: pw, fingerprint: "` + pinWithColons + `"}
  - {name: pinned too, type: trojan, server: a.example.com, port: 443, password: pw, fingerprint: "` + pinWithColons + `"}
  - {name: z, type: unknown, server: a.example.com, port: 443}
rules: []
`
	sing := object{"outbounds": []any{
		object{"type": "selector", "tag": "select", "outbounds": []string{"A"}}, object{"type": "direct", "tag": "direct"},
		object{"type": "trojan", "tag": "A", "server": "a.example.com", "server_port": 443, "password": "p", "tls": object{"enabled": true}},
		object{"type": "wireguard", "tag": "B", "server": "a.example.com", "server_port": 51820, "local_address": []string{"10.0.0.2/32"},
			"private_key": "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=", "peer_public_key": "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="},
	}}
	wire := "[Interface]\nPrivateKey = yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=\nAddress = 10.0.0.2/32, fd00::2/128\nDNS = 1.1.1.1\n\n" +
		"[Peer]\nPublicKey = yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=\nAllowedIPs = 0.0.0.0/0\nEndpoint = a.example.com:51820\nPersistentKeepalive = 25\n"
	for _, c := range []struct {
		name, text string
		want       []string
		skipped    int
	}{
		{"lines", lines, []string{"1", "2"}, 0},
		{"base64", base64.StdEncoding.EncodeToString([]byte(lines)), []string{"1", "2"}, 0},
		{"clash", clash, []string{"Клэш 1", "r", "s", "h", "t", "pinned", "pinned too"}, 1},
		{"sing-box", string(mustJSON(sing)), []string{"A", "B"}, 0},
		{"wireguard", wire, []string{"WireGuard a.example.com"}, 0},
		{"sip008", `{"version":1,"servers":[{"remarks":"q","server":"a.example.com","server_port":8388,"password":"p","method":"aes-256-gcm"}]}`, []string{"q"}, 0},
		{"rubbish", "hello", nil, 0},
		{"empty", "", nil, 0},
	} {
		d := readDocument([]byte(c.text))
		var names []string
		for _, s := range d.Servers {
			names = append(names, s.Name)
			if problem := checkServer(s); problem != "" {
				t.Errorf("%s, %s: the core refuses it: %s", c.name, s.Name, problem)
			}
		}
		if strings.Join(names, "|") != strings.Join(c.want, "|") || d.Skipped != c.skipped {
			t.Errorf("%s: %q, skipped %d (%s)", c.name, names, d.Skipped, d.Problem)
		}
	}
	if d := readDocument([]byte(lines)); d.Routing == nil || len(d.Routing.Rules) != 1 || d.Routing.Rules[0].To != toDirect {
		t.Errorf("the rules between the links: %+v", d.Routing)
	}
}

func xrayServer(port int, name string, rules ...any) object {
	return object{"remarks": name, "outbounds": []any{
		object{"tag": "direct", "protocol": "freedom"}, object{"tag": "block", "protocol": "blackhole"},
		object{"tag": "proxy", "protocol": "socks", "settings": object{"servers": []any{object{"address": "127.0.0.1", "port": port}}}},
	}, "routing": object{"rules": rules}}
}

func TestXrayConfigurations(t *testing.T) {
	text := mustJSON([]any{xrayServer(1080, "Полный",
		object{"type": "field", "outboundTag": "direct", "domain": []string{"domain:ru", "geosite:yandex", "full:a.b", "regexp:^x"}},
		object{"type": "field", "outboundTag": "direct", "ip": []string{"geoip:private", "10.0.0.0/8", "geoip:ru"}},
		object{"type": "field", "outboundTag": "block", "domain": "keyword:ads"},
		object{"type": "field", "outboundTag": "direct", "domain": []string{"c.d"}, "port": "80"},
		object{"type": "field", "outboundTag": "proxy", "network": "tcp,udp"}), xrayServer(1081, "Второй")})
	d := readDocument(text)
	if len(d.Servers) != 2 || d.Servers[0].Name != "Полный" || d.Servers[0].Port != 1080 {
		t.Fatalf("%s", mustJSON(d))
	}
	rules := d.Servers[0].Rules
	if len(rules) != 3 || len(rules[0].Suffix) != 1 || len(rules[0].Sets) != 1 || len(rules[0].Domain) != 1 || len(rules[0].Regex) != 1 ||
		!rules[1].Private || len(rules[1].Sets) != 1 || rules[2].To != toBlock || len(rules[2].Keyword) != 1 {
		t.Errorf("rules: %s", mustJSON(rules))
	}
	if len(d.Servers[1].Rules) != 0 {
		t.Error("the rules of one server got to another")
	}
	if problem := checkServer(d.Servers[0]); problem != "" {
		t.Error(problem)
	}
}

// The forms that Xray has given up still come from providers.
func TestOldXraySettings(t *testing.T) {
	stream := object{"network": "tcp", "security": "reality", "realitySettings": object{"serverName": "b.com", "publicKey": realityKey, "shortId": "ab", "fingerprint": "chrome"}}
	for _, main := range []object{
		{"protocol": "vless", "settings": object{"vnext": []any{object{"address": "a.example.com", "port": 443, "users": []any{object{"id": id, "encryption": "none", "flow": "xtls-rprx-vision"}}}}}, "streamSettings": stream},
		{"protocol": "vmess", "settings": object{"vnext": []any{object{"address": "a.example.com", "port": 443, "users": []any{object{"id": id, "security": "auto"}}}}}, "mux": object{"enabled": true, "concurrency": 4}},
		{"protocol": "trojan", "settings": object{"servers": []any{object{"address": "a.example.com", "port": 443, "password": "p"}}}},
		{"protocol": "shadowsocks", "settings": object{"servers": []any{object{"address": "a.example.com", "port": 443, "password": "p", "method": "aes-256-gcm"}}}},
		{"protocol": "vless", "settings": object{"address": "a.example.com", "port": 443, "id": id, "encryption": "none"}, "proxySettings": object{"tag": "hop"}},
	} {
		main["tag"] = "proxy"
		hop := object{"tag": "hop", "protocol": "socks", "settings": object{"servers": []any{object{"address": "127.0.0.1", "port": 1080, "users": []any{object{"user": "u", "pass": "p"}}}}}}
		d := readDocument(mustJSON([]any{object{"remarks": "x", "outbounds": []any{main, hop, object{"tag": "direct", "protocol": "freedom"}}}}))
		if len(d.Servers) != 1 || d.Servers[0].Address != "a.example.com" || d.Servers[0].Port != 443 {
			t.Fatalf("%s", mustJSON(d))
		}
		if problem := checkServer(d.Servers[0]); problem != "" {
			t.Errorf("%v: %s", main["protocol"], problem)
		}
		if hasHop := strings.Contains(string(d.Servers[0].Xray), `"hop"`); hasHop != (main["proxySettings"] != nil) {
			t.Errorf("%v: %s", main["protocol"], d.Servers[0].Xray)
		}
	}
}

func TestHappRouting(t *testing.T) {
	body := object{"Name": "RU", "GlobalProxy": "false", "RouteOrder": "direct-block-proxy", "DirectSites": []string{"geosite:category-ru", "domain:x.ru", "word"},
		"DirectIp": []string{"geoip:private", "1.2.3.4"}, "ProxySites": "domain:y.com, full:z.com", "BlockSites": []string{"geosite:no-such-set-at-all"}}
	for _, text := range []string{"happ://routing/add/" + pack(body), pack(body), string(mustJSON(body))} {
		r, err := readRouting(text)
		if err != nil || !r.OnlySelected || len(r.Rules) != 2 {
			t.Fatalf("%v %s", err, mustJSON(r))
		}
		direct, proxy := r.Rules[0], r.Rules[1]
		if direct.To != toDirect || !direct.Private || len(direct.Sets) != 1 || len(direct.IP) != 1 || len(direct.Keyword) != 1 ||
			proxy.To != toProxy || len(proxy.Suffix) != 1 || len(proxy.Domain) != 1 {
			t.Errorf("%s", mustJSON(r))
		}
	}
	if r, err := readRouting("happ://routing/off"); r != nil || err != nil {
		t.Error("off means no rules")
	}
	if _, err := readRouting("happ://routing/add/%%%"); err == nil {
		t.Error("broken rules must not pass")
	}
}

func TestSites(t *testing.T) {
	for text, want := range map[string]string{
		"example.com": "domain_suffix:example.com", "https://www.Example.com/a?b": "domain_suffix:example.com", "*.example.com": "domain_suffix:example.com",
		"пример.рф": "domain_suffix:xn--e1afmkfd.xn--p1ai", "1.2.3.4": "ip_cidr:1.2.3.4", "10.1.2.3/8": "ip_cidr:10.0.0.0/8", "[2001:db8::1]": "ip_cidr:2001:db8::1",
		"example.com:8080": "domain_suffix:example.com", "": "", "localhost": "", "a b.com": "", "1.2.3.4/99": "", "0.0.0.0/0": "", "ftp://x.com": "", "300.1.1.1": "", "37.6": "", "1.2.3.4:80": "ip_cidr:1.2.3.4",
		"a..com": "", "user@example.com": "", "https://chatgpt.com": "domain_suffix:chatgpt.com", "https://chatgpt.com/%zz?q=a b": "",
		"HTTPS://ChatGPT.com/c/1#top": "domain_suffix:chatgpt.com", "https://chatgpt.com/%zz": "domain_suffix:chatgpt.com", "//chatgpt.com": "domain_suffix:chatgpt.com",
		"https:/chatgpt.com": "domain_suffix:chatgpt.com", "wss://chat.example.com:443/ws": "domain_suffix:chat.example.com", "chatgpt.com?x": "domain_suffix:chatgpt.com",
		"www.ru": "domain_suffix:www.ru", "www.gov.uk": "domain_suffix:www.gov.uk", "https://1.2.3.4/24": "ip_cidr:1.2.3.4", "https://me:pw@example.com": "",
		"https://example.com/@me": "domain_suffix:example.com",
	} {
		got, err := site(text, false)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v; want %q", text, got, err, want)
		}
	}
	if got, _ := site("https://www.example.com/", true); got != "domain:www.example.com" {
		t.Error(got)
	}
}

// The same texts as in tst_validation.cpp.
func TestPastedSites(t *testing.T) {
	for text, want := range map[string][2]string{
		"https://chatgpt.com":                                                   {"chatgpt.com", ""},
		"chatgpt.com, openai.com;claude.ai  x.com":                              {"chatgpt.com openai.com claude.ai x.com", ""},
		"https://www.chatgpt.com/ chatgpt.com":                                  {"chatgpt.com", ""},
		"1. «chatgpt.com»\n2) \"openai.com\".\r\n• <https://x.com/a>\n- *.t.me": {"chatgpt.com openai.com x.com t.me", ""},
		"https://maps.example.com/@55.7,37.6,index.html":                        {"maps.example.com", ""},
		"https://a.example.com/x,https://b.example.com/y":                       {"a.example.com b.example.com", ""},
		"https://a.example.com/x,b.example.com":                                 {"a.example.com b.example.com", ""},
		"https://a.example.com/,b.example.com":                                  {"a.example.com b.example.com", ""},
		"\ufeffchatgpt.com\u200b\u00a0[openai.com]":                             {"chatgpt.com openai.com", ""},
		"1.2.3.4,10.1.2.3/8 [2001:db8::1] 2001:db8::":                           {"1.2.3.4 10.0.0.0/8 2001:db8::1 2001:db8::", ""},
		"chatgpt.com привет me@example.com 1.2.3.4/99":                          {"chatgpt.com", "привет me@example.com 1.2.3.4/99"},
		"[ChatGPT](https://chatgpt.com/), [x.com](x.com)":                       {"chatgpt.com x.com", ""},
		"  , ; - \n": {"", ""},
	} {
		got := sites(text, false)
		for i, entry := range got.Sites {
			_, got.Sites[i], _ = strings.Cut(entry, ":")
		}
		if strings.Join(got.Sites, " ") != want[0] || strings.Join(got.Bad, " ") != want[1] {
			t.Errorf("%q: %q, not understood %q; want %q", text, got.Sites, got.Bad, want)
		}
	}
}

func TestNotes(t *testing.T) {
	a := &answer{document: &document{}}
	notes := map[string]string{
		"profile-title": "base64:0J/RgNC+0LLQsNC50LTQtdGA", "subscription-userinfo": "upload=1; download=2; total=10737418240; expire=1893456000",
		"profile-update-interval": "12", "support-url": "https://t.me/x", "profile-web-page-url": "javascript:alert(1)",
	}
	a.readNotes(func(names ...string) string { return notes[names[0]] })
	if !a.HasNotes || a.Title != "Провайдер" || a.Up != 1 || a.Down != 2 || a.Total != 10737418240 || a.Expires != 1893456000 || a.Interval != 12 || a.Support == "" || a.Site != "" {
		text, _ := json.Marshal(a)
		t.Errorf("%s", text)
	}
}

const (
	pinWithColons = "0F:1E:2D:3C:4B:5A:69:78:87:96:A5:B4:C3:D2:E1:F0:0F:1E:2D:3C:4B:5A:69:78:87:96:A5:B4:C3:D2:E1:F0"
	pinInBase64   = "Dx4tPEtaaXiHlqW0w9Lh8A8eLTxLWml4h5altMPS4fA="
)

// A server with a certificate of its own is known by the hash in its link. Without it the server would be silent.
func TestPinsOfLinks(t *testing.T) {
	for _, pin := range []string{pinWithColons, strings.ReplaceAll(pinWithColons, ":", ""), url.QueryEscape(pinInBase64)} {
		for _, link := range []string{
			"hysteria2://pw@a.example.com:443?sni=b.com&pinSHA256=" + pin, "tuic://" + id + ":pw@a.example.com:443?pcs=" + pin, "anytls://pw@a.example.com:443?pcs=" + pin,
		} {
			server, err := readLink(link)
			if err != nil {
				t.Fatal(err)
			}
			var outbound map[string]any
			_ = json.Unmarshal(server.Outbound, &outbound)
			if pins := textsOf(dig(outbound, "tls", "certificate_sha256")); len(pins) != 1 || pins[0] != pinInBase64 {
				t.Errorf("%s: %s", link, server.Outbound)
			}
			if problem := checkServer(server); problem != "" {
				t.Errorf("%s: the core refuses it: %s", link, problem)
			}
			if _, isChecked, ok := tlsPeer(server); !isChecked || !ok {
				t.Errorf("%s has all it needs", link)
			}
		}
	}
	server, _ := readLink("hysteria2://pw@a.example.com:443?pinSHA256=nonsense")
	if strings.Contains(string(server.Outbound), "certificate_sha256") {
		t.Errorf("%s", server.Outbound)
	}
}

func TestNotesInTheText(t *testing.T) {
	text := "# profile-title: Имя\n//profile-update-interval: 2d\n#notice: Привет\n#subscription-userinfo: upload=1; total=5\n" + strings.Repeat("trojan://pw@a.example.com:443#x\n", 900)
	for _, body := range []string{text, base64.StdEncoding.EncodeToString([]byte(text))} {
		a, top := &answer{document: &document{}}, topOf([]byte(body))
		a.readNotes(func(names ...string) string { return noteIn(top, names) })
		if a.Title != "Имя" || a.Interval != 48 || a.Announce != "Привет" || a.Total != 5 || !a.HasNotes {
			t.Errorf("%s", mustJSON(a))
		}
	}
	for text, want := range map[string]int{"12": 12, "12h": 12, `"1d"`: 24, "7200s": 2, "60s": 1, "0": 0, "-1": 0, "soon": 0, "9000": 8784, "": 0} {
		if got := hoursIn(text); got != want {
			t.Errorf("%q: %d hours instead of %d", text, got, want)
		}
	}
}

func TestLinksOfApps(t *testing.T) {
	const address = "https://sub.example.com/a?token=1"
	packed := base64.RawURLEncoding.EncodeToString([]byte(address + "#Имя"))
	for text, want := range map[string]appLink{
		address:                           {Address: address},
		" " + address + "#x ":             {Address: address + "#x"},
		"fenosa://addsub/" + address:      {Address: address},
		"fenosa://addsub/" + packed:       {Address: address, Name: "Имя"},
		"happ://add/" + address + "#Name": {Address: address, Name: "Name"},
		"incy://import/" + address:        {Address: address},
		"clash://install-config?url=" + url.QueryEscape(address) + "&name=A%20B":  {Address: address, Name: "A B"},
		"sing-box://import-remote-profile?url=" + url.QueryEscape(address) + "#C": {Address: address, Name: "C"},
		"clash://install-config?name=D&url=" + address + "&other=2":               {Address: address + "&other=2", Name: "D"},
		"clash://install-config/?url=https://sub.example.com/b&name=E":            {Address: "https://sub.example.com/b", Name: "E"},
		"happ://add/https%3A%2F%2Fsub.example.com%2Fb":                            {Address: "https://sub.example.com/b"},
		"trojan://add@a.example.com:443#x":                                        {},
		"fenosa://add/" + pack(object{"type": "trojan"}):                          {},
		"sn://add/" + pack(object{"type": "trojan"}):                              {},
		"happ://routing/onadd/e30=":                                               {},
		"https://a.example.com/ https://b.example.com/":                           {},
		"https://a.example.com/1\nhttps://b.example.com/2":                        {},
		"text": {},
	} {
		if got := openLink(text); got != want {
			t.Errorf("%s: %s instead of %s", text, mustJSON(got), mustJSON(want))
		}
	}
	for _, text := range []string{"happ://crypt3/abc", "happ://add/", "clash://install-config?name=x", "fenosa://addsub/xyz"} {
		if got := openLink(text); got.Address != "" || got.Problem == "" {
			t.Errorf("%s: %s", text, mustJSON(got))
		}
	}
}

func TestRulesOfAWholeConfiguration(t *testing.T) {
	out := func(tag string, port int) object {
		return object{"tag": tag, "protocol": "socks", "settings": object{"servers": []any{object{"address": "127.0.0.1", "port": port}}}}
	}
	balancers := []any{
		object{"tag": "video", "selector": []string{"b"}, "strategy": object{"type": "leastPing"}, "fallbackTag": "b"},
		object{"tag": "all", "selector": []string{"a"}, "strategy": object{"type": "leastPing"}, "fallbackTag": "a"},
	}
	inbounds := []any{object{"tag": "socks", "protocol": "socks", "port": 1080}, object{"tag": "api", "protocol": "dokodemo-door"}}
	youtube := object{"type": "field", "domain": []string{"domain:youtube.com"}, "balancerTag": "video"}
	read := func(config object) []*Server {
		t.Helper()
		servers := readDocument(mustJSON(config)).Servers
		for _, server := range servers {
			if problem := checkServer(server); problem != "" {
				t.Errorf("the core refuses %s: %s", server.Name, problem)
			}
		}
		return servers
	}
	rulesOf := func(server *Server) string {
		var config map[string]any
		_ = json.Unmarshal(server.Xray, &config)
		return string(mustJSON(dig(config, "routing", "rules")))
	}
	outbounds := []any{out("a", 11), out("b", 12), object{"tag": "direct", "protocol": "freedom"}}
	config := func(rules ...any) object {
		return object{"remarks": "x", "inbounds": inbounds, "outbounds": outbounds, "routing": object{"balancers": balancers, "rules": rules}}
	}
	const (
		some = `{"balancerTag":"video","domain":["domain:youtube.com"],"type":"field"}`
		rest = `{"balancerTag":"all","network":"tcp,udp","type":"field"}`
	)
	for i, c := range []struct {
		rules []any
		want  string
		first int
	}{
		{[]any{object{"inboundTag": []string{"api"}, "outboundTag": "api"}, youtube, object{"type": "field", "network": "tcp,udp", "balancerTag": "all"}}, "[" + some + "," + rest + "]", 11},
		// The rule for the rest does not have to be the last one, and may be about the way in.
		{[]any{object{"inboundTag": []string{"socks"}, "balancerTag": "all"}, youtube}, "[" + some + "," + rest + "]", 11},
		{[]any{youtube, object{"network": "tcp,udp", "outboundTag": "b"}}, "[" + some + `,{"network":"tcp,udp","outboundTag":"b","type":"field"}]`, 12},
		// Nothing is said about the rest: the balancer is better than one server.
		{[]any{object{"domain": []string{"geosite:x"}, "balancerTag": "all"}}, "[" + rest + "]", 11},
	} {
		servers := read(config(c.rules...))
		if len(servers) != 1 || rulesOf(servers[0]) != c.want || servers[0].Port != c.first {
			t.Errorf("case %d: %s", i, mustJSON(servers))
		}
	}

	// One configuration without a balancer: the user chooses. In a list each configuration is one server.
	through := out("c", 13)
	through["streamSettings"] = object{"sockopt": object{"dialerProxy": "link"}}
	many := object{"remarks": "x", "outbounds": []any{out("a", 11), out("b", 12), through, out("link", 14), object{"tag": "direct", "protocol": "freedom"}},
		"routing": object{"rules": []any{object{"type": "field", "network": "tcp,udp", "domain": []string{"domain:home.example"}, "outboundTag": "direct"}, object{"network": "tcp,udp", "outboundTag": "a"}}}}
	servers := read(many)
	if len(servers) != 3 || servers[0].Name != "a" || servers[1].Name != "b" || servers[2].Name != "c" || servers[1].Port != 12 || !strings.Contains(string(servers[2].Xray), `"link"`) ||
		strings.Contains(string(servers[1].Xray), `"a"`) || len(servers[1].Rules) != 1 {
		t.Errorf("%s", mustJSON(servers))
	}
	if one := readDocument(mustJSON([]any{many})).Servers; len(one) != 1 || one[0].Name != "x" {
		t.Errorf("%s", mustJSON(one))
	}
}
