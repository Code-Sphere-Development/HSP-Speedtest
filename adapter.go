package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/showwin/speedtest-go/speedtest"
)

const (
	// captureTime is how long each of download and upload runs.
	captureTime = 10 * time.Second
	// maxThreads bounds the parallel connections of a full test (the library
	// default is the number of CPUs).
	maxThreads = 4
)

// adapter is the measurer on top of speedtest-go. The ping is an HTTP ping
// (the library's default; no root, unlike ICMP). Every operation uses a
// fresh library client: its rate counters are not reusable.
type adapter struct {
	doer    *http.Client
	capture time.Duration
}

// uaTransport sets the User-Agent the library would use.
type uaTransport struct{ base http.RoundTripper }

func (t uaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", speedtest.DefaultUserAgent)
	return t.base.RoundTrip(r)
}

func newAdapter() *adapter {
	base := http.DefaultTransport.(*http.Transport).Clone()
	return &adapter{doer: &http.Client{Transport: uaTransport{base}}, capture: captureTime}
}

func (a *adapter) client() *speedtest.Speedtest {
	st := speedtest.New(speedtest.WithDoer(a.doer))
	st.SetNThread(maxThreads)
	st.SetCaptureTime(a.capture)
	return st
}

func toInfo(s *speedtest.Server) serverInfo {
	return serverInfo{ID: s.ID, Sponsor: s.Sponsor, Name: s.Name, Country: s.Country, Latency: s.Latency, raw: *s}
}

// bind returns a copy of the library server tied to a fresh client.
func (a *adapter) bind(s serverInfo) (*speedtest.Server, *speedtest.Speedtest, error) {
	raw, ok := s.raw.(speedtest.Server)
	if !ok {
		return nil, nil, errors.New("server was not created by the adapter")
	}
	st := a.client()
	raw.Context = st
	return &raw, st, nil
}

func (a *adapter) Servers(ctx context.Context) ([]serverInfo, error) {
	list, err := a.client().FetchServerListContext(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]serverInfo, 0, len(list))
	for _, s := range list {
		out = append(out, toInfo(s))
	}
	return out, nil
}

func (a *adapter) Server(ctx context.Context, id string) (serverInfo, error) {
	s, err := a.client().FetchServerByIDContext(ctx, id)
	if err != nil {
		return serverInfo{}, err
	}
	return toInfo(s), nil
}

func (a *adapter) Ping(ctx context.Context, s serverInfo) ([]time.Duration, error) {
	srv, _, err := a.bind(s)
	if err != nil {
		return nil, err
	}
	var samples []time.Duration
	err = srv.PingTestContext(ctx, func(d time.Duration) { samples = append(samples, d) })
	if len(samples) == 0 && err == nil {
		err = errNoSamples
	}
	return samples, err
}

func (a *adapter) Download(ctx context.Context, s serverInfo) (float64, error) {
	srv, _, err := a.bind(s)
	if err != nil {
		return 0, err
	}
	if err := srv.DownloadTestContext(ctx); err != nil {
		return 0, err
	}
	if srv.DLSpeed <= 0 {
		return 0, errNoSamples
	}
	return srv.DLSpeed.Mbps(), nil
}

func (a *adapter) Upload(ctx context.Context, s serverInfo) (float64, error) {
	srv, _, err := a.bind(s)
	if err != nil {
		return 0, err
	}
	if err := srv.UploadTestContext(ctx); err != nil {
		return 0, err
	}
	if srv.ULSpeed <= 0 {
		return 0, errNoSamples
	}
	return srv.ULSpeed.Mbps(), nil
}

// ISP asks Speedtest.net who the provider is. The answer also holds the
// external IP address and the position; only the provider's name is kept.
func (a *adapter) ISP(ctx context.Context) string {
	u, err := a.client().FetchUserInfoContext(ctx)
	if err != nil || u == nil {
		return ""
	}
	return u.Isp
}
