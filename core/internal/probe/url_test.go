// FenOsa · 2026-12-23 · GPL-3.0

package probe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
)

func TestURLTest(t *testing.T) {
	var requests atomic.Int32
	world := newWorld(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		switch r.URL.Path {
		case "/slow-start":
			if n == 1 {
				time.Sleep(100 * time.Millisecond)
			}
		case "/unsteady":
			if n < 4 {
				time.Sleep(40 * time.Millisecond) // far from the 100 ms that a further request may take, for the sake of busy machines
			}
		case "/once":
			if n > 1 {
				time.Sleep(time.Second)
			}
		case "/endless":
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		case "/dead":
			time.Sleep(time.Second)
		case "/moved":
			http.Redirect(w, r, "/dead", http.StatusFound)
		}
	}), noNames)
	box := newTestBox(&outbound{tag: "exit", dial: world.dial})
	tests := []struct {
		path      string
		error     string
		requests  int32
		notLonger time.Duration // the result
		over      time.Duration // the whole test
	}{
		{path: "/", requests: 4},
		{path: "/slow-start", requests: 4, notLonger: 90 * time.Millisecond},
		{path: "/unsteady", requests: 4, notLonger: 35 * time.Millisecond},
		{path: "/once", requests: 2, over: 250 * time.Millisecond},
		{path: "/dead", error: "context deadline exceeded", requests: 1},
		{path: "/moved", requests: 4},
		{path: "/endless", requests: 4, over: 450 * time.Millisecond},
	}
	for _, test := range tests {
		requests.Store(0)
		results := BatchURLTest(t.Context(), box, []string{"exit"}, "http://a.fenosa-test.com"+test.path, 1, 300*time.Millisecond, nil)
		if len(results) != 1 {
			t.Fatalf("%s: %d results", test.path, len(results))
		}
		result := results[0]
		if text := errorText(result.Error); test.error == "" && text != "" || !strings.HasSuffix(text, test.error) {
			t.Errorf("%s: %s", test.path, text)
		}
		if requests.Load() != test.requests || result.Finished.Before(result.Started) {
			t.Errorf("%s: %d requests", test.path, requests.Load())
		}
		if took := result.Finished.Sub(result.Started); test.over > 0 && took > test.over {
			t.Errorf("%s: over after %v", test.path, took)
		}
		if test.notLonger > 0 && result.Duration > test.notLonger {
			t.Errorf("%s: %v", test.path, result.Duration)
		}
	}
	if left := BatchURLTest(t.Context(), box, []string{"exit"}, "http://a.fenosa-test.com/", 1, 0, nil); left[0].Error != nil || len(URLReporter.Results()) != 0 {
		t.Error(left[0].Error, "or results left behind")
	}
}

// observers stands for a balancer that finds a working server only after its observatory has woken.
type observers struct {
	blind map[string]bool
	wakes atomic.Int32
	heard atomic.Int32
	found bool
	wake  func()
	looks time.Duration // how long it looks around
}

func (o *observers) Blind(tag string) bool { return o.blind[tag] }

func (o *observers) Heard(time.Duration) { o.heard.Add(1) }

func (o *observers) Wakes() *Pace { return WakePace() }

func (o *observers) Wake(context.Context, string) (time.Time, bool) {
	o.wakes.Add(1)
	if o.wake != nil {
		time.AfterFunc(o.looks*3/4, o.wake)
	}
	return time.Now().Add(o.looks), o.found
}

func TestAskSilentAgain(t *testing.T) {
	world := newWorld(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), noNames)
	const url = "http://a.fenosa-test.com/"
	refused := errors.New("refused")
	for _, test := range []struct {
		name                 string
		good, crowded, dead  int
		wanted, askedAgainOf int
	}{
		{"a few", 3, 2, 1, 5, 3}, {"nobody has answered", 0, 2, 1, 0, 0}, {"the only one", 0, 1, 0, 1, 1}, {"many", 1, 2*FewSilent + 1, 3, 2*FewSilent + 2, 2*FewSilent + 4}, {"many are dead", 1, 0, 3 * FewSilent, 1, FewSilent}, {"nobody is silent", 2, 0, 0, 2, 0},
	} {
		var isOver atomic.Bool
		var again atomic.Int32
		var tags []string
		var exits []adapter.Outbound
		add := func(kind string, count int, dial func(context.Context, string, M.Socksaddr) (net.Conn, error)) {
			for i := range count {
				tag := kind + strconv.Itoa(i)
				tags, exits = append(tags, tag), append(exits, &outbound{tag: tag, dial: dial})
			}
		}
		silent := func(works bool) func(context.Context, string, M.Socksaddr) (net.Conn, error) {
			return func(ctx context.Context, network string, to M.Socksaddr) (net.Conn, error) {
				if isOver.Load() {
					again.Add(1)
					if works {
						return world.dial(ctx, network, to)
					}
				}
				return nil, refused
			}
		}
		add("good", test.good, world.dial)
		add("crowded", test.crowded, silent(true))
		add("dead", test.dead, silent(false))
		box := newTestBox(exits...)
		results := BatchURLTest(t.Context(), box, tags, url, 0, time.Second, nil)
		isOver.Store(true)
		AskSilentAgain(t.Context(), box, results, url, time.Second)
		answered := 0
		for i, result := range results {
			if result.Tag != tags[i] {
				t.Errorf("%s: %s in the place of %s", test.name, result.Tag, tags[i])
			}
			if result.Error == nil {
				answered++
			}
		}
		if answered != test.wanted || (again.Load() > 0) != (test.askedAgainOf > 0) || int(again.Load()) < test.askedAgainOf ||
			test.good == 1 && test.crowded == 0 && int(again.Load()) >= test.dead {
			t.Errorf("%s: %d have answered instead of %d, asked again %d times", test.name, answered, test.wanted, again.Load())
		}
	}
}

