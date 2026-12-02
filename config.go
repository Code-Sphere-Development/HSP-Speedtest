package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// config is the plugin configuration (plugin/schema.json), with defaults
// applied. It is comparable: ConfigChanged compares it with the running one.
type config struct {
	PingMinutes   int
	FullTestHours int    // 0 = no scheduled full test
	ServerID      string // "" = pick the server with the lowest latency
}

const (
	defaultPingMinutes = 5
	minPingMinutes     = 1
	maxPingMinutes     = 1440
	maxFullTestHours   = 168
	maxServerIDLen     = 12
)

// parseConfig validates the configuration. The errors never repeat values.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		PingMinutes   *int   `json:"ping_minutes"`
		FullTestHours *int   `json:"full_test_hours"`
		ServerID      string `json:"server_id"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{PingMinutes: defaultPingMinutes, ServerID: strings.TrimSpace(in.ServerID)}
	if p := in.PingMinutes; p != nil {
		if *p < minPingMinutes || *p > maxPingMinutes {
			return config{}, errors.New("configuration: ping_minutes must be between 1 and 1440")
		}
		c.PingMinutes = *p
	}
	if h := in.FullTestHours; h != nil {
		if *h < 0 || *h > maxFullTestHours {
			return config{}, errors.New("configuration: full_test_hours must be between 0 and 168")
		}
		c.FullTestHours = *h
	}
	if !validServerID(c.ServerID) {
		return config{}, errors.New("configuration: server_id must be the numeric ID of a Speedtest.net server")
	}
	return c, nil
}

// validServerID accepts "" or a short run of digits: the ID ends up in a
// request URL, so nothing else may pass.
func validServerID(id string) bool {
	if id == "" {
		return true
	}
	if len(id) > maxServerIDLen {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (c config) pingEvery() time.Duration { return time.Duration(c.PingMinutes) * time.Minute }

// fullEvery is 0 if the scheduled full test is off.
func (c config) fullEvery() time.Duration { return time.Duration(c.FullTestHours) * time.Hour }
