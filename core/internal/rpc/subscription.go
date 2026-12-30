// FenOsa · 2026-12-28 · GPL-3.0
package rpc

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"FenOsaCore/gen"
	"FenOsaCore/internal/firstway"

	M "github.com/sagernet/sing/common/metadata"
)

// FetchSubscription dials the selected outbound itself. Sending this through
// the mixed inbound would let split routing send the request outside the VPN.
//
// While nothing runs, the request may bring saved servers along. They get a box of their own that has no Tun and no entrance for
// other programs, and that is gone together with the request.
func (c *core) FetchSubscription(ctx context.Context, in *gen.SubscriptionReq) (*gen.SubscriptionResp, error) {
	if in.GetConfig() != "" {
		return c.fetchThroughSaved(ctx, in)
	}
	running := c.box.Load()
	if running == nil {
		return &gen.SubscriptionResp{}, nil
	}
	server, ok := running.Outbound().Outbound(defaultTag)
	if !ok {
		// A full, user-supplied configuration may not use Feno's tag.
		server = running.Outbound().Default()
	}
	if server == nil {
		return &gen.SubscriptionResp{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return subscriptionGET(ctx, in, func(_ context.Context, network, address string) (net.Conn, error) {
		return server.DialContext(ctx, network, M.ParseSocksaddr(address))
	}), nil
}

func (c *core) fetchThroughSaved(ctx context.Context, in *gen.SubscriptionReq) (*gen.SubscriptionResp, error) {
	env, err := c.testBox(in, false, false)
	if err != nil {
		return nil, err
	}
	defer env.Close()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	answer, at := firstway.Take(ctx, len(env.Tags), firstway.Pause, func(ctx context.Context, n int) (*gen.SubscriptionResp, bool) {
		server, found := env.Box.Outbound().Outbound(env.Tags[n])
		if !found {
			return nil, false
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		answer := subscriptionGET(ctx, in, func(_ context.Context, network, address string) (net.Conn, error) {
			return server.DialContext(ctx, network, M.ParseSocksaddr(address))
		})
		return answer, answer.GetStatus() != 0
	})
	if at < 0 {
		return &gen.SubscriptionResp{}, nil
	}
	answer.OutboundTag = new(env.Tags[at])
	return answer, nil
}

// The URL is a credential. Never put it or a net/http error on the log or IPC error channel.
func subscriptionGET(ctx context.Context, in *gen.SubscriptionReq, dial func(context.Context, string, string) (net.Conn, error)) *gen.SubscriptionResp {
	failed := &gen.SubscriptionResp{}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.GetUrl(), nil)
	if err != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
		return failed
	}
	for name, value := range in.GetHeaders() {
		req.Header.Set(name, value)
	}
	if req.URL.Scheme != "https" && req.Header.Get("X-Hwid") != "" {
		return failed
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	switch in.GetTlsVersion() {
	case 12:
		config.MaxVersion = tls.VersionTLS12
	case 13:
		config.MinVersion = tls.VersionTLS13
	}
	transport := &http.Transport{DialContext: dial, TLSClientConfig: config, ForceAttemptHTTP2: !in.GetHttp11(), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		sameOrigin := next.URL.Scheme == req.URL.Scheme && strings.EqualFold(next.URL.Host, req.URL.Host)
		if len(via) >= 10 || (via[len(via)-1].URL.Scheme == "https" && next.URL.Scheme != "https") || (!sameOrigin && req.Header.Get("X-Hwid") != "") {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return failed
	}
	defer res.Body.Close()
	const limit = 64 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit {
		return failed
	}
	answer := &gen.SubscriptionResp{Status: new(int32(res.StatusCode)), Headers: make(map[string]string), Body: body}
	for name := range res.Header {
		answer.Headers[name] = res.Header.Get(name)
	}
	return answer
}
