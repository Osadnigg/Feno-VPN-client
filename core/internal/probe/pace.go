// FenOsa · 2026-12-28 · GPL-3.0

package probe

import (
	"context"
	"slices"
	"sync"
	"time"
)

// What most servers need for their first answer, with the handshakes before it, tells how much room the line has.
const (
	quickAnswer = 600 * time.Millisecond
	usualAnswer = 1200 * time.Millisecond

	enoughAnswers = 3 // one alone may come from a server next door
)

// Pace lets only so many go on at a time: few while nothing is known about the line, and more when most servers answer in good time. On a slow
// line dozens of handshakes at once take so long that servers which work miss their time. The quickest answer says nothing about that: a server
// may be near, or in the network of the user, and all the others still share a slow line.
type Pace struct {
	few, some, all int

	mu      sync.Mutex
	taken   int
	answers []time.Duration // sorted
	news    chan struct{}   // closed when there may be a place
}

// NewPace lets a few go on at first, some over a usual line, and all over a quick one.
func NewPace(few, some, all int) *Pace {
	return &Pace{few: few, some: some, all: all, news: make(chan struct{})}
}

// WakePace is how many balancers may look around at once. Each may have dozens of servers and asks all of them.
func WakePace() *Pace { return NewPace(1, 2, 8) }

// Take waits for a place, and is false when the context ends first.
func (p *Pace) Take(ctx context.Context) bool {
	for ctx.Err() == nil {
		p.mu.Lock()
		if p.taken < p.places() {
			p.taken++
			p.mu.Unlock()
			return true
		}
		news := p.news
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-news:
		}
	}
	return false
}

func (p *Pace) Free() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.taken--
	p.tell()
}

// Heard tells how long the first answer of a server took.
func (p *Pace) Heard(took time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	at, _ := slices.BinarySearch(p.answers, took)
	p.answers = slices.Insert(p.answers, at, took)
	p.tell()
}

func (p *Pace) places() int {
	count := len(p.answers)
	if count == 0 {
		return p.few
	}
	switch most := p.answers[count/2]; {
	case most <= quickAnswer && count >= enoughAnswers:
		return p.all
	case most <= usualAnswer:
		return p.some
	}
	return p.few
}

func (p *Pace) tell() {
	close(p.news)
	p.news = make(chan struct{})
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
