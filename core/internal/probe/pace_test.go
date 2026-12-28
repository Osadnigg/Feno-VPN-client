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
	for _, step := range []struct {
		what   string
		took   time.Duration
		count  int
		places int
	}{
		{"after the answer of a server next door", time.Millisecond, 1, 3},
		{"on a slow line", 2 * usualAnswer, 3, 2},
		{"on a usual line", usualAnswer, 4, 3},
		{"on a quick line", quickAnswer, 8, 5},
		{"on a line that has become slow", 2 * usualAnswer, 20, 2},
	} {
		for range step.count {
			pace.Heard(step.took)
		}
		if got := places(); got != step.places {
			t.Errorf("%d %s", got, step.what)
		}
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
