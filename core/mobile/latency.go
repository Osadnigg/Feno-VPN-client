// FenOsa · 2026-12-24 · GPL-3.0

package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"FenOsaCore/internal/probe"
	"FenOsaCore/internal/xray"
)

// TestListener hears the results as they come.
type TestListener interface {
	// Measured says how long a server took. ms is 0 when it did not answer.
	Measured(index int32, ms int32)
}

// ServerTest measures servers, whether there is a connection or not.
type ServerTest struct {
	ctx    context.Context
	cancel context.CancelFunc
	note   func(line string) // may be nil
}

func NewServerTest() *ServerTest {
	ctx, cancel := context.WithCancel(context.Background())
	return &ServerTest{ctx: ctx, cancel: cancel}
}

// LogTo makes the test write into the log of the engine why servers are silent.
func (t *ServerTest) LogTo(e *Engine) { t.note = e.note }

// Cancel makes the test return soon.
func (t *ServerTest) Cancel() { t.cancel() }

const (
	groupSize    = 12 // servers that share one box
	groupsAtOnce = 3  // a silent server holds up its own group alone; each instance of Xray takes memory
	fewSilent    = 20 // so many get a second try at most

	lookups = "UseIP" // how Xray asks the box for the addresses of a server: for all of them, and the box says which come first
)

// quiet is the phone for a test: it asks for the networks of the phone, but the news about them are for the connection alone.
type quiet struct{ Platform }

func (quiet) WatchNetwork(bool) {}

// Latency measures the servers, a JSON list, and returns when all are done. In a subscription many servers can have an observatory that asks
// dozens of others over and over, and all of them together would hold up what is measured: each sleeps until its own server is measured.
func (t *ServerTest) Latency(platform Platform, servers string, address string, timeoutMs int32, mozilla bool, listener TestListener) error {
	defer t.cancel()
	var all []*Server
	if err := json.Unmarshal([]byte(servers), &all); err != nil {
		return err
	}
	r := &latencyRound{ServerTest: t, platform: platform, address: address, timeout: time.Duration(timeoutMs) * time.Millisecond, mozilla: mozilla,
		listener: listener}
	entries := make([]*entry, len(all))
	for i, server := range all {
		entries[i] = &entry{place: int32(i), server: server}
	}
	begin := time.Now()
	r.run(entries)
	r.run(r.beginSecondTry())
	if t.note != nil && t.ctx.Err() == nil {
		t.note(fmt.Sprintf("Проверка задержки: ответили %d из %d, %.1f с", r.answered, len(all), time.Since(begin).Seconds()))
	}
	return t.ctx.Err()
}

// entry is a server with its place in the list.
type entry struct {
	place  int32
	server *Server
	err    error // why it was silent at the first try
}

type latencyRound struct {
	*ServerTest
	platform Platform
	address  string
	timeout  time.Duration
	mozilla  bool
	listener TestListener

	mu       sync.Mutex
	answered int
	isLast   bool     // the silent get no further try
	silent   []*entry // wait for the second try
}

func (r *latencyRound) run(entries []*entry) {
	var wait sync.WaitGroup
	groups := make(chan struct{}, groupsAtOnce)
	for group := range slices.Chunk(entries, groupSize) {
		groups <- struct{}{}
		wait.Go(func() {
			defer func() { <-groups }()
			if r.ctx.Err() == nil {
				r.group(group)
			}
		})
	}
	wait.Wait()
}

// keep holds back a silent server for the second try. The whole list at once, with balancers that ask dozens of servers each, can be too much
// for the line of a phone or for the provider, and then a server that works misses its time. With many silent servers it is not that, and
// the user would only wait longer.
func (r *latencyRound) keep(e *entry, err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isLast || choosesItself(e.server) {
		return false
	}
	e.err = err
	r.silent = append(r.silent, e)
	if len(r.silent) > fewSilent {
		r.isLast = true
		r.giveUp()
	}
	return true
}

// giveUp tells the listener about those that were held back. r.mu is locked.
func (r *latencyRound) giveUp() {
	for _, e := range r.silent {
		r.report(e, 0, e.err)
	}
	r.silent = nil
}

// beginSecondTry returns the servers to measure once more, now that the others are done.
func (r *latencyRound) beginSecondTry() []*entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.isLast = true
	if r.answered == 0 {
		r.giveUp() // it is the network, not the servers
	}
	silent := r.silent
	r.silent = nil
	return silent
}

func (r *latencyRound) report(e *entry, ms int32, err error) {
	if r.ctx.Err() != nil {
		return
	}
	r.listener.Measured(e.place, ms)
	if err != nil && r.note != nil && e.server != nil {
		go func() {
			r.note("«" + e.server.Name + "» не отвечает: " + reason(r.platform, e.server, err))
		}()
	}
}

