// FenOsa · 2026-12-30 · GPL-3.0

package firstway

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTake(t *testing.T) {
	const silent, fails, works = 0, 1, 2
	for _, c := range []struct {
		name string
		ways []int
		want int
		took time.Duration
	}{
		{"the first one works", []int{works, works}, 0, 0},
		{"a refusal costs no time", []int{fails, fails, works}, 2, 0},
		{"a silent one costs the pause", []int{silent, works}, 1, time.Second},
		{"nobody works", []int{fails, fails}, -1, 0},
		{"nobody answers", []int{silent, silent}, -1, time.Minute},
		{"nobody is there", nil, -1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				var open atomic.Int32
				begin := time.Now()
				value, at := Take(ctx, len(c.ways), time.Second, func(ctx context.Context, n int) (int, bool) {
					open.Add(1)
					defer open.Add(-1)
					if c.ways[n] == silent {
						<-ctx.Done()
					}
					return n, c.ways[n] == works
				})
				if at != c.want || at >= 0 && value != at || time.Since(begin) != c.took {
					t.Errorf("took %d (%d) after %v", at, value, time.Since(begin))
				}
				if open.Load() != 0 {
					t.Error("others still go on")
				}
			})
		})
	}
}
