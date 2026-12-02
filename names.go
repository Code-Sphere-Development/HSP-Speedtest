package main

import "strings"

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

var textDE = map[string]string{
	"ping": "Ping", "jitter": "Jitter", "download": "Download", "upload": "Upload",
	"reachable": "Internet erreichbar", "server": "Server", "isp": "Anbieter",
	"last_measurement": "Letzte Messung",
	"run_ping":         "Ping jetzt", "run_speedtest": "Speedtest jetzt",
}

var textEN = map[string]string{
	"ping": "Ping", "jitter": "Jitter", "download": "Download", "upload": "Upload",
	"reachable": "Internet reachable", "server": "Server", "isp": "Provider",
	"last_measurement": "Last measurement",
	"run_ping":         "Ping now", "run_speedtest": "Run speed test",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}
