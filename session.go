package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	deviceID = "speedtest"
	// pingTimeout bounds one ping run (including picking a server); fullTimeout
	// bounds a full test (ping run, download and upload).
	pingTimeout = 30 * time.Second
	fullTimeout = 120 * time.Second
	// failuresBeforeRepick: after this many failed ping runs in a row the
	// server is looked up again.
	failuresBeforeRepick = 3
	// repickEvery: an automatically picked server is re-picked this often.
	repickEvery = 24 * time.Hour
)

// Capability keys; the external IDs are deviceID + "-" + key.
const (
	keyPing      = "ping"
	keyJitter    = "jitter"
	keyDownload  = "download"
	keyUpload    = "upload"
	keyReachable = "reachable"
	keyServer    = "server"
	keyISP       = "isp"
	keyLast      = "last_measurement"
	keyRunPing   = "run_ping"
	keyRunFull   = "run_speedtest"
)

func capID(key string) string { return deviceID + "-" + key }

// sink is what the session reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

// status is what the status action tells.
type status struct {
	mu        sync.Mutex
	lastErr   string
	lastOK    time.Time
	reachable bool
	measured  bool
}

func (s *status) get() (lastErr string, lastOK time.Time, reachable, measured bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr, s.lastOK, s.reachable, s.measured
}

// session is the state of one measurement loop (one configuration). Only the
// loop (or a test) calls pingRound and fullRound, so measurements never
// overlap; the request channels and status are the only parts used from
// other goroutines.
type session struct {
	m      measurer
	out    sink
	locale string
	cfg    config
	now    func() time.Time

	pingReq chan struct{} // a button press: measure once more (queued at most once)
	fullReq chan struct{}
	st      status

	server   *serverInfo
	pickedAt time.Time
	fails    int // consecutive failed ping runs
	sentSrv  string
	sentISP  string
	failing  map[string]bool // kind -> a failure was logged and no success since

	store resultStore // last full-test result (zero dir: not persisted)
	last  fullResult
}

func newSession(m measurer, out sink, locale string, cfg config, now func() time.Time) *session {
	return &session{m: m, out: out, locale: locale, cfg: cfg, now: now,
		pingReq: make(chan struct{}, 1), fullReq: make(chan struct{}, 1), failing: map[string]bool{}}
}

// device is the device "Speedtest" with its sensors and buttons.
func (s *session) device() pluginsdk.Device {
	sensor := func(key, unit string, diag bool) pluginsdk.Capability {
		c := pluginsdk.Capability{ExternalID: capID(key), Key: key, Name: text(s.locale, key), Type: pluginsdk.TypeSensor, Diagnostic: diag}
		if unit != "" {
			c.Attributes = map[string]any{"unit": unit}
		}
		return c
	}
	last := sensor(keyLast, "", false)
	last.DisplayHint = "timestamp"
	d := pluginsdk.Device{ExternalID: deviceID, Name: "Speedtest", Manufacturer: "Speedtest.net",
		Identifiers: []pluginsdk.Identifier{{Kind: "name", Value: deviceID}}}
	d.Capabilities = []pluginsdk.Capability{
		sensor(keyPing, "ms", false),
		sensor(keyJitter, "ms", false),
		sensor(keyDownload, "Mbit/s", false),
		sensor(keyUpload, "Mbit/s", false),
		{ExternalID: capID(keyReachable), Key: keyReachable, Name: text(s.locale, keyReachable), Type: pluginsdk.TypeBinarySensor},
		sensor(keyServer, "", true),
		sensor(keyISP, "", true),
		last,
		{ExternalID: capID(keyRunPing), Key: keyRunPing, Name: text(s.locale, keyRunPing), Type: pluginsdk.TypeButton},
		{ExternalID: capID(keyRunFull), Key: keyRunFull, Name: text(s.locale, keyRunFull), Type: pluginsdk.TypeButton},
	}
	return d
}

