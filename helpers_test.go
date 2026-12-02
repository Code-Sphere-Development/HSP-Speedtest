package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

var testNow = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

const (
	ms = time.Millisecond
	// A documentation address: it must never appear in anything published.
	secretIP = "203.0.113.9"
)

// fakeSink records what the plugin reports to the core.
type fakeSink struct {
	mu      sync.Mutex
	devices []pluginsdk.Device
	states  []stateCall
	logs    []string
}

type stateCall struct {
	ExtID    string
	Avail    pluginsdk.Availability
	Reason   string
	Reported any
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append(s.devices, d)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, stateCall{id, a, reason, rep})
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := level + " " + format
	for _, a := range args {
		switch v := a.(type) {
		case error:
			line += " " + v.Error()
		case string:
			line += " " + v
		}
	}
	s.logs = append(s.logs, line)
}

func (s *fakeSink) last(key string) (stateCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.states) - 1; i >= 0; i-- {
		if s.states[i].ExtID == capID(key) {
			return s.states[i], true
		}
	}
	return stateCall{}, false
}

// value is the last reported "value" of a capability (nil if none).
func (s *fakeSink) value(t *testing.T, key string) any {
	t.Helper()
	st, ok := s.last(key)
	if !ok || st.Avail != pluginsdk.Available {
		return nil
	}
	return st.Reported.(map[string]any)["value"]
}

func (s *fakeSink) logLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.logs...)
}

// everything is all published data and logs as one string.
func (s *fakeSink) everything() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"devices": s.devices, "states": s.states, "logs": s.logs})
	return string(b)
}

func (s *fakeSink) count(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, st := range s.states {
		if st.ExtID == capID(key) {
			n++
		}
	}
	return n
}

// fakeMeasurer is a scriptable measurer.
type fakeMeasurer struct {
	mu         sync.Mutex
	servers    []serverInfo
	serversErr error
	byID       map[string]serverInfo
	byIDErr    error
	isp        string

	ping     func(ctx context.Context, s serverInfo) ([]time.Duration, error)
	download func(ctx context.Context, s serverInfo) (float64, error)
	upload   func(ctx context.Context, s serverInfo) (float64, error)

	serversCalls, serverCalls int
	pingServers               []string // server ID of each ping
	downloads, uploads        int
	deadlines                 map[string]time.Duration // kind -> time left at the call
	running, maxRunning       atomic.Int32
}

var okSamples = []time.Duration{20 * ms, 30 * ms, 25 * ms}

func newFake(servers ...serverInfo) *fakeMeasurer {
	return &fakeMeasurer{servers: servers, isp: "ExampleNet", deadlines: map[string]time.Duration{}}
}

func srv(id string, latency time.Duration) serverInfo {
	return serverInfo{ID: id, Sponsor: "Sponsor" + id, Name: "Stadt", Country: "Germany", Latency: latency}
}

func (f *fakeMeasurer) noteDeadline(ctx context.Context, kind string) {
	if d, ok := ctx.Deadline(); ok {
		f.mu.Lock()
		f.deadlines[kind] = time.Until(d)
		f.mu.Unlock()
	}
}

func (f *fakeMeasurer) Servers(ctx context.Context) ([]serverInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serversCalls++
	return append([]serverInfo(nil), f.servers...), f.serversErr
}

func (f *fakeMeasurer) Server(ctx context.Context, id string) (serverInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serverCalls++
	if f.byIDErr != nil {
		return serverInfo{}, f.byIDErr
	}
	if s, ok := f.byID[id]; ok {
		return s, nil
	}
	return serverInfo{}, errors.New("not found")
}

func (f *fakeMeasurer) Ping(ctx context.Context, s serverInfo) ([]time.Duration, error) {
	n := f.running.Add(1)
	defer f.running.Add(-1)
	for {
		m := f.maxRunning.Load()
		if n <= m || f.maxRunning.CompareAndSwap(m, n) {
			break
		}
	}
	f.noteDeadline(ctx, "ping")
	f.mu.Lock()
	f.pingServers = append(f.pingServers, s.ID)
	fn := f.ping
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	return okSamples, nil
}

func (f *fakeMeasurer) Download(ctx context.Context, s serverInfo) (float64, error) {
	f.noteDeadline(ctx, "download")
	f.mu.Lock()
	f.downloads++
	fn := f.download
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	return 93.456, nil
}

func (f *fakeMeasurer) Upload(ctx context.Context, s serverInfo) (float64, error) {
	f.noteDeadline(ctx, "upload")
	f.mu.Lock()
	f.uploads++
	fn := f.upload
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, s)
	}
	return 11.04, nil
}

func (f *fakeMeasurer) ISP(context.Context) string { return f.isp }

func (f *fakeMeasurer) pings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pingServers...)
}

func (f *fakeMeasurer) setPing(fn func(context.Context, serverInfo) ([]time.Duration, error)) {
	f.mu.Lock()
	f.ping = fn
	f.mu.Unlock()
}

func failPing(context.Context, serverInfo) ([]time.Duration, error) {
	return nil, errors.New("Get \"http://" + secretIP + ":8080/latency.txt\": dial tcp " + secretIP + ":8080: i/o timeout")
}

// newTestSession is a session on a fake with a controllable clock.
func newTestSession(f *fakeMeasurer, cfg config) (*session, *fakeSink, *time.Time) {
	sink := &fakeSink{}
	now := testNow
	s := newSession(f, sink, "de", cfg, func() time.Time { return now })
	return s, sink, &now
}

var defaultCfg = config{PingMinutes: 5}

// fakeTicks stands in for time.Ticker: tests fire the ticks.
type fakeTicks struct {
	mu      sync.Mutex
	chans   map[time.Duration]chan time.Time
	order   []time.Duration
	stopped int
}

func newFakeTicks() *fakeTicks { return &fakeTicks{chans: map[time.Duration]chan time.Time{}} }

func (f *fakeTicks) tick(d time.Duration) (<-chan time.Time, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan time.Time, 1)
	f.chans[d] = ch
	f.order = append(f.order, d)
	return ch, func() { f.mu.Lock(); f.stopped++; f.mu.Unlock() }
}

func (f *fakeTicks) requested() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.order...)
}

func (f *fakeTicks) fire(t *testing.T, d time.Duration) {
	t.Helper()
	waitFor(t, "ticker "+d.String(), func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.chans[d] != nil
	})
	f.mu.Lock()
	ch := f.chans[d]
	f.mu.Unlock()
	ch <- time.Now()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// newTestHandler starts a handler on a fake in manual mode (no loop).
func newTestHandler(t *testing.T, f *fakeMeasurer, locale, rawCfg string) (*handler, *fakeSink) {
	t.Helper()
	sink := &fakeSink{}
	h := &handler{locale: locale, manual: true, newMeasurer: func() measurer { return f },
		now: func() time.Time { return testNow }}
	if err := h.start(context.Background(), sink, json.RawMessage(rawCfg)); err != nil {
		t.Fatal(err)
	}
	return h, sink
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	var pe *pluginsdk.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return "?"
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
