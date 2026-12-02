package main

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"
)

// serverInfo is a Speedtest.net server as the plugin needs it. raw is the
// adapter's own handle (opaque to the plugin logic).
type serverInfo struct {
	ID, Sponsor, Name, Country string
	Latency                    time.Duration // from the list; <= 0 means it did not answer
	raw                        any
}

// measurer is what the plugin needs from Speedtest.net. The production
// implementation wraps github.com/showwin/speedtest-go (adapter.go); the
// logic tests use a fake. Every method observes ctx.
type measurer interface {
	// Servers returns the nearby servers, each with a measured latency.
	Servers(ctx context.Context) ([]serverInfo, error)
	// Server returns the server with the given ID.
	Server(ctx context.Context, id string) (serverInfo, error)
	// Ping returns the round-trip times of a ping run (at least one).
	Ping(ctx context.Context, s serverInfo) ([]time.Duration, error)
	// Download and Upload return the speed in Mbit/s.
	Download(ctx context.Context, s serverInfo) (float64, error)
	Upload(ctx context.Context, s serverInfo) (float64, error)
	// ISP returns the name of the internet provider ("" if unknown). It
	// never returns the external IP address or the position.
	ISP(ctx context.Context) string
}

var errNoSamples = errors.New("no ping answered")

// medianMs is the median of the samples in milliseconds, rounded to 0.1 ms.
func medianMs(samples []time.Duration) float64 {
	if len(samples) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), samples...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	var m time.Duration
	if n := len(s); n%2 == 1 {
		m = s[n/2]
	} else {
		m = (s[n/2-1] + s[n/2]) / 2
	}
	return roundTenth(float64(m) / float64(time.Millisecond))
}

// jitterMs is the mean absolute difference of consecutive samples in
// milliseconds, rounded to 0.1 ms (0 for fewer than two samples).
func jitterMs(samples []time.Duration) float64 {
	if len(samples) < 2 {
		return 0
	}
	var sum time.Duration
	for i := 1; i < len(samples); i++ {
		d := samples[i] - samples[i-1]
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return roundTenth(float64(sum) / float64(len(samples)-1) / float64(time.Millisecond))
}

func roundTenth(f float64) float64 { return math.Round(f*10) / 10 }

// pickBest returns the server with the lowest positive latency (the first
// one on a tie).
func pickBest(servers []serverInfo) (serverInfo, bool) {
	var best serverInfo
	found := false
	for _, s := range servers {
		if s.Latency <= 0 {
			continue
		}
		if !found || s.Latency < best.Latency {
			best, found = s, true
		}
	}
	return best, found
}