// The fallback is dead, and the observatory finds a server a while after it has woken, or even after it should have.
func TestURLTestAsksAgain(t *testing.T) {
	world := newWorld(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), noNames)
	const timeout, looks = 3 * time.Second, 1500 * time.Millisecond
	for _, test := range []struct {
		name   string
		after  time.Duration
		hangs  bool // the fallback says nothing instead of refusing
		wanted bool
		over   time.Duration
	}{
		{"soon", 400 * time.Millisecond, false, true, looks}, {"later", 2 * time.Second, false, true, looks + timeout*2/3}, {"too late", time.Hour, false, false, looks + timeout},
		{"soon, and the fallback hangs", 400 * time.Millisecond, true, true, looks}, {"later, and the fallback hangs", 2 * time.Second, true, true, looks + timeout*2/3},
		{"too late, and the fallback hangs", time.Hour, true, false, looks + timeout},
	} {
		var known atomic.Int64
		begin := time.Now()
		box := newTestBox(&outbound{tag: "exit", dial: func(ctx context.Context, network string, to M.Socksaddr) (net.Conn, error) {
			if time.Since(begin) < time.Duration(known.Load()) {
				if test.hangs {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, errors.New("refused")
			}
			return world.dial(ctx, network, to)
		}})
		known.Store(int64(test.after))
		asleep := &observers{blind: map[string]bool{"exit": true}, found: true, looks: looks}
		result := BatchURLTest(t.Context(), box, []string{"exit"}, "http://a.fenosa-test.com/", 1, timeout, asleep)[0]
		if took := time.Since(begin); (result.Error == nil) != test.wanted || asleep.wakes.Load() != 1 || took > test.over {
			t.Errorf("%s: %v after %v, woken %d times", test.name, result.Error, took, asleep.wakes.Load())
		}
	}
}

func TestURLTestWakesObservers(t *testing.T) {
	var delay atomic.Int64
	world := newWorld(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Duration(delay.Load())):
		}
	}), noNames)
	box := newTestBox(&outbound{tag: "exit", dial: world.dial})
	const (
		timeout = 600 * time.Millisecond
		quick   = 0
		slow    = 80 * time.Millisecond
		dead    = 2 * time.Second
		looks   = 300 * time.Millisecond
	)
	for _, test := range []struct {
		name           string
		blind, found   bool
		before, after  time.Duration // how long the chosen server takes, blindly and with the observatory
		wakes          int32
		wanted         bool
		atLeast, below time.Duration // the result
		over           time.Duration // the whole test
	}{
		{name: "the balancer finds a quicker server", blind: true, found: true, before: slow, after: quick, wakes: 1, wanted: true, below: slow, over: time.Second},
		{name: "a connection gets a slower server", blind: true, found: true, before: quick, after: slow, wakes: 1, wanted: true, atLeast: slow, below: timeout, over: time.Second},
		{name: "the balancer finds a dead server", blind: true, found: true, before: quick, after: dead, wakes: 1, wanted: true, below: slow, over: time.Second},
		{name: "the observatory does not start", blind: true, before: quick, after: quick, wakes: 1, wanted: true, below: slow, over: 200 * time.Millisecond},
		{name: "a silent balancer finds a server", blind: true, found: true, before: dead, after: quick, wakes: 1, wanted: true, below: slow, over: 500 * time.Millisecond},
		{name: "the observatory does not start, and the fallback is dead", blind: true, before: dead, after: dead, wakes: 1, over: 900 * time.Millisecond},
		{name: "nothing to find", blind: true, found: true, before: dead, after: dead, wakes: 1, over: 900 * time.Millisecond},
		{name: "no balancer", before: dead, over: 900 * time.Millisecond},
	} {
		delay.Store(int64(test.before))
		asleep := &observers{blind: map[string]bool{"exit": test.blind}, found: test.found, looks: looks, wake: func() { delay.Store(int64(test.after)) }}
		result := BatchURLTest(t.Context(), box, []string{"exit"}, "http://a.fenosa-test.com/", 1, timeout, asleep)[0]
		if took := result.Finished.Sub(result.Started); (result.Error == nil) != test.wanted || asleep.wakes.Load() != test.wakes || took > test.over {
			t.Errorf("%s: %v, woken %d times, over after %v", test.name, result.Error, asleep.wakes.Load(), took)
		}
		if (asleep.heard.Load() > 0) != test.wanted {
			t.Errorf("%s: %d first answers", test.name, asleep.heard.Load())
		}
		if test.wanted && (result.Duration < test.atLeast || result.Duration >= test.below) {
			t.Errorf("%s: %v", test.name, result.Duration)
		}
	}
}
