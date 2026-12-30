// FenOsa · 2026-12-28 · GPL-3.0
package rpc

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"FenOsaCore/gen"
)

func TestSubscriptionRoute(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.UserAgent() != "FenOsa/test" {
			t.Error("wrong request identity")
		}
		if r.URL.Path == "/cut" {
			w.Header().Set("Content-Length", "100")
		}
		w.Header().Set("Subscription-Userinfo", "total=123")
		_, _ = io.WriteString(w, "servers")
	}))
	defer provider.Close()
	req := &gen.SubscriptionReq{Url: new(provider.URL), Headers: map[string]string{"User-Agent": "FenOsa/test"}}
	c := newCore(false)
	if res, _ := c.FetchSubscription(t.Context(), req); res.GetStatus() != 0 || calls.Load() != 0 {
		t.Fatal("a stopped connection made a request")
	}
	blocked := func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }
	if res := subscriptionGET(t.Context(), req, blocked); res.GetStatus() != 0 || calls.Load() != 0 {
		t.Fatal("retried outside the proxy")
	}
	dial := (&net.Dialer{}).DialContext
	res := subscriptionGET(t.Context(), req, dial)
	if res.GetStatus() != 200 || string(res.Body) != "servers" || res.Headers["Subscription-Userinfo"] != "total=123" {
		t.Fatal("missing response data")
	}
	req.Url = new(provider.URL + "/cut")
	if res := subscriptionGET(t.Context(), req, dial); res.GetStatus() != 0 || len(res.Body) > 0 {
		t.Fatal("partial subscription accepted")
	}
	req.Headers["X-Hwid"] = "test"
	if res := subscriptionGET(t.Context(), req, dial); res.GetStatus() != 0 || calls.Load() != 2 {
		t.Fatal("device header sent over HTTP")
	}
}

// With no connection the servers that come with the request help, and nothing is left of them afterwards.
func TestSubscriptionThroughSavedServers(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "servers") }))
	defer provider.Close()
	var asked atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.Host)
		target, err := net.Dial("tcp", strings.TrimPrefix(provider.URL, "http://"))
		if err != nil {
			t.Error(err)
			return
		}
		defer target.Close()
		w.WriteHeader(http.StatusOK)
		conn, in, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		go func() { _, _ = io.Copy(target, in) }()
		_, _ = io.Copy(conn, target)
	}))
	defer proxy.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	outbound := func(tag, address string) string {
		_, port, _ := net.SplitHostPort(address)
		return `{"type":"http","tag":` + strconv.Quote(tag) + `,"server":"127.0.0.1","server_port":` + port + `}`
	}
	config := `{"log":{"disabled":true},"outbounds":[` + outbound("dead", closed.Addr().String()) + `,` +
		outbound("works", strings.TrimPrefix(proxy.URL, "http://")) + `,{"type":"direct","tag":"direct"}]}`

	c := newCore(false)
	req := &gen.SubscriptionReq{Url: new("http://subscription.invalid/x"), Config: &config, OutboundTags: []string{"dead", "works"}}
	res, err := c.FetchSubscription(t.Context(), req)
	if err != nil || res.GetStatus() != 200 || string(res.GetBody()) != "servers" || res.GetOutboundTag() != "works" {
		t.Fatalf("%v, %v", res, err)
	}
	if asked.Load() != "subscription.invalid:80" {
		t.Errorf("the server was asked for %v", asked.Load())
	}
	req.OutboundTags = []string{"dead"}
	if res, err := c.FetchSubscription(t.Context(), req); err != nil || res.GetStatus() != 0 {
		t.Errorf("without a server that works: %v, %v", res, err)
	}
	if c.box.Load() != nil {
		t.Error("the request has left a connection")
	}
}
