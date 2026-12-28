// FenOsa · 2026-12-23 · GPL-3.0

// Package testenv builds what a batch of tests runs against: either the box that is connected now, or a box made for
// the batch together with the Xray instances that it dials through.
package testenv

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"FenOsaCore/internal/probe"
	"FenOsaCore/internal/xray"

	"github.com/xtls/xray-core/core"
)

// Env is a started box and the tags to test in it.
type Env[B probe.Box] struct {
	Box  B
	Tags []string

	closeBox func() // nil for a box that belongs to somebody else
	xray     instances
	wakes    *probe.Pace
}

// The tests of a batch ask its environment which exits have a balancer that chooses blindly.
var _ probe.Observers = (*Env[probe.Box])(nil)

// Close stops the instances before the box, because they look names up through it.
func (e *Env[B]) Close() {
	e.xray.close()
	if e.closeBox != nil {
		e.closeBox()
	}
}

// Current is the running box. It is tested as a whole, through "proxy" if there is such an outbound and through the
// default one otherwise; which tags the window asked about makes no difference.
func Current[B probe.Box](box B, _ []string, useDefaultOutbound bool) *Env[B] {
	const selected = "proxy"
	if _, exists := box.Outbound().Outbound(selected); exists && !useDefaultOutbound {
		return &Env[B]{Box: box, Tags: []string{selected}}
	}
	return &Env[B]{Box: box, Tags: defaultTag(box)}
}

func defaultTag(box probe.Box) []string {
	return []string{box.Outbound().Default().Tag()}
}

// Request describes the environment of one batch.
type Request struct {
	NeedXray           bool   // start XrayConfig, which the window generated for all tags together
	XrayConfig         string // must start, or there is no environment
	XrayFullConfigs    []string
	XrayDNSStrategy    string
	Tags               []string
	UseDefaultOutbound bool // test the default outbound instead of Tags
	QuietObservers     bool // leave the observatories in XrayFullConfigs asleep until Wake
}

// Prepare starts the Xray instances and then the box. The instances look names up through the box, so build has to
// publish the context of its box after creating it and before starting it. If a complete config of the user does not
// start, only the tags that lead to it fail.
func Prepare[B probe.Box](request Request, egress func() (string, uint32),
	build func(publish func(context.Context)) (B, func(), error)) (*Env[B], error) {
	env := &Env[B]{Tags: request.Tags, wakes: probe.WakePace()}
	ready := false
	defer func() {
		if !ready {
			env.Close()
		}
	}()

	var boxCtx xray.BoxContext
	failed, err := env.xray.start(request, xray.Preparer(egress, request.XrayDNSStrategy, boxCtx.Get))
	if err != nil {
		return nil, err
	}
	if env.Box, env.closeBox, err = build(boxCtx.Publish); err != nil {
		env.closeBox = nil
		return nil, err
	}
	if request.UseDefaultOutbound {
		env.Tags = defaultTag(env.Box)
	}
	if len(failed) > 0 {
		failures, err := probe.MapXrayFailures(env.Box, env.Tags, failed)
		if err != nil {
			return nil, err
		}
		failures.Register(env.Box.Context())
	}
	ready = true
	return env, nil
}

// Blind tells whether an observatory behind the tag sleeps. Its balancer takes the fallback then, and that alone may be dead.
func (e *Env[B]) Blind(tag string) bool { return len(e.sleepers(tag)) > 0 }

// Wake wakes the observatories behind the tag, and tells when their balancers will know which of their servers work.
func (e *Env[B]) Wake(ctx context.Context, tag string) (known time.Time, ok bool) {
	var mu sync.Mutex
	var wait sync.WaitGroup
	for _, n := range e.sleepers(tag) {
		wait.Go(func() {
			if at, woke := e.xray.complete.Wake(ctx, n); woke {
				mu.Lock()
				defer mu.Unlock()
				ok = true
				if at.After(known) {
					known = at
				}
			}
		})
	}
	wait.Wait()
	return known, ok
}

// Wakes is how many balancers may look around at once: more over a quick line.
func (e *Env[B]) Wakes() *probe.Pace { return e.wakes }

func (e *Env[B]) Heard(took time.Duration) {
	if e.wakes != nil {
		e.wakes.Heard(took)
	}
}

// sleepers are the places of the complete configs behind the tag that have started with a sleeping observatory.
func (e *Env[B]) sleepers(tag string) []int {
	if len(e.xray.asleep) == 0 {
		return nil
	}
	var places []int
	for _, bridge := range probe.FullConfigsBehind(e.Box, tag) {
		if n, ok := e.xray.asleep[bridge]; ok {
			places = append(places, n)
		}
	}
	return places
}

// instances are the Xray instances of one environment.
type instances struct {
	generated *core.Instance
	complete  *xray.Probes
	asleep    map[netip.AddrPort]int // the bridges in front of the complete configs with a sleeping observatory
}

// start returns the bridges in front of the complete configs that did not start, with the reasons. The caller closes
// what has started, also after an error.
func (i *instances) start(request Request, prepare xray.Prepare) (failed map[netip.AddrPort]error, err error) {
	if request.NeedXray {
		if i.generated, err = xray.StartProbe(request.XrayConfig, prepare); err != nil {
			return nil, err
		}
	}
	var reasons []error
	i.complete, reasons = xray.StartProbes(request.XrayFullConfigs, prepare, request.QuietObservers)
	failed = make(map[netip.AddrPort]error)
	for n, reason := range reasons {
		if reason == nil {
			continue
		}
		bridge, found := probe.FullConfigBridge(request.XrayFullConfigs[n])
		if !found {
			return nil, reason
		}
		failed[bridge] = reason
	}
	i.asleep = make(map[netip.AddrPort]int)
	for n, config := range i.complete.Asleep() {
		if bridge, found := probe.FullConfigBridge(config); found {
			i.asleep[bridge] = n
		}
	}
	return failed, nil
}

func (i *instances) close() {
	if i.complete != nil {
		i.complete.Close()
	}
	if i.generated != nil {
		_ = i.generated.Close()
	}
}
