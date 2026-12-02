package main

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// startLoop starts a handler with the real loop, a fake measurer and fake
// tickers.
func startLoop(t *testing.T, f *fakeMeasurer, rawCfg string) (*handler, *fakeSink, *fakeTicks, context.CancelFunc) {
	t.Helper()
	sink := &fakeSink{}
	ticks := newFakeTicks()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &handler{newMeasurer: func() measurer { return f }, tick: ticks.tick, now: func() time.Time { return testNow }}
	if err := h.start(ctx, sink, json.RawMessage(rawCfg)); err != nil {
		t.Fatal(err)
	}
	return h, sink, ticks, cancel
}

func waitPings(t *testing.T, f *fakeMeasurer, n int) {
	t.Helper()
	waitFor(t, "ping runs", func() bool { return len(f.pings()) >= n })
}

func TestIntervalScheduling(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	_, _, ticks, _ := startLoop(t, f, `{"ping_minutes":7}`)
	// A ping run starts at once, without waiting for the first interval.
	waitPings(t, f, 1)
	ticks.fire(t, 7*time.Minute)
	waitPings(t, f, 2)
	ticks.fire(t, 7*time.Minute)
	waitPings(t, f, 3)
	// Full test disabled (0): only the ping ticker exists and no data was transferred.
	if got := ticks.requested(); len(got) != 1 || got[0] != 7*time.Minute {
		t.Fatalf("tickers: %v", got)
	}
	if f.downloads != 0 || f.uploads != 0 {
		t.Fatal("full test ran although disabled")
	}
}

func TestFullTestInterval(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	_, sink, ticks, _ := startLoop(t, f, `{"ping_minutes":5,"full_test_hours":6}`)
	waitPings(t, f, 1)
	if got := ticks.requested(); len(got) != 2 || got[0] != 5*time.Minute || got[1] != 6*time.Hour {
		t.Fatalf("tickers: %v", got)
	}
	// The start does not run a full test (it uses a lot of data).
	if f.downloads != 0 {
		t.Fatal("full test at start")
	}
	ticks.fire(t, 6*time.Hour)
	waitFor(t, "full test", func() bool { return sink.value(t, keyUpload) != nil })
	if sink.value(t, keyDownload) != 93.5 {
		t.Errorf("download %v", sink.value(t, keyDownload))
	}
}

func TestButtonsRunEvenWithFullTestOff(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	h, sink, _, _ := startLoop(t, f, `{}`)
	waitPings(t, f, 1)

	if err := h.Command(context.Background(), capID(keyRunPing), "press", nil); err != nil {
		t.Fatal(err)
	}
	waitPings(t, f, 2)
	if f.downloads != 0 {
		t.Fatal("ping button ran the full test")
	}

	if err := h.Command(context.Background(), capID(keyRunFull), "press", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "full test", func() bool { return sink.value(t, keyUpload) != nil })
	if f.downloads != 1 || f.uploads != 1 {
		t.Fatalf("downloads %d, uploads %d", f.downloads, f.uploads)
	}
}

func TestNoOverlap(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	gate := make(chan struct{})
	var once sync.Once
	f.setPing(func(ctx context.Context, _ serverInfo) ([]time.Duration, error) {
		first := false
		once.Do(func() { first = true })
		if first {
			select {
			case <-gate:
			case <-ctx.Done():
			}
		}
		return okSamples, nil
	})
	h, _, ticks, _ := startLoop(t, f, `{"full_test_hours":1}`)
	waitFor(t, "first ping started", func() bool { return len(f.pings()) == 1 })

	// While the first run is blocked: five presses, ticks of both intervals.
	for i := 0; i < 5; i++ {
		_ = h.Command(context.Background(), capID(keyRunPing), "press", nil)
		_ = h.Command(context.Background(), capID(keyRunFull), "press", nil)
	}
	ticks.fire(t, 5*time.Minute)
	ticks.fire(t, time.Hour)
	time.Sleep(50 * time.Millisecond)
	if len(f.pings()) != 1 {
		t.Fatalf("a second measurement started during the first: %v", f.pings())
	}
	close(gate)

	// Queued once each: tick + press for ping (2 runs), tick + press for full (2 full rounds, each with a ping).
	waitFor(t, "queued runs", func() bool { return len(f.pings()) >= 5 })
	time.Sleep(100 * time.Millisecond)
	if n := len(f.pings()); n != 5 {
		t.Fatalf("%d ping runs, want 5 (1 + 2 + 2)", n)
	}
	if f.downloads != 2 || f.uploads != 2 {
		t.Fatalf("downloads %d, uploads %d, want 2 each", f.downloads, f.uploads)
	}
	if m := f.maxRunning.Load(); m != 1 {
		t.Fatalf("%d measurements at the same time", m)
	}
}

func TestShutdownEndsLoop(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	h, _, ticks, cancel := startLoop(t, f, `{"full_test_hours":1}`)
	waitPings(t, f, 1)
	h.mu.Lock()
	done := h.done
	h.mu.Unlock()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop still running after cancel")
	}
	waitFor(t, "tickers stopped", func() bool {
		ticks.mu.Lock()
		defer ticks.mu.Unlock()
		return ticks.stopped == 2
	})
}