// announce is called once per session after the device was announced. The
// core marks every capability unavailable when a plugin session ends, so:
//   - the two buttons are reported Available (without a payload) at once;
//     they never get another state, so without this they stay unpressable;
//   - the last full-test result is read from the data dir and re-reported.
//     Without a stored result download and upload are not reported at all
//     (unknown until the first full test); nothing ever reports them
//     Unavailable just because the full test is off.
func (s *session) announce() {
	s.report(keyRunPing, pluginsdk.Available, "", nil)
	s.report(keyRunFull, pluginsdk.Available, "", nil)
	r, ok := s.store.load()
	if !ok {
		return
	}
	s.last = r
	if r.Download != nil {
		s.reportValue(keyDownload, *r.Download)
	}
	if r.Upload != nil {
		s.reportValue(keyUpload, *r.Upload)
	}
}

// remember keeps a successful direction (also on disk) for the next start.
func (s *session) remember(key string, mbit float64, server string) {
	at := s.now().UTC().Format(time.RFC3339)
	if key == keyDownload {
		s.last.Download, s.last.DownloadAt = &mbit, at
	} else {
		s.last.Upload, s.last.UploadAt = &mbit, at
	}
	s.last.Server = server
	if err := s.store.save(s.last); err != nil && s.store.dir != "" {
		s.out.Logf("warn", "saving the last speed test failed: %v", err)
	}
}

// run measures until ctx ends: a ping run at once, then every ping interval,
// every full-test interval (if set) and whenever a button asks for it.
func (s *session) run(ctx context.Context, tick func(time.Duration) (<-chan time.Time, func())) {
	pc, stopPing := tick(s.cfg.pingEvery())
	defer stopPing()
	var fc <-chan time.Time
	if every := s.cfg.fullEvery(); every > 0 {
		var stopFull func()
		fc, stopFull = tick(every)
		defer stopFull()
	}
	s.pingRound(ctx)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-pc:
			s.pingRound(ctx)
		case <-fc:
			s.fullRound(ctx)
		case <-s.pingReq:
			s.pingRound(ctx)
		case <-s.fullReq:
			s.fullRound(ctx)
		}
	}
}

// request queues a ping run or a full test; a request while one is already
// queued is dropped.
func (s *session) request(full bool) {
	ch := s.pingReq
	if full {
		ch = s.fullReq
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *session) report(key string, avail pluginsdk.Availability, reason string, reported any) {
	if err := s.out.StateWithReason(capID(key), avail, reason, reported); err != nil {
		s.out.Logf("warn", "reporting %s failed: %v", key, err)
	}
}

func (s *session) reportValue(key string, v any) {
	s.report(key, pluginsdk.Available, "", map[string]any{"value": v})
}

// reportLast stamps the time of the measurement (RFC 3339, UTC).
func (s *session) reportLast() {
	s.reportValue(keyLast, s.now().UTC().Format(time.RFC3339))
}

// describe turns an error into a sentence that is safe to log and show: the
// raw text of a network error can carry addresses.
func describe(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, errNoSamples):
		return "the server did not answer"
	default:
		return "request failed"
	}
}

// noteFailure logs a failure of the given kind once, until the next success.
func (s *session) noteFailure(kind string, err error) {
	if s.failing[kind] {
		return
	}
	s.failing[kind] = true
	s.out.Logf("warn", "speedtest %s failed: %s", kind, describe(err))
}

func (s *session) noteSuccess(kind string) {
	if s.failing[kind] {
		delete(s.failing, kind)
		s.out.Logf("info", "speedtest %s works again", kind)
	}
}

// serverText is "<sponsor> (<name>, <country>)".
func serverText(sv serverInfo) string {
	var where []string
	for _, p := range []string{sv.Name, sv.Country} {
		if p != "" {
			where = append(where, p)
		}
	}
	switch {
	case sv.Sponsor != "" && len(where) > 0:
		return fmt.Sprintf("%s (%s)", sv.Sponsor, strings.Join(where, ", "))
	case sv.Sponsor != "":
		return sv.Sponsor
	default:
		return strings.Join(where, ", ")
	}
}

// ensureServer returns the server to measure against, looking one up if
// there is none, after repeated failures, and (when picked automatically)
// once per repickEvery. A failed lookup keeps the previous server.
func (s *session) ensureServer(ctx context.Context) (serverInfo, error) {
	need := s.server == nil || s.fails >= failuresBeforeRepick
	if s.cfg.ServerID == "" && s.server != nil && s.now().Sub(s.pickedAt) >= repickEvery {
		need = true
	}
	if need {
		sv, err := s.lookup(ctx)
		switch {
		case err == nil:
			s.server, s.pickedAt, s.fails = &sv, s.now(), 0
			s.reportServer(ctx, sv)
		case s.server == nil:
			return serverInfo{}, err
		}
	}
	return *s.server, nil
}

