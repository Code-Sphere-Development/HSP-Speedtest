package main

import (
	"testing"
	"time"
)

func TestMedianAndJitter(t *testing.T) {
	for _, tc := range []struct {
		name           string
		in             []time.Duration
		median, jitter float64
	}{
		{"empty", nil, 0, 0},
		{"one", []time.Duration{12 * ms}, 12, 0},
		{"odd, unsorted", []time.Duration{50 * ms, 10 * ms, 30 * ms}, 30, 30},
		{"even", []time.Duration{10 * ms, 20 * ms, 30 * ms, 40 * ms}, 25, 10},
		{"outlier does not move the median", []time.Duration{20 * ms, 21 * ms, 400 * ms, 19 * ms, 20 * ms}, 20, 190.5},
		{"rounded to 0.1 ms", []time.Duration{10_040 * time.Microsecond, 10_080 * time.Microsecond}, 10.1, 0},
	} {
		if got := medianMs(tc.in); got != tc.median {
			t.Errorf("%s: median %v, want %v", tc.name, got, tc.median)
		}
		if got := jitterMs(tc.in); got != tc.jitter {
			t.Errorf("%s: jitter %v, want %v", tc.name, got, tc.jitter)
		}
	}
	// medianMs must not reorder the caller's samples (jitter depends on the order).
	in := []time.Duration{3 * ms, 1 * ms, 2 * ms}
	medianMs(in)
	if in[0] != 3*ms || in[1] != 1*ms || in[2] != 2*ms {
		t.Fatalf("samples reordered: %v", in)
	}
}

func TestPickBest(t *testing.T) {
	list := []serverInfo{srv("1", 30*ms), srv("2", -1), srv("3", 10*ms), srv("4", 10*ms), srv("5", 0)}
	if best, ok := pickBest(list); !ok || best.ID != "3" {
		t.Fatalf("best: %+v %v", best, ok)
	}
	if _, ok := pickBest([]serverInfo{srv("1", -1), srv("2", 0)}); ok {
		t.Fatal("a server that did not answer was picked")
	}
	if _, ok := pickBest(nil); ok {
		t.Fatal("picked from nothing")
	}
}
