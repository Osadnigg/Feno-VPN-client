// FenOsa · 2026-12-28 · GPL-3.0
package rpc

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
