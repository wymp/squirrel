package card

import (
	"strings"
	"testing"
	"time"
)

var info = Info{
	UnitID:            "squirrel-0a1b2c3d",
	SetupCode:         "umug-u5xu-49tv",
	SyncthingDeviceID: "WXFWNGK-JP3XWCI-IQRAJOB-WQNCKQD-ZJPNLUS-3OA67CC-RKPSITI-2KX6MQ4",
	UnitKey:           "000G-40R4-0M30-E209-185G-R38E-1YZ4",
	Created:           time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC),
}

func TestHTML(t *testing.T) {
	out, err := HTML(info)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{info.UnitID, info.SetupCode, info.SyncthingDeviceID, info.UnitKey, "<svg", "2026-12-25"} {
		if !strings.Contains(s, want) {
			t.Errorf("card is missing %q", want)
		}
	}
	if strings.Count(s, "<svg") != 3 {
		t.Errorf("want 3 QR codes, got %d", strings.Count(s, "<svg"))
	}
	if strings.Contains(s, "http://") && !strings.Contains(s, "http://www.w3.org/2000/svg") || strings.Contains(s, "https://") {
		t.Error("card must not load external resources")
	}
}

func TestWiFiQRPayload(t *testing.T) {
	if got := WiFiQRPayload("squirrel-0a1b2c3d", "umug-u5xu-49tv"); got != "WIFI:T:WPA;S:squirrel-0a1b2c3d;P:umug-u5xu-49tv;;" {
		t.Errorf("got %q", got)
	}
	if got := WiFiQRPayload(`a;b`, `c:d\e`); got != `WIFI:T:WPA;S:a\;b;P:c\:d\\e;;` {
		t.Errorf("escaping: got %q", got)
	}
}

func TestText(t *testing.T) {
	s := Text(info)
	for _, want := range []string{info.UnitID, info.SetupCode, info.UnitKey} {
		if !strings.Contains(s, want) {
			t.Errorf("text card is missing %q", want)
		}
	}
}
