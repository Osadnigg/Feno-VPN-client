// FenOsa · 2026-12-30 · GPL-3.0

// Package firstway tries several ways to do the same thing and takes the first that works.
package firstway

import (
	"context"
	"time"
)

// Pause is how long a server may be silent before the next one is asked too. A dead one often says nothing at all.
const Pause = 2500 * time.Millisecond

type result[T any] struct {
	value T
	at    int
	ok    bool
}

// Take begins with the first of count ways, and goes on to the next one when it has failed or is silent for the pause. It returns
// what the first good one brought, and which it was; -1: none. All others are over when it returns, for the caller may take away what
// they use.
func Take[T any](ctx context.Context, count int, pause time.Duration, try func(ctx context.Context, n int) (T, bool)) (T, int) {
	ctx, cancel := context.WithCancel(ctx)
	results := make(chan result[T], count)
	begun, open := 0, 0
	defer func() {
		cancel()
		for ; open > 0; open-- {
			<-results
		}
	}()
	begin := func() {
		if begun == count || ctx.Err() != nil {
			return
		}
		n := begun
		begun++
		open++
		go func() {
			value, ok := try(ctx, n)
			results <- result[T]{value, n, ok}
		}()
	}

	var none T
	begin()
	for open > 0 {
		silence := time.NewTimer(pause)
		select {
		case <-silence.C:
			begin()
		case one := <-results:
			silence.Stop()
			open--
			if one.ok {
				return one.value, one.at
			}
			begin()
		}
	}
	return none, -1
}
