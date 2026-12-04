# HSP-Speedtest

Speedtest-Plugin für HomeSphere. Es misst die Internetverbindung mit Servern von [Speedtest.net](https://www.speedtest.net):
die Latenz (Ping, Jitter) in einem einstellbaren Intervall und, wenn gewünscht, in größeren Abständen einen vollständigen
Speedtest (Download und Upload). Plugin-ID: `speedtest`. Die Messung nutzt die Bibliothek
[speedtest-go](https://github.com/showwin/speedtest-go) (MIT, nur das Paket `speedtest`).

## Was es kann

Das Plugin legt ein Gerät **Speedtest** an (Namen nach Systemsprache, de/en):

| Wert | Bedeutung |
|---|---|
| **Ping** (ms) | Median der Ping-Messungen eines Durchlaufs (zehn Messungen) |
| **Jitter** (ms) | mittlere Abweichung aufeinanderfolgender Ping-Messungen eines Durchlaufs |
| **Download** (Mbit/s) | nur der vollständige Test setzt ihn; bis ein Test lief, ist er leer |
| **Upload** (Mbit/s) | wie Download |
| **Internet erreichbar** | Binärsensor: aus, wenn ein Ping-Durchlauf ganz scheitert (kein Server antwortet, kein Server gefunden) |
| **Server** (Diagnose) | der verwendete Messserver: `Anbieter (Ort, Land)` |
| **Anbieter** (Diagnose) | Name des Internetanbieters, soweit Speedtest.net ihn nennt |
| **Letzte Messung** | Zeitpunkt des letzten Durchlaufs (auch eines fehlgeschlagenen), in der Zeitzone des Betrachters |
| Schaltfläche **Ping jetzt** | misst sofort |
| Schaltfläche **Speedtest jetzt** | führt sofort den vollständigen Test aus, auch wenn das Intervall auf 0 steht |

Scheitert ein Ping-Durchlauf, sind Ping und Jitter „nicht verfügbar“ (Grund `no_response`) und **Internet erreichbar** steht auf
aus; Download und Upload behalten ihren letzten Wert. Die externe IP-Adresse und der Standort, die Speedtest.net beim
Anbieter-Abruf mitliefert, werden verworfen: sie erscheinen in keinem Wert, keinem Attribut und keinem Log.

Messungen laufen nie gleichzeitig. Drückt jemand eine Schaltfläche während einer Messung, wird die Anfrage einmal vorgemerkt und
danach ausgeführt. Jeder Ping-Durchlauf ist auf 30 Sekunden begrenzt, ein vollständiger Test (Ping, Download, Upload) auf
120 Sekunden. Der erste Ping läuft sofort beim Start, ein vollständiger Test nie (er verbraucht Daten).

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-Speedtest` eintragen. HomeSphere lädt das Paket des neuesten Releases für die
eigene Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht
danach alle 6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

In der Verwaltung unter Plugins → Speedtest konfigurieren und aktivieren. Alle Einstellungen sind optional:

- `ping_minutes`: Intervall der Latenzmessung in Minuten, 1–1440, Standard 5.
- `full_test_hours`: Intervall des vollständigen Speedtests in Stunden, 0–168, Standard 0 (= aus).
  **Achtung Datenverbrauch:** Ein vollständiger Test lädt je zehn Sekunden lang Daten herunter und hoch und überträgt je nach
  Anschluss mehrere hundert Megabyte, bei Glasfaser auch mehr. Auf Anschlüssen mit Volumenbegrenzung (Mobilfunk) das Intervall
  groß wählen oder bei 0 lassen und den Test nur per Schaltfläche starten.
- `server_id`: feste Speedtest.net-Server-ID (nur Ziffern). Leer: Das Plugin holt die Liste der Server in der Nähe und nimmt den mit
  der niedrigsten Latenz. Diese Wahl wird höchstens alle 24 Stunden erneuert, oder früher nach drei fehlgeschlagenen
  Ping-Durchläufen in Folge. Bei fester ID wird der Server nicht neu gewählt; nach drei Fehlschlägen in Folge wird er erneut
  abgefragt. Eine ungültige oder unbekannte ID gilt als nicht erreichbar, es gibt keinen Rückfall auf die Liste.

Änderungen der Einstellungen gelten sofort, ohne Neustart des Plugins; die Messung beginnt dann von vorn. Die Plugin-Aktionen
(nur Administratoren) sind `status` (konfiguriert, schon gemessen, erreichbar, letzter Fehler als Satz, letzte erfolgreiche
Messung) und `run` (sofort messen; mit `{"full": true}` den vollständigen Test).

Ein Fehler wird einmal als Warnung geloggt und nicht bei jedem weiteren Durchlauf; ebenso einmal die Rückkehr. Der Text steht
immer als Satz („timed out“, „the server did not answer“, „request failed“), nie als Rohtext des Netzwerkfehlers, denn der kann
Adressen enthalten.

## Grenzen

**Der Ping ist kein ICMP-Ping.** Das Plugin misst die Antwortzeit einer kleinen HTTP-Anfrage (`latency.txt`) an den Messserver,
weil ICMP Root-Rechte bräuchte. Das schließt den Verbindungsaufbau und die Verarbeitung auf dem Server ein und liegt deshalb
meist etwas über einem `ping`. Als Verlaufswert taugt er trotzdem, solange der Server derselbe bleibt.

**Die Werte hängen vom Server ab.** Latenz und Durchsatz zeigen die Strecke zum gewählten Messserver, nicht „das Internet“
schlechthin; ein anderer Server liefert andere Zahlen. Wer Vergleichbarkeit über Wochen will, setzt `server_id` fest. Ein
einzelner Server kann auch überlastet sein oder ausfallen. **Internet erreichbar** meldet deshalb „aus“, wenn der gewählte Server
nicht antwortet, auch wenn die Leitung in Ordnung ist; nach drei Fehlschlägen sucht das Plugin (ohne feste ID) einen anderen.

**Der Test misst den Anschluss des Plugin-Rechners**, nicht den des Geräts, auf dem man HomeSphere öffnet. Läuft er auf einem
Raspberry Pi, kann dessen Netzwerkkarte oder CPU die Zahlen begrenzen. Der vollständige Test nutzt höchstens vier parallele
Verbindungen.

**Speedtest.net ist ein Fremddienst.** Das Plugin ruft die öffentlichen Endpunkte (Serverliste, Server-Info, Messserver) auf,
wie es die Bibliothek tut; ändert Speedtest.net sie, kann das Plugin ausfallen, bis die Bibliothek nachzieht.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/speedtest-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests laufen ausschließlich gegen `httptest`-Fakes, nie gegen Speedtest.net: die Plugin-Logik gegen einen Fake hinter der
Schnittstelle `measurer` (`measure.go`), der Adapter auf speedtest-go (`adapter.go`) gegen einen Fake der Speedtest.net-Endpunkte,
auf den ein umleitender `http.Client` die festen URLs der Bibliothek lenkt.

Aufbau: `main.go` (Handler, Konfigurationswechsel, Schaltflächen, Aktionen), `session.go` (Messschleife, Serverwahl,
Berichte), `measure.go` (Schnittstelle, Median, Jitter), `adapter.go` (speedtest-go), `config.go`, `names.go`.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
