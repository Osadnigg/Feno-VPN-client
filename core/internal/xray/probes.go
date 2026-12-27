// FenOsa · 2026-12-26 · GPL-3.0

package xray

import (
	"context"
	"iter"
	"sync"
	"time"

	"github.com/xtls/xray-core/app/observatory"
	"github.com/xtls/xray-core/app/observatory/burst"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
)

// observationTime is enough for a server that is worth having: a handshake and a request take five or six trips there and back, and dozens of
// servers are asked at once. After 1.5 seconds every other balancer still took its fallback.
const observationTime = 2500 * time.Millisecond

// wakesAtOnce is how many configs look around together. One may have dozens of servers and asks all of them.
const wakesAtOnce = 8

// Probes are the instances of one test, one per config.
type Probes struct {
	configs   []string
	prepare   Prepare
	instances []*core.Instance // nil for a config that did not start
	asleep    []bool           // the config has an observatory, and it does nothing until Wake

	waking []sync.Mutex // one per config
	awake  []bool
	slots  chan struct{}
}

// StartProbes starts one probe per config. errs has the reason for every config that did not start. With quiet the
// observatories stay asleep, and balancers take what they take before anything is known.
func StartProbes(configs []string, prepare func(*core.Instance) error, quiet bool) (probes *Probes, errs []error) {
	count := len(configs)
	probes = &Probes{
		configs: configs, prepare: prepare, instances: make([]*core.Instance, count), asleep: make([]bool, count),
		waking: make([]sync.Mutex, count), awake: make([]bool, count), slots: make(chan struct{}, wakesAtOnce),
	}
	errs = make([]error, count)
	startAll(count, func(i int) bool {
		parsed, err := parse(configs[i])
		if err == nil {
			quieted := quiet && sendToSleep(parsed)
			probes.instances[i], err = startProbe(parsed, prepare)
			probes.asleep[i] = quieted && err == nil
		}
		errs[i] = err
		return true
	})
	return probes, errs
}

func (p *Probes) Close() {
	for _, instance := range p.instances {
		if instance != nil {
			_ = instance.Close()
		}
	}
}

// Asleep goes through the configs that have started with a sleeping observatory.
func (p *Probes) Asleep() iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		for i, config := range p.configs {
			if p.asleep[i] && !yield(i, config) {
				return
			}
		}
	}
}

// Wake puts an instance with a working observatory in the place of the one with a sleeping one, gives it time to ask around and tells whether it
// runs. Several tests may ask for it at the same time: the first one wakes it, and the others wait. What it has found shows only in where its
// balancer leads: Xray writes its list without a lock for readers.
func (p *Probes) Wake(ctx context.Context, i int) bool {
	p.waking[i].Lock()
	defer p.waking[i].Unlock()
	if p.awake[i] {
		return p.instances[i] != nil
	}
	select {
	case <-ctx.Done():
		return false
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	}
	p.awake[i] = true
	_ = p.instances[i].Close() // it has the ports
	p.instances[i] = nil
	instance, err := StartProbe(p.configs[i], p.prepare)
	if err != nil {
		return false
	}
	p.instances[i] = instance
	select {
	case <-ctx.Done():
		return false
	case <-time.After(observationTime):
		return true
	}
}

// sendToSleep leaves the observatories of a config without anything to observe. They have to stay, or its balancers would not start.
func sendToSleep(config *core.Config) (found bool) {
	for i, app := range config.App {
		settings, err := app.GetInstance()
		if err != nil {
			continue
		}
		switch settings := settings.(type) {
		case *observatory.Config:
			settings.SubjectSelector = nil
			config.App[i], found = serial.ToTypedMessage(settings), true
		case *burst.Config:
			settings.SubjectSelector = nil
			config.App[i], found = serial.ToTypedMessage(settings), true
		}
	}
	return found
}
