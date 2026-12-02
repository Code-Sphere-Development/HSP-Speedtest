package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func TestPingRoundReportsValues(t *testing.T) {
	f := newFake(srv("7", 12*ms))
	f.setPing(func(context.Context, serverInfo) ([]time.Duration, error) {
		return []time.Duration{10 * ms, 30 * ms, 20 * ms, 40 * ms, 50 * ms}, nil
	})
	s, sink, _ := newTestSession(f, defaultCfg)
	if _, ok := s.pingRound(context.Background()); !ok {
		t.Fatal("ping round failed")
	}
	// median of 10,30,20,40,50 is 30; mean |difference| of consecutive samples is (20+10+20+10)/4 = 15.
	if v := sink.value(t, keyPing); v != 30.0 {
		t.Errorf("ping %v", v)
	}
	if v := sink.value(t, keyJitter); v != 15.0 {
		t.Errorf("jitter %v", v)
	}
	if st, _ := sink.last(keyReachable); st.Avail != pluginsdk.Available || st.Reported.(map[string]any)["on"] != true {
		t.Errorf("reachable %+v", st)
	}
	if v := sink.value(t, keyServer); v != "Sponsor7 (Stadt, Germany)" {
		t.Errorf("server %v", v)
	}
	if v := sink.value(t, keyISP); v != "ExampleNet" {
		t.Errorf("isp %v", v)
	}
	if v := sink.value(t, keyLast); v != "2026-12-02T10:00:00Z" {
		t.Errorf("last measurement %v", v)
	}
	// Download and upload belong to the full test only: not reported.
	for _, k := range []string{keyDownload, keyUpload} {
		if _, ok := sink.last(k); ok {
			t.Errorf("%s reported by a ping run", k)
		}
	}
	if f.downloads != 0 || f.uploads != 0 {
		t.Error("ping run transferred data")
	}
}

