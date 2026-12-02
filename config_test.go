package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestParseConfig(t *testing.T) {
	for _, in := range []string{``, `{}`, `null`} {
		c, err := parseConfig([]byte(in))
		if err != nil || c != (config{PingMinutes: 5}) {
			t.Fatalf("defaults for %q: %+v %v", in, c, err)
		}
	}
	c, err := parseConfig([]byte(`{"ping_minutes":1440,"full_test_hours":168,"server_id":" 12345 "}`))
	if err != nil || c != (config{PingMinutes: 1440, FullTestHours: 168, ServerID: "12345"}) {
		t.Fatalf("limits: %+v %v", c, err)
	}
	if c, err = parseConfig([]byte(`{"ping_minutes":1,"full_test_hours":0,"server_id":""}`)); err != nil || c.PingMinutes != 1 || c.FullTestHours != 0 || c.ServerID != "" {
		t.Fatalf("lower limits: %+v %v", c, err)
	}
	bad := []string{
		`[]`, `{"ping_minutes":0}`, `{"ping_minutes":1441}`, `{"ping_minutes":"5"}`,
		`{"full_test_hours":-1}`, `{"full_test_hours":169}`,
		`{"server_id":"abc"}`, `{"server_id":"12 34"}`, `{"server_id":"1234567890123"}`, `{"server_id":"1&x=2"}`,
	}
	for _, in := range bad {
		if _, err := parseConfig([]byte(in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if (config{PingMinutes: 5, FullTestHours: 2}).fullEvery().Hours() != 2 || (config{PingMinutes: 5}).fullEvery() != 0 {
		t.Error("fullEvery")
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct{ in, key, want string }{
		{"", "reachable", "Internet erreichbar"}, {"de", "last_measurement", "Letzte Messung"}, {"de-DE", "run_ping", "Ping jetzt"},
		{"en", "reachable", "Internet reachable"}, {"EN_us", "run_speedtest", "Run speed test"}, {"fr", "run_speedtest", "Speedtest jetzt"},
		{"en", "last_measurement", "Last measurement"},
	} {
		if got := text(tc.in, tc.key); got != tc.want {
			t.Errorf("text(%q,%q) = %q, want %q", tc.in, tc.key, got, tc.want)
		}
	}
	var de, en []string
	for k := range textDE {
		de = append(de, k)
	}
	for k := range textEN {
		en = append(en, k)
	}
	sort.Strings(de)
	sort.Strings(en)
	if !reflect.DeepEqual(de, en) {
		t.Fatalf("de and en names differ: %v %v", de, en)
	}
}

func TestPluginFiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID         string            `yaml:"id"`
		Name       map[string]string `yaml:"name"`
		Version    string            `yaml:"version"`
		Protocol   int               `yaml:"protocol"`
		Provides   []string          `yaml:"provides"`
		Executable string            `yaml:"executable"`
		UI         struct {
			Actions []struct{ ID, Min string } `yaml:"actions"`
		} `yaml:"ui"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "speedtest" || m.Version != "0.1.0" || m.Protocol != 1 || m.Executable != "plugin-speedtest" ||
		len(m.Provides) != 0 || m.Name["de"] != "Speedtest" || m.Name["en"] != "Speedtest" {
		t.Fatalf("manifest: %+v", m)
	}
	var ids []string
	for _, a := range m.UI.Actions {
		ids = append(ids, a.ID)
		if a.Min != "admin" {
			t.Errorf("action %s is not admin-only", a.ID)
		}
	}
	if !reflect.DeepEqual(ids, []string{"status", "run"}) {
		t.Errorf("actions: %v", ids)
	}

	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	b, _ := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if len(schema.Required) != 0 || len(p) != 3 ||
		p["ping_minutes"]["minimum"] != float64(1) || p["ping_minutes"]["maximum"] != float64(1440) || p["ping_minutes"]["default"] != float64(5) ||
		p["full_test_hours"]["minimum"] != float64(0) || p["full_test_hours"]["maximum"] != float64(168) || p["full_test_hours"]["default"] != float64(0) ||
		p["server_id"]["type"] != "string" {
		t.Fatalf("schema: %+v", schema)
	}
	for _, lang := range []string{"de", "en"} {
		var tx map[string]string
		b, _ := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		for name, prop := range p {
			if tx[prop["title"].(string)] == "" {
				t.Errorf("%s: no text for %s", lang, name)
			}
		}
		if d := tx["speedtest.config.full_test_hours"]; !strings.Contains(d, "Megabyte") && !strings.Contains(d, "megabytes") {
			t.Errorf("%s: full test description does not warn about data use: %q", lang, d)
		}
	}
}
