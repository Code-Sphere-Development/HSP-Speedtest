// Command plugin-speedtest measures the internet connection with Speedtest.net
// servers: latency (ping, jitter) on an interval and, optionally, a full
// speed test (download and upload). It publishes one device "Speedtest" (see
// plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

type handler struct {
	mu         sync.Mutex
	out        sink
	ctx        context.Context
	cfg        config
	configured bool
	sess       *session
	stop       context.CancelFunc // of the measurement loop
	done       chan struct{}      // closed when the loop has ended
	locale     string             // system language from Welcome ("" means German)
	dataDir    string             // private data dir of the plugin ("" means none)

	// Seams (zero values select the real ones).
	newMeasurer func() measurer
	tick        func(time.Duration) (<-chan time.Time, func())
	now         func() time.Time
	manual      bool // no loop: tests call the rounds themselves
}

func main() { pluginsdk.Run("speedtest", &handler{}) }

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) ticker(d time.Duration) (<-chan time.Time, func()) {
	if h.tick != nil {
		return h.tick(d)
	}
	t := time.NewTicker(d)
	return t.C, t.Stop
}

func (h *handler) measurer() measurer {
	if h.newMeasurer != nil {
		return h.newMeasurer()
	}
	return newAdapter()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.dataDir = os.Getenv(pluginsdk.EnvData)
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the first measurement happens in the background,
// so the plugin is Ready even while there is no internet.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Speedtest plugin not configured: %v", err)
		return nil
	}
	h.begin(cfg)
	return nil
}

// begin (re)starts the measurement loop with a new session. The old loop is
// cancelled at once (ConfigChanged must not block); the new one waits until
// the old one has ended, so two loops never measure at the same time.
func (h *handler) begin(cfg config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.done
	if h.stop != nil {
		h.stop()
	}
	h.cfg, h.configured = cfg, true
	h.sess = newSession(h.measurer(), h.out, h.locale, cfg, h.clock)
	h.sess.store = resultStore{dir: h.dataDir}
	if err := h.out.UpsertDevice(h.sess.device()); err != nil {
		h.out.Logf("warn", "reporting the device failed: %v", err)
	}
	h.sess.announce()
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	done := make(chan struct{})
	h.stop, h.done = cancel, done
	go func(s *session) {
		defer close(done)
		if prev != nil {
			<-prev
		}
		s.run(rctx, h.ticker)
	}(h.sess)
}

// unconfigure stops the loop; the device stays but nothing is measured.
func (h *handler) unconfigure() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != nil {
		h.stop()
	}
	h.sess, h.configured = nil, false
}

// ConfigChanged applies a new configuration without a restart.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		h.unconfigure()
		return err
	}
	h.mu.Lock()
	same := h.configured && h.cfg == cfg
	h.mu.Unlock()
	if !same {
		h.begin(cfg)
	}
	return nil
}

func (h *handler) session() *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sess
}

// Command handles the two buttons: the press is queued (at most once per
// button) and the call returns at once.
func (h *handler) Command(_ context.Context, extCapID, name string, _ map[string]any) error {
	if name != "press" {
		return pluginsdk.Errorf("invalid_args", "unsupported command %q", name)
	}
	var full bool
	switch extCapID {
	case capID(keyRunPing):
	case capID(keyRunFull):
		full = true
	default:
		return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", extCapID)
	}
	s := h.session()
	if s == nil {
		return pluginsdk.Errorf("unavailable", "the Speedtest plugin is not configured")
	}
	s.request(full)
	return nil
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Speedtest plugin has no snapshots")
}

func (h *handler) Action(_ context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status":
		return json.Marshal(h.status())
	case "run":
		var in struct {
			Full bool `json:"full"`
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		s := h.session()
		if s != nil {
			s.request(in.Full)
		}
		return json.Marshal(map[string]any{"requested": s != nil})
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

// status is {configured, measured, reachable, last_error, last_success}.
// last_error is a plain sentence, never the text of a network error.
func (h *handler) status() map[string]any {
	st := map[string]any{"configured": false, "measured": false, "reachable": false, "last_error": "", "last_success": ""}
	s := h.session()
	if s == nil {
		return st
	}
	lastErr, lastOK, reachable, measured := s.st.get()
	st["configured"], st["measured"], st["reachable"], st["last_error"] = true, measured, reachable, lastErr
	if !lastOK.IsZero() {
		st["last_success"] = lastOK.UTC().Format(time.RFC3339)
	}
	return st
}
