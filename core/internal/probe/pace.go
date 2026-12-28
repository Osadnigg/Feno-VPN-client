// FenOsa · 2026-12-28 · GPL-3.0

package probe

import (
	"context"
	"sync"
	"time"
)

// quickAnswer is a first answer, with the handshakes before it, that only comes that soon over a line with room for more.
const quickAnswer = 500 * time.Millisecond

// So many balancers look around at once before and after the line has turned out to be quick.
const (
	SomeWakes = 2
	AllWakes  = 8
)

// Pace lets only so many go on at a time: few while nothing is known about the line, and more as soon as a server has answered quickly. On a slow
// line dozens of handshakes at once take so long that servers which work miss their time.
type Pace struct {
	slots chan struct{}
	extra int
	once  sync.Once
}

// NewPace lets some go on at first, and all once the line has turned out to be quick.
func NewPace(some, all int) *Pace {
	p := &Pace{slots: make(chan struct{}, all), extra: all - some}
	for range p.extra {
		p.slots <- struct{}{}
	}
	return p
}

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
	if took <= quickAnswer {
		p.once.Do(func() {
			for range p.extra {
				p.Free()
			}
		})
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