func TestShutdownInterruptsRunningMeasurement(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	started := make(chan struct{})
	f.setPing(func(ctx context.Context, _ serverInfo) ([]time.Duration, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	h, sink, _, cancel := startLoop(t, f, `{}`)
	<-started
	h.mu.Lock()
	done := h.done
	h.mu.Unlock()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not end")
	}
	if _, ok := sink.last(keyReachable); ok {
		t.Error("shutdown reported")
	}
}

func TestConfigChanged(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	h, sink, ticks, _ := startLoop(t, f, `{"ping_minutes":5}`)
	waitPings(t, f, 1)
	ctx := context.Background()

	// The same configuration changes nothing.
	if err := h.ConfigChanged(ctx, json.RawMessage(`{"ping_minutes":5,"full_test_hours":0,"server_id":""}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if len(f.pings()) != 1 || len(sink.devices) != 1 {
		t.Fatalf("same config restarted: %d pings, %d devices", len(f.pings()), len(sink.devices))
	}

	// A new interval takes effect without a restart of the plugin: a new loop, a first run at once.
	if err := h.ConfigChanged(ctx, json.RawMessage(`{"ping_minutes":10,"full_test_hours":2}`)); err != nil {
		t.Fatal(err)
	}
	waitPings(t, f, 2)
	waitFor(t, "new tickers", func() bool { return len(ticks.requested()) == 3 })
	if got := ticks.requested(); got[1] != 10*time.Minute || got[2] != 2*time.Hour {
		t.Fatalf("tickers: %v", got)
	}
	ticks.fire(t, 10*time.Minute)
	waitPings(t, f, 3)
	if f.maxRunning.Load() != 1 {
		t.Fatal("old and new loop measured at once")
	}

	// An invalid configuration stops measuring and is reported to the core.
	if err := h.ConfigChanged(ctx, json.RawMessage(`{"ping_minutes":0}`)); err == nil {
		t.Fatal("invalid config accepted")
	}
	if st := h.status(); st["configured"] != false {
		t.Fatalf("status: %v", st)
	}
	if err := h.Command(ctx, capID(keyRunPing), "press", nil); codeOf(err) != "unavailable" {
		t.Fatalf("press while unconfigured: %v", err)
	}
	// ... and a valid one starts again.
	n := len(f.pings())
	if err := h.ConfigChanged(ctx, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	waitPings(t, f, n+1)
}

func TestCommandsAndActions(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	h, _ := newTestHandler(t, f, "de", `{}`)
	ctx := context.Background()
	if err := h.Command(ctx, capID(keyPing), "press", nil); codeOf(err) != "invalid_args" {
		t.Errorf("command to a sensor: %v", err)
	}
	if err := h.Command(ctx, capID(keyRunPing), "turn_on", nil); codeOf(err) != "invalid_args" {
		t.Errorf("wrong command: %v", err)
	}
	// Presses are queued at most once per button (manual mode: nothing consumes them).
	for i := 0; i < 3; i++ {
		if err := h.Command(ctx, capID(keyRunPing), "press", nil); err != nil {
			t.Fatal(err)
		}
	}
	s := h.session()
	if len(s.pingReq) != 1 || len(s.fullReq) != 0 {
		t.Fatalf("queue: ping %d, full %d", len(s.pingReq), len(s.fullReq))
	}

	raw, err := h.Action(ctx, "status", nil)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if st["configured"] != true || st["measured"] != false || st["last_error"] != "" {
		t.Errorf("status before a run: %v", st)
	}
	s.pingRound(ctx)
	raw, _ = h.Action(ctx, "status", nil)
	_ = json.Unmarshal(raw, &st)
	if st["measured"] != true || st["reachable"] != true || st["last_success"] != "2026-12-02T10:00:00Z" {
		t.Errorf("status after a run: %v", st)
	}

	raw, err = h.Action(ctx, "run", json.RawMessage(`{"full":true}`))
	if err != nil || string(raw) != `{"requested":true}` || len(s.fullReq) != 1 {
		t.Errorf("run: %s %v", raw, err)
	}
	if _, err := h.Action(ctx, "nope", nil); codeOf(err) != "unknown_action" {
		t.Errorf("unknown action: %v", err)
	}
	if _, _, err := h.Snapshot(ctx, "x"); codeOf(err) != "unsupported" {
		t.Errorf("snapshot: %v", err)
	}
}

func TestInvalidStartConfig(t *testing.T) {
	f := newFake()
	h, sink := newTestHandler(t, f, "de", `{"server_id":"abc"}`)
	if len(sink.devices) != 0 || h.session() != nil {
		t.Fatal("started with an invalid configuration")
	}
	if len(sink.logLines()) != 1 {
		t.Fatalf("logs: %v", sink.logLines())
	}
	raw, _ := h.Action(context.Background(), "run", nil)
	if string(raw) != `{"requested":false}` {
		t.Errorf("run: %s", raw)
	}
}
