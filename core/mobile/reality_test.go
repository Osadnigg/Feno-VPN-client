// FenOsa · 2026-12-27 · GPL-3.0

package mobile

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"FenOsaCore/internal/xray"
)

const realityUser = "10000000-0000-4000-8000-000000000001"

// newRealityServer starts a server that lets in only clients that call themselves Xray 26 or newer, and sends them on to a local SOCKS server.
// It returns the link to it.
func newRealityServer(t *testing.T, network string, behind int) string {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Everybody else gets to see this site.
	site := httptest.NewUnstartedServer(http.NotFoundHandler())
	site.EnableHTTP2 = true
	site.StartTLS()
	t.Cleanup(site.Close)

	flow := ""
	if network == "tcp" {
		flow = "xtls-rprx-vision"
	}
	port := freePort(t)
	config := object{
		"log": object{"loglevel": "none"},
		"inbounds": []any{object{
			"listen": "127.0.0.1", "port": port, "protocol": "vless",
			"settings": object{"clients": []any{object{"id": realityUser, "flow": flow}}, "decryption": "none"},
			"streamSettings": object{
				"network": network, "security": "reality", "grpcSettings": object{"serviceName": "way"},
				"realitySettings": object{
					"target": site.Listener.Addr().String(), "serverNames": []string{"example.com"}, "shortIds": []string{"ab"}, "minClientVer": "26.0.0",
					"privateKey": base64.RawURLEncoding.EncodeToString(key.Bytes()),
				},
			},
		}},
		"outbounds": []any{object{"protocol": "socks", "settings": object{"address": "127.0.0.1", "port": behind}}},
	}
	server, err := xray.StartProbe(string(mustJSON(config)), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	return "vless://" + realityUser + "@127.0.0.1:" + strconv.Itoa(port) + "?type=" + network + "&serviceName=way&security=reality&sni=example.com&sid=ab&fp=chrome&flow=" + flow +
		"&pbk=" + base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
}

func TestRealityNeedsRecentXray(t *testing.T) {
	if err := Setup(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	const address = "http://192.0.2.1/generate_204"
	const patience = 12000 // a REALITY server that has just started holds up its first client for five seconds
	vpn := newVPNServer(t)
	for _, network := range []string{"tcp", "grpc"} {
		server, err := readLink(newRealityServer(t, network, vpn.port))
		if err != nil {
			t.Fatal(err)
		}
		// This is how a phone has saved it.
		if len(server.Outbound) == 0 || len(server.Xray) > 0 {
			t.Fatalf("%s: %s", network, mustJSON(server))
		}
		if problem := checkServer(server); problem != "" {
			t.Errorf("%s: %s", network, problem)
		}
		got := &measured{ms: map[int32]int32{}}
		if err := NewServerTest().Latency(nil, string(mustJSON([]*Server{server})), address, patience, false, got); err != nil && err.Error() != "context canceled" {
			t.Fatal(err)
		}
		if got.ms[0] < 1 {
			t.Errorf("%s: silent in the list", network)
		}
		p := &testPhone{}
		p.engine = NewEngine(p)
		if err := p.engine.Start(string(mustJSON(request{Server: server, Port: freePort(t)}))); err != nil {
			t.Fatal(err)
		}
		if ms, err := p.engine.Ping(address, patience); err != nil || ms < 1 {
			t.Errorf("%s: the connection: %d, %v", network, ms, err)
		}
		p.engine.Stop()
	}
}

// Xray looks up its servers by itself, and in a test it has to ask the phone as well: Go does not find the DNS of every network.
func TestNamesInTheList(t *testing.T) {
	if err := Setup(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	vpn := newVPNServer(t)
	server, err := readLink(strings.Replace(newRealityServer(t, "tcp", vpn.port), "@127.0.0.1:", "@way.test:", 1))
	if err != nil {
		t.Fatal(err)
	}
	p := &testPhone{}
	p.engine = NewEngine(p)
	got := &measured{ms: map[int32]int32{}}
	if err := NewServerTest().Latency(p, string(mustJSON([]*Server{server})), "http://192.0.2.1/generate_204", 12000, false, got); err != nil && err.Error() != "context canceled" {
		t.Fatal(err)
	}
	if _, asked := p.names.Load("way.test"); !asked || got.ms[0] < 1 {
		t.Errorf("%d ms, the phone was asked: %t", got.ms[0], asked)
	}
}

func TestThroughXray(t *testing.T) {
	const reality = `"tls":{"enabled":true,"server_name":"b.com","utls":{"enabled":true,"fingerprint":"%"},"reality":{"enabled":true,"public_key":"` + realityKey + `","short_id":"ab"}}`
	outbound := func(rest, fingerprint string) string {
		return `{"server":"a.com","server_port":443,` + rest + `,` + strings.Replace(reality, "%", fingerprint, 1) + `}`
	}
	for _, test := range []struct{ name, from, protocol, settings, network, fingerprint string }{
		{"Vision", outbound(`"type":"vless","uuid":"u","flow":"xtls-rprx-vision","packet_encoding":"xudp"`, "firefox"), "vless",
			`{"address":"a.com","encryption":"none","flow":"xtls-rprx-vision-udp443","id":"u","port":443}`, "tcp", "firefox"},
		{"gRPC", outbound(`"type":"vless","uuid":"u","transport":{"type":"grpc","service_name":"s"}`, "chrome_psk"), "vless",
			`{"address":"a.com","encryption":"none","id":"u","port":443}`, "grpc", "chrome"},
		{"Trojan", outbound(`"type":"trojan","password":"p"`, ""), "trojan", `{"address":"a.com","password":"p","port":443}`, "tcp", "chrome"},
		{"VMess", outbound(`"type":"vmess","uuid":"u","security":"auto"`, "safari"), "vmess", `{"address":"a.com","id":"u","port":443,"security":"auto"}`, "tcp", "safari"},
	} {
		server := &Server{Name: "n", Type: "T", Outbound: json.RawMessage(test.from)}
		other := throughXray(server)
		var outbounds []object
		if err := json.Unmarshal(other.Xray, &outbounds); err != nil || len(outbounds) != 1 || len(other.Outbound) > 0 || other.Name != "n" || other.Type != "T" {
			t.Errorf("%s: %s, %v", test.name, mustJSON(other), err)
			continue
		}
		stream := outbounds[0]["streamSettings"]
		if got := string(mustJSON(outbounds[0]["settings"])); got != test.settings || outbounds[0]["protocol"] != test.protocol ||
			textOf(dig(stream, "network")) != test.network || textOf(dig(stream, "realitySettings", "fingerprint")) != test.fingerprint ||
			textOf(dig(stream, "realitySettings", "serverName")) != "b.com" || textOf(dig(stream, "realitySettings", "publicKey")) != realityKey ||
			textOf(dig(stream, "realitySettings", "shortId")) != "ab" {
			t.Errorf("%s: %s", test.name, mustJSON(outbounds[0]))
		}
		if len(server.Xray) > 0 || string(server.Outbound) != test.from {
			t.Errorf("%s: the saved server has changed", test.name)
		}
	}
	for name, from := range map[string]string{
		"plain TLS":        `{"type":"vless","server":"a.com","server_port":443,"uuid":"u","tls":{"enabled":true,"server_name":"b.com"}}`,
		"no TLS":           `{"type":"socks","server":"a.com","server_port":1080}`,
		"WebSocket":        outbound(`"type":"vless","uuid":"u","transport":{"type":"ws","path":"/"}`, "chrome"),
		"multiplex":        outbound(`"type":"vless","uuid":"u","multiplex":{"enabled":true}`, "chrome"),
		"packetaddr":       outbound(`"type":"vless","uuid":"u","packet_encoding":"packetaddr"`, "chrome"),
		"old VMess":        outbound(`"type":"vmess","uuid":"u","alter_id":4`, "chrome"),
		"another protocol": outbound(`"type":"anytls","password":"p"`, "chrome"),
	} {
		server := &Server{Outbound: json.RawMessage(from)}
		if throughXray(server) != server {
			t.Errorf("%s went through Xray", name)
		}
	}
}