// group measures the servers that share one box.
func (r *latencyRound) group(entries []*entry) {
	servers := make([]*Server, len(entries))
	for i, e := range entries {
		servers[i] = e.server
	}
	bench := newBench(r.platform, servers, r.mozilla)
	defer bench.close()
	ask := func(i int, observers probe.Observers) (int32, error) {
		return milliseconds(probe.BatchURLTest(r.ctx, bench.box, []string{strconv.Itoa(i)}, r.address, 1, r.timeout, observers)[0])
	}
	var wait sync.WaitGroup
	for i, e := range entries {
		wait.Go(func() {
			if !bench.usable[i] {
				r.report(e, 0, errors.New("настройки сервера не подходят"))
				return
			}
			if r.ctx.Err() != nil {
				return
			}
			ms, err := ask(i, bench)
			if err != nil && r.ctx.Err() == nil && choosesItself(e.server) {
				// By now its observatory has looked around, however slow the line is.
				ms, err = ask(i, nil)
			}
			if err != nil && r.keep(e, err) {
				return
			}
			if err == nil {
				r.mu.Lock()
				r.answered++
				r.mu.Unlock()
			}
			r.report(e, ms, err)
		})
	}
	wait.Wait()
}

// bench runs servers side by side for a test. The tag of each in the box is its place.
type bench struct {
	box    *running // nil if it does not start; then no server is usable
	xray   *xray.Probes
	names  xray.BoxContext // Xray looks up its servers through the box, as it does for a connection
	usable []bool
	asleep map[string]int // the places in xray of those whose observatory sleeps
}

// Blind and Wake are for the test: see probe.Observers.
func (b *bench) Blind(tag string) bool {
	_, asleep := b.asleep[tag]
	return asleep
}

func (b *bench) Wake(ctx context.Context, tag string) (time.Time, bool) {
	return b.xray.Wake(ctx, b.asleep[tag])
}

func (b *bench) close() {
	b.xray.Close()
	if b.box != nil {
		b.box.close()
	}
}

// startXray returns the ways into the servers that need Xray. Their observatories sleep.
func (b *bench) startXray(servers []*Server) []*bridge {
	ways, err := newBridges(len(servers))
	if err != nil {
		ways = make([]*bridge, len(servers))
	}
	var configs []string
	var places []int
	for i, server := range servers {
		if ways[i] == nil || server == nil || len(server.Xray) == 0 {
			continue
		}
		if config, err := xrayConfig(server, ways[i], 0); err != nil {
			ways[i] = nil
		} else {
			configs, places = append(configs, config), append(places, i)
		}
	}
	var problems []error
	b.xray, problems = xray.StartProbes(configs, xray.Preparer(nil, lookups, b.names.Get), true)
	for n, problem := range problems {
		if problem != nil {
			ways[places[n]] = nil
		}
	}
	for n := range b.xray.Asleep() {
		b.asleep[strconv.Itoa(places[n])] = n
	}
	return ways
}

func newBench(platform Platform, servers []*Server, mozilla bool) *bench {
	servers = allThroughXray(servers)
	if platform != nil {
		platform = quiet{platform}
	}
	b := &bench{usable: make([]bool, len(servers)), asleep: make(map[string]int)}
	ways := b.startXray(servers)
	var outbounds, endpoints []object
	for i, server := range servers {
		if server != nil && len(server.Xray) > 0 && ways[i] == nil {
			continue
		}
		outbound, endpoint, err := way(server, strconv.Itoa(i), ways[i])
		if err != nil || checkWay(outbound, endpoint) != nil {
			continue
		}
		b.usable[i] = true
		if outbound != nil {
			outbounds = append(outbounds, outbound)
		} else {
			endpoints = append(endpoints, endpoint)
		}
	}
	config := object{
		"log":       object{"disabled": true},
		"dns":       object{"servers": []object{{"type": "local", "tag": directDNS}}, "strategy": "prefer_ipv4"},
		"outbounds": append(outbounds, object{"type": "direct", "tag": directTag}),
		"endpoints": endpoints,
		// The app itself is never inside the tunnel, so nothing has to be kept out of it here.
		"route": object{"final": directTag, "default_domain_resolver": object{"server": directDNS}},
	}
	if mozilla {
		config["certificate"] = object{"store": "mozilla"}
	}
	box, err := (&Engine{platform: platform}).create(string(mustJSON(config)), nil, nil, 0)
	if err != nil {
		clear(b.usable)
		return b
	}
	b.box = box
	b.names.Publish(box.ctx)
	return b
}

// checkWay keeps one broken server from spoiling the test of the others.
func checkWay(outbound, endpoint object) error {
	config := object{"dns": object{"servers": []object{{"type": "local", "tag": directDNS}}}}
	switch {
	case outbound != nil:
		config["outbounds"] = []object{outbound}
	case endpoint != nil:
		config["endpoints"] = []object{endpoint}
	default:
		return errors.New("nothing to check")
	}
	config["route"] = object{"default_domain_resolver": object{"server": directDNS}}
	return checkConfig(mustJSON(config))
}
