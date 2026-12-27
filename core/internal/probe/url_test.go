// FenOsa · 2026-12-23 · GPL-3.0

package probe

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
		{path: "/", requests: 2},
		{path: "/slow-start", requests: 2, notLonger: 90 * time.Millisecond},
		{path: "/once", requests: 2, over: 250 * time.Millisecond},
		{path: "/dead", error: "context deadline exceeded", requests: 1},
		{path: "/moved", requests: 2},
		{path: "/endless", requests: 2, over: 250 * time.Millisecond},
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
	found bool
	wake  func()
}

func (o *observers) Blind(tag string) bool { return o.blind[tag] }

func (o *observers) Wake(context.Context, string) bool {
	o.wakes.Add(1)
	if o.wake != nil {
		o.wake()
	}
	return o.found
}

func TestURLTestWakesObservers(t *testing.T) {
	var works atomic.Bool
	world := newWorld(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if !works.Load() {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
	}), noNames)
	box := newTestBox(&outbound{tag: "exit", dial: world.dial})
	const timeout = 600 * time.Millisecond
	for _, test := range []struct {
		name                        string
		works, blind, found, wanted bool
		wakes                       int32
		over                        time.Duration
	}{
		{name: "it answers at once", works: true, blind: true, wanted: true, over: 300 * time.Millisecond},
		{name: "the balancer finds another server", blind: true, found: true, wanted: true, wakes: 1, over: 500 * time.Millisecond},
		{name: "nothing to find", blind: true, wakes: 1, over: 400 * time.Millisecond},
		{name: "no balancer", over: 900 * time.Millisecond},
	} {
		works.Store(test.works)
		asleep := &observers{blind: map[string]bool{"exit": test.blind}, found: test.found, wake: func() { works.Store(test.found) }}
		result := BatchURLTest(t.Context(), box, []string{"exit"}, "http://a.fenosa-test.com/", 1, timeout, asleep)[0]
		if took := result.Finished.Sub(result.Started); (result.Error == nil) != test.wanted || asleep.wakes.Load() != test.wakes || took > test.over {
			t.Errorf("%s: %v, woken %d times, over after %v", test.name, result.Error, asleep.wakes.Load(), took)
		}
	}
}
