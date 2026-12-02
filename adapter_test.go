package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/showwin/speedtest-go/speedtest"
)

// fakeSpeedtest emulates the endpoints of Speedtest.net that speedtest-go
// uses, on an httptest server. rewriteTransport sends the library's fixed
// URLs (www.speedtest.net) to it: nothing leaves the machine.
type fakeSpeedtest struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []string // "METHOD path"
	slowPath string   // path prefix whose latency.txt answers slowly
	noServer bool     // the server list is empty
}

const fakeUserLat, fakeUserLon = "52.123456", "13.654321"

func newFakeSpeedtest(t *testing.T) *fakeSpeedtest {
	f := &fakeSpeedtest{slowPath: "/b/"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSpeedtest) serverXML(id, prefix, sponsor string) string {
	return fmt.Sprintf(`<server url="%s%supload.php" lat="52.5" lon="13.4" name="Berlin" country="Germany" sponsor="%s" id="%s" host=""/>`,
		f.srv.URL, prefix, sponsor, id)
}

func (f *fakeSpeedtest) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	slow, none := f.slowPath, f.noServer
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/js/servers":
		if none {
			_, _ = io.WriteString(w, "[]")
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{"url": f.srv.URL + "/a/upload.php", "lat": "52.5", "lon": "13.4", "name": "Berlin", "country": "Germany", "sponsor": "Alpha", "id": "1", "host": ""},
			{"url": f.srv.URL + "/b/upload.php", "lat": "52.5", "lon": "13.4", "name": "Potsdam", "country": "Germany", "sponsor": "Beta", "id": "2", "host": ""},
		})
	case r.URL.Path == "/api/ios-config.php":
		id := r.URL.Query().Get("serverid")
		prefix := map[string]string{"1": "/a/", "2": "/b/"}[id]
		if prefix == "" {
			_, _ = io.WriteString(w, `<settings><servers></servers></settings>`)
			return
		}
		_, _ = fmt.Fprintf(w, `<settings><servers>%s</servers><client ip="%s" lat="%s" lon="%s" isp="ExampleNet" country="DE"/></settings>`,
			f.serverXML(id, prefix, "Alpha"), secretIP, fakeUserLat, fakeUserLon)
	case r.URL.Path == "/speedtest-config.php":
		_, _ = fmt.Fprintf(w, `<settings><client ip="%s" lat="%s" lon="%s" isp="ExampleNet" country="DE"/></settings>`, secretIP, fakeUserLat, fakeUserLon)
	case strings.HasSuffix(r.URL.Path, "/latency.txt"):
		if strings.HasPrefix(r.URL.Path, slow) {
			time.Sleep(25 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "test=test\n")
	case strings.Contains(r.URL.Path, "/random"):
		_, _ = w.Write(make([]byte, 256<<10))
	case strings.HasSuffix(r.URL.Path, "/upload.php"):
		if r.Method == http.MethodPost {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		_, _ = io.WriteString(w, "size=1")
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeSpeedtest) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// rewriteTransport sends every request for a host other than the fake to the fake.
type rewriteTransport struct{ target *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != rt.target.Host {
		if !strings.HasSuffix(r.URL.Host, "speedtest.net") {
			return nil, fmt.Errorf("test tried to reach %q", r.URL.Host)
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = rt.target.Scheme, rt.target.Host
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fakeSpeedtest) adapter() *adapter {
	u, _ := url.Parse(f.srv.URL)
	return &adapter{doer: &http.Client{Transport: rewriteTransport{u}}, capture: 300 * time.Millisecond}
}

func TestAdapterAgainstFake(t *testing.T) {
	f := newFakeSpeedtest(t)
	a := f.adapter()
	ctx := context.Background()

	list, err := a.Servers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("servers: %v %v", list, err)
	}
	best, ok := pickBest(list)
	if !ok || best.ID != "1" || best.Sponsor != "Alpha" || best.Name != "Berlin" || best.Country != "Germany" {
		t.Fatalf("best: %+v", best)
	}
	for _, s := range list {
		if s.ID == "2" && s.Latency < best.Latency {
			t.Fatalf("the slow server answered faster: %+v vs %+v", s, best)
		}
	}

	samples, err := a.Ping(ctx, best)
	if err != nil || len(samples) != 10 {
		t.Fatalf("ping: %d samples, %v", len(samples), err)
	}
	for _, d := range samples {
		if d <= 0 {
			t.Fatalf("sample %v", d)
		}
	}

	sv, err := a.Server(ctx, "2")
	if err != nil || sv.ID != "2" || sv.Sponsor != "Alpha" {
		t.Fatalf("by id: %+v %v", sv, err)
	}
	if _, err := a.Server(ctx, "999"); err == nil {
		t.Fatal("unknown id found")
	}

	down, err := a.Download(ctx, best)
	if err != nil || down <= 0 {
		t.Fatalf("download: %v %v", down, err)
	}
	up, err := a.Upload(ctx, best)
	if err != nil || up <= 0 {
		t.Fatalf("upload: %v %v", up, err)
	}

	if isp := a.ISP(ctx); isp != "ExampleNet" {
		t.Fatalf("isp %q", isp)
	}
}

func TestAdapterErrors(t *testing.T) {
	f := newFakeSpeedtest(t)
	a := f.adapter()
	f.noServer = true
	if _, err := a.Servers(context.Background()); err == nil {
		t.Fatal("empty list is no error")
	}
	// A server nobody answers for: no samples.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	u, _ := url.Parse(f.srv.URL)
	b := &adapter{doer: &http.Client{Transport: rewriteTransport{u}}, capture: 200 * time.Millisecond}
	sv := serverInfo{ID: "9", raw: mustRaw(deadURL)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.Ping(ctx, sv); err == nil {
		t.Fatal("ping of a closed server worked")
	}
	if _, err := b.Download(ctx, sv); err == nil {
		t.Fatal("download from a closed server worked")
	}
	if _, err := a.Ping(ctx, serverInfo{ID: "x"}); err == nil {
		t.Fatal("foreign server accepted")
	}
	// A cancelled context ends the request at once.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := a.Servers(cctx); err == nil {
		t.Fatal("cancelled context ignored")
	}
}

// The whole plugin on the real adapter against the fake: values are
// published and neither the external IP nor the position shows up anywhere
// (capabilities, states, logs, status).
func TestNoIPOrPositionPublished(t *testing.T) {
	f := newFakeSpeedtest(t)
	sink := &fakeSink{}
	h := &handler{manual: true, locale: "en", newMeasurer: func() measurer { return f.adapter() },
		now: func() time.Time { return testNow }}
	if err := h.start(context.Background(), sink, nil); err != nil {
		t.Fatal(err)
	}
	s := h.session()
	s.fullRound(context.Background())
	if sink.value(t, keyPing) == nil || sink.value(t, keyDownload) == nil || sink.value(t, keyUpload) == nil {
		t.Fatalf("not published: %s", sink.everything())
	}
	if sink.value(t, keyServer) != "Alpha (Berlin, Germany)" || sink.value(t, keyISP) != "ExampleNet" {
		t.Errorf("server %v, isp %v", sink.value(t, keyServer), sink.value(t, keyISP))
	}
	raw, _ := h.Action(context.Background(), "status", nil)
	all := sink.everything() + string(raw)
	if containsAny(all, secretIP, fakeUserLat, fakeUserLon, "203.0.113", "lat", "lon") {
		t.Fatalf("IP or position published: %s", all)
	}
}

// mustRaw is a library server at the given base URL, for tests of the adapter.
func mustRaw(base string) any { return rawServer(base + "/x/upload.php") }

func rawServer(u string) speedtest.Server { return speedtest.Server{ID: "9", URL: u} }
