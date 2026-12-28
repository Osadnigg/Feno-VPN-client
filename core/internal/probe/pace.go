// FenOsa · 2026-12-28 · GPL-3.0

package probe

import (
	"context"
	"sync"
	"time"
)

// A first answer, with the handshakes before it, comes that soon only over a line with room for more.
const (
	quickAnswer = 500 * time.Millisecond
	usualAnswer = 1500 * time.Millisecond
)

// Pace lets only so many go on at a time: few while nothing is known about the line, and more as soon as a server has answered in good time. On
// a slow line dozens of handshakes at once take so long that servers which work miss their time.
type Pace struct {
	slots     chan struct{}
	some, all int
	mu        sync.Mutex
	open      int // how many may go on now
}

// NewPace lets a few go on at first, some over a usual line, and all over a quick one.
func NewPace(few, some, all int) *Pace {
	p := &Pace{slots: make(chan struct{}, all), some: some, all: all, open: few}
	for range all - few {
		p.slots <- struct{}{}
	}
	return p
}

// WakePace is how many balancers may look around at once. Each may have dozens of servers and asks all of them.
func WakePace() *Pace { return NewPace(1, 2, 8) }

// Take waits for a place, and is false when the context ends first.
func (p *Pace) Take(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case p.slots <- struct{}{}:
		return true
	}
}

func (p *Pace) Free() { <-p.slots }

// Heard tells how long the first answer of a server took.
func (p *Pace) Heard(took time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	wanted := p.open
	if took <= quickAnswer {
		wanted = p.all
	} else if took <= usualAnswer {
		wanted = max(wanted, p.some)
	}
	for ; p.open < wanted; p.open++ {
		p.Free()
	}
}

// FewFirst splits a list in two: a few from all over it, and the rest.
func FewFirst[T any](all []T, few int) (first, rest []T) {
	if len(all) <= few {
		return all, nil
	}
	for i, one := range all {
		if i*few/len(all) == len(first) {
			first = append(first, one)
		} else {
			rest = append(rest, one)
		}
	}
	return first, rest
}
