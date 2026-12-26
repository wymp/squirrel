// Package card renders a unit's card (decision S25): what the owner needs to set the unit up, outside, and the unit
// key that recovers it, inside. It produces a self-contained printable HTML page (no external resources) and a
// plain-text version.
package card

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"

	"rsc.io/qr"
)

// Info is what a card shows.
type Info struct {
	UnitID            string
	SetupCode         string
	SyncthingDeviceID string
	UnitKey           string
	Created           time.Time
}

// WiFiQRPayload is the standard "join this network" QR payload for the setup network, which phone cameras offer
// to join directly. The network's name is the unit ID.
func WiFiQRPayload(ssid, passphrase string) string {
	esc := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)
	return fmt.Sprintf("WIFI:T:WPA;S:%s;P:%s;;", esc.Replace(ssid), esc.Replace(passphrase))
}

// Text is the card as plain text.
func Text(i Info) string {
	return fmt.Sprintf(`SQUIRREL UNIT CARD
==================

Unit:               %s
Setup Wi-Fi:        %s
Setup code:         %s
Syncthing device:   %s

KEEP SAFE - unit key: %s
  Unlocks this unit's drives and restores the unit if it's replaced.
  Anyone holding it can read your drives.

Made %s.
`, i.UnitID, i.UnitID, i.SetupCode, i.SyncthingDeviceID, i.UnitKey, i.Created.UTC().Format("2006-01-02"))
}

// HTML is the card as a printable page.
func HTML(i Info) ([]byte, error) {
	wifi, err := QRSVG(WiFiQRPayload(i.UnitID, i.SetupCode))
	if err != nil {
		return nil, err
	}
	dev, err := QRSVG(i.SyncthingDeviceID)
	if err != nil {
		return nil, err
	}
	key, err := QRSVG(i.UnitKey)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	err = page.Execute(&buf, map[string]any{
		"I": i, "Created": i.Created.UTC().Format("2006-01-02"),
		"WiFiQR": wifi, "DeviceQR": dev, "KeyQR": key,
	})
	return buf.Bytes(), err
}

// QRSVG renders text as an inline SVG QR code with a four-module quiet zone (the card, and the dashboard's device
// ID for Syncthing's apps).
func QRSVG(text string) (template.HTML, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", fmt.Errorf("encoding QR code: %w", err)
	}
	const quiet = 4
	n := c.Size + 2*quiet
	var path strings.Builder
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	svg := fmt.Sprintf(`<svg class="qr" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="%d" height="%d" fill="#fff"/><path d="%s" fill="#000"/></svg>`, n, n, n, n, path.String())
	return template.HTML(svg), nil // built only from integers above
}

var page = template.Must(template.New("card").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Squirrel unit card: {{.I.UnitID}}</title>
<style>
  @page { size: A4; margin: 12mm; }
  body { font-family: system-ui, -apple-system, "Segoe UI", sans-serif; color: #111; margin: 0; padding: 12mm; }
  .note { font-size: 10pt; color: #555; max-width: 170mm; }
  .card { width: 85.6mm; min-height: 54mm; box-sizing: border-box; border: 0.3mm dashed #888; border-radius: 3mm;
          padding: 4mm; display: inline-block; vertical-align: top; margin: 0 4mm 6mm 0; page-break-inside: avoid; }
  .card h1 { font-size: 10pt; margin: 0 0 2mm; letter-spacing: 0.05em; text-transform: uppercase; }
  .row { display: flex; gap: 3mm; align-items: flex-start; }
  .qr { width: 24mm; height: 24mm; flex: none; }
  .label { font-size: 6.5pt; color: #555; text-transform: uppercase; letter-spacing: 0.04em; margin-top: 1.2mm; }
  .value { font-family: ui-monospace, "DejaVu Sans Mono", Menlo, monospace; font-size: 9pt; word-break: break-all; }
  .big { font-size: 11pt; font-weight: 600; }
  .secret { border-color: #b00; }
  .secret h1 { color: #b00; }
  .warn { font-size: 7pt; margin-top: 2mm; }
</style>
</head>
<body>
<p class="note">Print this page and cut out both cards along the dashed lines (or save it somewhere safe). The first
card is for setting the unit up and can stay with it. <strong>Keep the second card private:</strong> its unit key
unlocks the unit's drives and restores the unit if it ever has to be replaced.</p>

<div class="card">
  <h1>Squirrel · setup</h1>
  <div class="row">
    {{.WiFiQR}}
    <div>
      <div class="label">Unit and setup Wi-Fi</div>
      <div class="value big">{{.I.UnitID}}</div>
      <div class="label">Setup code</div>
      <div class="value big">{{.I.SetupCode}}</div>
      <div class="warn">Scan to join the setup Wi-Fi; the setup wizard opens on its own.</div>
    </div>
  </div>
  <div class="row" style="margin-top:2mm">
    {{.DeviceQR}}
    <div>
      <div class="label">Syncthing device ID</div>
      <div class="value">{{.I.SyncthingDeviceID}}</div>
    </div>
  </div>
</div>

<div class="card secret">
  <h1>Squirrel · unit key · keep safe</h1>
  <div class="row">
    {{.KeyQR}}
    <div>
      <div class="label">Unit</div>
      <div class="value">{{.I.UnitID}}</div>
      <div class="label">Unit key</div>
      <div class="value big">{{.I.UnitKey}}</div>
    </div>
  </div>
  <div class="warn">Unlocks this unit's drives and restores the unit if it's replaced. Anyone holding it can read
  your drives. Made {{.Created}}.</div>
</div>
</body>
</html>
`))
