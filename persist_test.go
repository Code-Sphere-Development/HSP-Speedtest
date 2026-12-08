package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func newPersistHandler(t *testing.T, f *fakeMeasurer, dir string) (*handler, *fakeSink) {
	t.Helper()
	sink := &fakeSink{}
	h := &handler{manual: true, dataDir: dir, newMeasurer: func() measurer { return f },
		now: func() time.Time { return testNow }}
	if err := h.start(context.Background(), sink, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	return h, sink
}

func TestButtonsAvailableAtStart(t *testing.T) {
	_, sink := newPersistHandler(t, newFake(srv("1", 10*ms)), t.TempDir())
	for _, k := range []string{keyRunPing, keyRunFull} {
		st, ok := sink.last(k)
		if !ok || st.Avail != pluginsdk.Available || st.Reported != nil {
			t.Errorf("%s: %+v (reported: %v)", k, st, ok)
		}
	}
	// No stored result: download and upload are not reported at all.
	for _, k := range []string{keyDownload, keyUpload} {
		if sink.count(k) != 0 {
			t.Errorf("%s reported without a result", k)
		}
	}
}

func TestResultSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	f := newFake(srv("1", 10*ms))
	h, _ := newPersistHandler(t, f, dir)
	h.session().fullRound(context.Background())

	h2, sink := newPersistHandler(t, newFake(srv("1", 10*ms)), dir)
	_ = h2
	if sink.value(t, keyDownload) != 93.5 || sink.value(t, keyUpload) != 11.0 {
		t.Fatalf("download %v, upload %v", sink.value(t, keyDownload), sink.value(t, keyUpload))
	}
	for _, k := range []string{keyDownload, keyUpload} {
		if st, _ := sink.last(k); st.Avail != pluginsdk.Available {
			t.Errorf("%s not available", k)
		}
	}
	if fi, err := os.Stat(resultStore{dir}.path()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("result file: %v %v", fi, err)
	}
}

func TestFailureKeepsStoredValue(t *testing.T) {
	dir := t.TempDir()
	h, _ := newPersistHandler(t, newFake(srv("1", 10*ms)), dir)
	h.session().fullRound(context.Background())

	f := newFake(srv("1", 10*ms))
	f.download = func(context.Context, serverInfo) (float64, error) { return 0, errors.New("x") }
	f.upload = func(context.Context, serverInfo) (float64, error) { return 0, errors.New("x") }
	h2, sink := newPersistHandler(t, f, dir)
	h2.session().fullRound(context.Background())
	if sink.value(t, keyDownload) != 93.5 || sink.value(t, keyUpload) != 11.0 {
		t.Fatalf("download %v, upload %v", sink.value(t, keyDownload), sink.value(t, keyUpload))
	}
	// Still on disk, and nothing marked them unavailable.
	if r, ok := (resultStore{dir}).load(); !ok || *r.Download != 93.5 {
		t.Errorf("stored result lost: %+v", r)
	}
	for _, k := range []string{keyDownload, keyUpload} {
		if st, _ := sink.last(k); st.Avail != pluginsdk.Available {
			t.Errorf("%s: %v", k, st.Avail)
		}
	}
}

func TestCorruptResultIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(resultStore{dir}.path(), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, sink := newPersistHandler(t, newFake(srv("1", 10*ms)), dir)
	if sink.count(keyDownload) != 0 {
		t.Error("corrupt file reported")
	}
}