func (s *session) lookup(ctx context.Context) (serverInfo, error) {
	if s.cfg.ServerID != "" {
		return s.m.Server(ctx, s.cfg.ServerID)
	}
	list, err := s.m.Servers(ctx)
	if err != nil {
		return serverInfo{}, err
	}
	best, ok := pickBest(list)
	if !ok {
		return serverInfo{}, errNoSamples
	}
	return best, nil
}

// reportServer publishes the server (and, best effort, the provider) if
// they changed.
func (s *session) reportServer(ctx context.Context, sv serverInfo) {
	if t := serverText(sv); t != "" && t != s.sentSrv {
		s.reportValue(keyServer, t)
		s.sentSrv = t
	}
	if isp := strings.TrimSpace(s.m.ISP(ctx)); isp != "" && isp != s.sentISP {
		s.reportValue(keyISP, isp)
		s.sentISP = isp
	}
}

// pingRound runs one ping measurement and reports it. It returns the server
// used and whether the run worked.
func (s *session) pingRound(parent context.Context) (serverInfo, bool) {
	ctx, cancel := context.WithTimeout(parent, pingTimeout)
	defer cancel()
	sv, err := s.ensureServer(ctx)
	var samples []time.Duration
	if err == nil {
		samples, err = s.m.Ping(ctx, sv)
		if err != nil && len(samples) > 0 {
			err = nil // a partial run (e.g. the deadline hit) still measured something
		}
		if err == nil && len(samples) == 0 {
			err = errNoSamples
		}
	}
	if parent.Err() != nil {
		return serverInfo{}, false // shutting down: not a measurement
	}
	if err != nil {
		s.fails++
		s.noteFailure("ping", err)
		s.report(keyPing, pluginsdk.Unavailable, pluginsdk.ReasonNoResponse, nil)
		s.report(keyJitter, pluginsdk.Unavailable, pluginsdk.ReasonNoResponse, nil)
		s.report(keyReachable, pluginsdk.Available, "", map[string]any{"on": false})
		s.reportLast()
		s.st.mu.Lock()
		s.st.lastErr, s.st.reachable, s.st.measured = describe(err), false, true
		s.st.mu.Unlock()
		return serverInfo{}, false
	}
	s.fails = 0
	s.noteSuccess("ping")
	s.reportValue(keyPing, medianMs(samples))
	s.reportValue(keyJitter, jitterMs(samples))
	s.report(keyReachable, pluginsdk.Available, "", map[string]any{"on": true})
	s.reportLast()
	now := s.now()
	s.st.mu.Lock()
	s.st.lastErr, s.st.lastOK, s.st.reachable, s.st.measured = "", now, true, true
	s.st.mu.Unlock()
	return sv, true
}

// fullRound is a ping run followed by the download and upload test, all
// within fullTimeout. A failed direction keeps its last value.
func (s *session) fullRound(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, fullTimeout)
	defer cancel()
	sv, ok := s.pingRound(ctx)
	if !ok {
		return
	}
	for _, d := range []struct {
		kind string
		key  string
		run  func(context.Context, serverInfo) (float64, error)
	}{
		{"download", keyDownload, s.m.Download},
		{"upload", keyUpload, s.m.Upload},
	} {
		if ctx.Err() != nil {
			break
		}
		mbit, err := d.run(ctx, sv)
		if err == nil && mbit <= 0 {
			err = errNoSamples
		}
		if parent.Err() != nil {
			return
		}
		if err != nil {
			// A failed direction keeps the last good value (reported and
			// stored): one failed run says little about the line, and an
			// unavailable sensor would hide the last known speed. The
			// failure is logged once until the next success.
			s.noteFailure(d.kind, err)
			continue
		}
		s.noteSuccess(d.kind)
		mbit = roundTenth(mbit)
		s.reportValue(d.key, mbit)
		s.remember(d.key, mbit, serverText(sv))
	}
	if parent.Err() == nil {
		s.reportLast()
	}
}
