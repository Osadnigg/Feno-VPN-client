// FenOsa · 2026-12-28 · GPL-3.0

package probe

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestPace(t *testing.T) {
	pace := NewPace(2, 3, 5)
	places := func() (count int) {
		over, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		for pace.Take(over) {
			count++
		}
		for range count {
			pace.Free()
		}
		return count
	}
	if got := places(); got != 2 {
		t.Errorf("%d at first", got)
	}
	pace.Heard(2 * usualAnswer)
	if got := places(); got != 2 {
		t.Errorf("%d on a slow line", got)
	}
	for range 3 {
		pace.Heard(2 * quickAnswer)
	}
	if got := places(); got != 3 {
		t.Errorf("%d on a usual line", got)
	}
	for range 3 {
		pace.Heard(quickAnswer / 2)
		pace.Heard(2 * quickAnswer)
	}
	if got := places(); got != 5 {
		t.Errorf("%d on a quick line", got)
	}
}

func TestFewFirst(t *testing.T) {
	for count := range 40 {
		var all []int
		for i := range count {
			all = append(all, i)
		}
		first, rest := FewFirst(all, 12)
		if both := slices.Sorted(slices.Values(slices.Concat(first, rest))); len(first) != min(count, 12) || !slices.Equal(both, all) {
			t.Errorf("%d: %v and %v", count, first, rest)
		}
	}
}
