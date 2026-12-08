package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// resultFile holds the last full-test result in the plugin's data directory.
const resultFile = "last_full_test.json"

// fullResult is the last successful download and upload (Mbit/s), when they
// were measured (RFC 3339, UTC) and against which server. Only measurements
// are stored, never secrets or addresses. A nil direction was never measured.
type fullResult struct {
	Download   *float64 `json:"download,omitempty"`
	Upload     *float64 `json:"upload,omitempty"`
	DownloadAt string   `json:"download_at,omitempty"`
	UploadAt   string   `json:"upload_at,omitempty"`
	Server     string   `json:"server,omitempty"`
}

// resultStore reads and writes fullResult; a zero dir means no storage.
type resultStore struct{ dir string }

func (s resultStore) path() string { return filepath.Join(s.dir, resultFile) }

// load returns the stored result; a missing or unreadable file is "none".
func (s resultStore) load() (fullResult, bool) {
	var r fullResult
	if s.dir == "" {
		return r, false
	}
	raw, err := os.ReadFile(s.path())
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return fullResult{}, false
	}
	if r.Download == nil && r.Upload == nil {
		return fullResult{}, false
	}
	return r, true
}

// save writes r atomically (temp file and rename, mode 0600).
func (s resultStore) save(r fullResult) error {
	if s.dir == "" {
		return errors.New("no data directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, resultFile+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path())
}