func TestServerText(t *testing.T) {
	for _, tc := range []struct {
		in   serverInfo
		want string
	}{
		{serverInfo{Sponsor: "Telekom", Name: "Berlin", Country: "Germany"}, "Telekom (Berlin, Germany)"},
		{serverInfo{Sponsor: "Telekom", Name: "Berlin"}, "Telekom (Berlin)"},
		{serverInfo{Sponsor: "Telekom"}, "Telekom"},
		{serverInfo{Name: "Berlin", Country: "Germany"}, "Berlin, Germany"},
		{serverInfo{}, ""},
	} {
		if got := serverText(tc.in); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReachableTransition(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, sink, _ := newTestSession(f, defaultCfg)
	ctx := context.Background()
	reachable := func() any {
		st, _ := sink.last(keyReachable)
		return st.Reported.(map[string]any)["on"]
	}

	s.pingRound(ctx)
	if reachable() != true {
		t.Fatal("not reachable at first")
	}

	f.setPing(failPing)
	if _, ok := s.pingRound(ctx); ok {
		t.Fatal("failed run reported as ok")
	}
	if reachable() != false {
		t.Fatal("still reachable after a failed run")
	}
	// ping and jitter have no current value: unavailable, not stale and not 0.
	for _, k := range []string{keyPing, keyJitter} {
		if st, _ := sink.last(k); st.Avail != pluginsdk.Unavailable || st.Reason != pluginsdk.ReasonNoResponse || st.Reported != nil {
			t.Errorf("%s after failure: %+v", k, st)
		}
	}
	st := (&handler{sess: s}).status()
	if st["reachable"] != false || st["last_error"] != "request failed" {
		t.Errorf("status: %v", st)
	}
	s.pingRound(ctx) // a second failure: no second log line
	warns := 0
	for _, l := range sink.logLines() {
		if strings.HasPrefix(l, "warn") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings for two failed runs: %v", warns, sink.logLines())
	}

	f.setPing(nil)
	s.pingRound(ctx)
	if reachable() != true {
		t.Fatal("not reachable again")
	}
	if st, _ := sink.last(keyPing); st.Avail != pluginsdk.Available {
		t.Errorf("ping after recovery: %+v", st)
	}
	logs := sink.logLines()
	if last := logs[len(logs)-1]; !strings.HasPrefix(last, "info") {
		t.Errorf("no recovery message: %v", logs)
	}
	// The failure text of the network error (with addresses) is neither logged nor published.
	if all := sink.everything(); strings.Contains(all, secretIP) || strings.Contains(all, "i/o timeout") {
		t.Errorf("raw error leaked: %s", all)
	}
}

func TestPartialPingRunCountsAsReachable(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	f.setPing(func(context.Context, serverInfo) ([]time.Duration, error) {
		return []time.Duration{15 * ms}, context.DeadlineExceeded
	})
	s, sink, _ := newTestSession(f, defaultCfg)
	if _, ok := s.pingRound(context.Background()); !ok {
		t.Fatal("a run with samples failed")
	}
	if sink.value(t, keyPing) != 15.0 {
		t.Errorf("ping %v", sink.value(t, keyPing))
	}
	// A run without any sample is a failure, even without an error.
	f.setPing(func(context.Context, serverInfo) ([]time.Duration, error) { return nil, nil })
	if _, ok := s.pingRound(context.Background()); ok {
		t.Fatal("empty run was ok")
	}
}

func TestAutoPickLowestLatency(t *testing.T) {
	f := newFake(srv("1", 40*ms), srv("2", -1), srv("3", 9*ms), srv("4", 20*ms))
	s, sink, _ := newTestSession(f, defaultCfg)
	s.pingRound(context.Background())
	s.pingRound(context.Background())
	if got := f.pings(); len(got) != 2 || got[0] != "3" || got[1] != "3" {
		t.Fatalf("pinged %v", got)
	}
	if f.serversCalls != 1 || f.serverCalls != 0 {
		t.Errorf("lookups: list %d, by id %d", f.serversCalls, f.serverCalls)
	}
	if sink.value(t, keyServer) != "Sponsor3 (Stadt, Germany)" {
		t.Errorf("server %v", sink.value(t, keyServer))
	}
	if n := sink.count(keyServer); n != 1 {
		t.Errorf("server reported %d times", n)
	}
}

func TestNoServerAnswers(t *testing.T) {
	f := newFake(srv("1", -1))
	s, sink, _ := newTestSession(f, defaultCfg)
	if _, ok := s.pingRound(context.Background()); ok {
		t.Fatal("ok without a server")
	}
	if st, _ := sink.last(keyReachable); st.Reported.(map[string]any)["on"] != false {
		t.Error("reachable without a server")
	}
	f.serversErr = errors.New("boom " + secretIP)
	if _, ok := s.pingRound(context.Background()); ok {
		t.Fatal("ok with a failing list")
	}
	if len(f.pings()) != 0 {
		t.Error("pinged without a server")
	}
	if strings.Contains(sink.everything(), secretIP) {
		t.Error("error text leaked")
	}
}

func TestRepickAfterThreeFailures(t *testing.T) {
	f := newFake(srv("1", 10*ms), srv("2", 20*ms))
	s, _, _ := newTestSession(f, defaultCfg)
	ctx := context.Background()
	s.pingRound(ctx) // picks 1
	f.setPing(failPing)
	for i := 0; i < 3; i++ {
		s.pingRound(ctx)
	}
	if f.serversCalls != 1 {
		t.Fatalf("re-picked too early: %d lookups", f.serversCalls)
	}
	// The best server changed meanwhile; the fourth run looks again (after three failures in a row).
	f.mu.Lock()
	f.servers = []serverInfo{srv("1", 90*ms), srv("2", 20*ms)}
	f.mu.Unlock()
	f.setPing(nil)
	s.pingRound(ctx)
	if f.serversCalls != 2 {
		t.Fatalf("no re-pick after three failures: %d lookups", f.serversCalls)
	}
	if got := f.pings(); got[len(got)-1] != "2" {
		t.Fatalf("pinged %v", got)
	}
	// A success resets the count: two failures and a success do not trigger a re-pick.
	f.setPing(failPing)
	s.pingRound(ctx)
	s.pingRound(ctx)
	f.setPing(nil)
	s.pingRound(ctx)
	f.setPing(failPing)
	s.pingRound(ctx)
	s.pingRound(ctx)
	f.setPing(nil)
	s.pingRound(ctx)
	if f.serversCalls != 2 {
		t.Fatalf("re-picked without three failures in a row: %d lookups", f.serversCalls)
	}
}

func TestRepickKeepsServerIfLookupFails(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, _, _ := newTestSession(f, defaultCfg)
	ctx := context.Background()
	s.pingRound(ctx)
	f.setPing(failPing)
	for i := 0; i < 3; i++ {
		s.pingRound(ctx)
	}
	f.serversErr = errors.New("no internet")
	f.setPing(nil)
	if _, ok := s.pingRound(ctx); !ok {
		t.Fatal("the old server was not tried after a failed lookup")
	}
	if got := f.pings(); got[len(got)-1] != "1" {
		t.Fatalf("pinged %v", got)
	}
}

func TestRepickEveryDay(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, _, now := newTestSession(f, defaultCfg)
	ctx := context.Background()
	s.pingRound(ctx)
	*now = now.Add(23*time.Hour + 59*time.Minute)
	s.pingRound(ctx)
	if f.serversCalls != 1 {
		t.Fatalf("re-picked before 24 h: %d", f.serversCalls)
	}
	*now = now.Add(2 * time.Minute)
	s.pingRound(ctx)
	if f.serversCalls != 2 {
		t.Fatalf("not re-picked after 24 h: %d", f.serversCalls)
	}
	*now = now.Add(time.Hour)
	s.pingRound(ctx)
	if f.serversCalls != 2 {
		t.Fatalf("re-picked an hour after the pick: %d", f.serversCalls)
	}
}

func TestFixedServer(t *testing.T) {
	f := newFake(srv("1", 10*ms)) // the list is never used
	f.byID = map[string]serverInfo{"4711": srv("4711", 0)}
	s, sink, now := newTestSession(f, config{PingMinutes: 5, ServerID: "4711"})
	ctx := context.Background()
	s.pingRound(ctx)
	*now = now.Add(72 * time.Hour) // no daily re-pick for a fixed server
	s.pingRound(ctx)
	if f.serversCalls != 0 || f.serverCalls != 1 {
		t.Fatalf("lookups: list %d, by id %d", f.serversCalls, f.serverCalls)
	}
	if got := f.pings(); len(got) != 2 || got[0] != "4711" || got[1] != "4711" {
		t.Fatalf("pinged %v", got)
	}
	if sink.value(t, keyServer) != "Sponsor4711 (Stadt, Germany)" {
		t.Errorf("server %v", sink.value(t, keyServer))
	}

	// An unknown ID: nothing is pinged and the internet counts as not reachable.
	f2 := newFake(srv("1", 10*ms))
	s2, sink2, _ := newTestSession(f2, config{PingMinutes: 5, ServerID: "999"})
	if _, ok := s2.pingRound(ctx); ok {
		t.Fatal("unknown server id worked")
	}
	if len(f2.pings()) != 0 || f2.serversCalls != 0 {
		t.Error("fell back to the list or pinged")
	}
	if st, _ := sink2.last(keyReachable); st.Reported.(map[string]any)["on"] != false {
		t.Error("reachable")
	}
}

func TestFixedServerLookupAgainAfterThreeFailures(t *testing.T) {
	f := newFake()
	f.byID = map[string]serverInfo{"5": srv("5", 0)}
	s, _, _ := newTestSession(f, config{PingMinutes: 5, ServerID: "5"})
	ctx := context.Background()
	s.pingRound(ctx)
	f.setPing(failPing)
	for i := 0; i < 3; i++ {
		s.pingRound(ctx)
	}
	f.setPing(nil)
	s.pingRound(ctx)
	if f.serverCalls != 2 {
		t.Fatalf("by-id lookups: %d", f.serverCalls)
	}
}

func TestFullRound(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, sink, _ := newTestSession(f, defaultCfg)
	s.fullRound(context.Background())
	if sink.value(t, keyDownload) != 93.5 || sink.value(t, keyUpload) != 11.0 {
		t.Fatalf("download %v, upload %v", sink.value(t, keyDownload), sink.value(t, keyUpload))
	}
	if sink.value(t, keyPing) == nil {
		t.Error("a full test also measures the ping")
	}
	if got := f.pings(); len(got) != 1 {
		t.Errorf("pings in a full test: %v", got)
	}
}

func TestFullRoundFailures(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, sink, _ := newTestSession(f, defaultCfg)
	ctx := context.Background()
	s.fullRound(ctx)
	// Download fails, upload works: download keeps its last value, one warning.
	f.download = func(context.Context, serverInfo) (float64, error) { return 0, errors.New("x " + secretIP) }
	f.upload = func(context.Context, serverInfo) (float64, error) { return 20, nil }
	s.fullRound(ctx)
	s.fullRound(ctx)
	if sink.value(t, keyDownload) != 93.5 || sink.value(t, keyUpload) != 20.0 {
		t.Fatalf("download %v, upload %v", sink.value(t, keyDownload), sink.value(t, keyUpload))
	}
	warns := 0
	for _, l := range sink.logLines() {
		if strings.Contains(l, "download") && strings.HasPrefix(l, "warn") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d download warnings: %v", warns, sink.logLines())
	}
	// A speed of 0 is no result.
	f.download = func(context.Context, serverInfo) (float64, error) { return 0, nil }
	s.fullRound(ctx)
	if sink.value(t, keyDownload) != 93.5 {
		t.Errorf("0 Mbit/s published: %v", sink.value(t, keyDownload))
	}
	// No ping answer: no download or upload at all.
	f.mu.Lock()
	before := f.downloads
	f.mu.Unlock()
	f.setPing(failPing)
	s.fullRound(ctx)
	if f.downloads != before {
		t.Error("download after a failed ping")
	}
	if strings.Contains(sink.everything(), secretIP) {
		t.Error("error text leaked")
	}
}

func TestDeadlines(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	s, _, _ := newTestSession(f, defaultCfg)
	s.pingRound(context.Background())
	if d := f.deadlines["ping"]; d <= 0 || d > pingTimeout {
		t.Errorf("ping deadline %v, want within %v", d, pingTimeout)
	}
	s.fullRound(context.Background())
	if d := f.deadlines["download"]; d <= 0 || d > fullTimeout {
		t.Errorf("download deadline %v, want within %v", d, fullTimeout)
	}
	if d := f.deadlines["upload"]; d <= 0 || d > fullTimeout {
		t.Errorf("upload deadline %v", d)
	}
	if pingTimeout > 30*time.Second || fullTimeout > 120*time.Second {
		t.Error("timeouts above the limits of the brief")
	}
}

func TestCancelledRoundReportsNothing(t *testing.T) {
	f := newFake(srv("1", 10*ms))
	ctx, cancel := context.WithCancel(context.Background())
	f.setPing(func(ctx context.Context, _ serverInfo) ([]time.Duration, error) {
		cancel()
		return nil, ctx.Err()
	})
	s, sink, _ := newTestSession(f, defaultCfg)
	s.pingRound(ctx)
	if _, ok := sink.last(keyReachable); ok {
		t.Error("shutdown reported as unreachable")
	}
	if s.fails != 0 {
		t.Error("shutdown counted as a failure")
	}
}

func TestDeviceAndNames(t *testing.T) {
	f := newFake()
	_, sinkDE := newTestHandler(t, f, "de", `{}`)
	_, sinkEN := newTestHandler(t, f, "en-GB", `{}`)
	_, sinkFR := newTestHandler(t, f, "fr", `{}`)
	if len(sinkDE.devices) != 1 {
		t.Fatalf("devices: %d", len(sinkDE.devices))
	}
	name := func(sink *fakeSink) map[string]string {
		out := map[string]string{}
		for _, c := range sink.devices[0].Capabilities {
			out[c.Key] = c.Name
		}
		return out
	}
	de, en, fr := name(sinkDE), name(sinkEN), name(sinkFR)
	wantDE := map[string]string{"ping": "Ping", "jitter": "Jitter", "download": "Download", "upload": "Upload",
		"reachable": "Internet erreichbar", "server": "Server", "isp": "Anbieter", "last_measurement": "Letzte Messung",
		"run_ping": "Ping jetzt", "run_speedtest": "Speedtest jetzt"}
	wantEN := map[string]string{"ping": "Ping", "jitter": "Jitter", "download": "Download", "upload": "Upload",
		"reachable": "Internet reachable", "server": "Server", "isp": "Provider", "last_measurement": "Last measurement",
		"run_ping": "Ping now", "run_speedtest": "Run speed test"}
	for k, v := range wantDE {
		if de[k] != v || fr[k] != v {
			t.Errorf("de %s = %q (fr %q), want %q", k, de[k], fr[k], v)
		}
	}
	for k, v := range wantEN {
		if en[k] != v {
			t.Errorf("en %s = %q, want %q", k, en[k], v)
		}
	}
	if len(de) != len(wantDE) {
		t.Errorf("capabilities: %v", de)
	}

	d := sinkDE.devices[0]
	if d.ExternalID != "speedtest" || d.Name != "Speedtest" {
		t.Errorf("device %+v", d)
	}
	byKey := map[string]pluginsdk.Capability{}
	for _, c := range d.Capabilities {
		byKey[c.Key] = c
		if c.ExternalID != "speedtest-"+c.Key {
			t.Errorf("external id %q", c.ExternalID)
		}
	}
	for k, want := range map[string]string{"ping": pluginsdk.TypeSensor, "jitter": pluginsdk.TypeSensor, "download": pluginsdk.TypeSensor,
		"upload": pluginsdk.TypeSensor, "reachable": pluginsdk.TypeBinarySensor, "server": pluginsdk.TypeSensor, "isp": pluginsdk.TypeSensor,
		"last_measurement": pluginsdk.TypeSensor, "run_ping": pluginsdk.TypeButton, "run_speedtest": pluginsdk.TypeButton} {
		if byKey[k].Type != want {
			t.Errorf("%s: type %q, want %q", k, byKey[k].Type, want)
		}
	}
	for k, unit := range map[string]string{"ping": "ms", "jitter": "ms", "download": "Mbit/s", "upload": "Mbit/s"} {
		if byKey[k].Attributes["unit"] != unit {
			t.Errorf("%s: unit %v", k, byKey[k].Attributes)
		}
	}
	if byKey["last_measurement"].DisplayHint != "timestamp" {
		t.Error("last measurement is no timestamp")
	}
	if !byKey["server"].Diagnostic || !byKey["isp"].Diagnostic || byKey["ping"].Diagnostic || byKey["reachable"].Diagnostic {
		t.Error("diagnostic flags")
	}
}
