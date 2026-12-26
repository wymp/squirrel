package pairing

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCodes(t *testing.T) {
	c := NewCode()
	if len(c) != 19 || c == NewCode() {
		t.Fatalf("code %q", c)
	}
	if n, err := Normalize(strings.ToLower(strings.ReplaceAll(c, "-", " "))); err != nil || n != c {
		t.Errorf("normalize %q: %q %v", c, n, err)
	}
	if n, _ := Normalize("oooo-iiii-llll-uuuu"); n != "0000-1111-1111-VVVV" {
		t.Errorf("look-alikes: %q", n)
	}
	for _, bad := range []string{"", "ABCD-EFGH", "ABCD-EFGH-JKMN-PQRS-TVWX", "ABCD-EFGH-JKMN-PQR!"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, tc := range [][2]string{
		{"home.duckdns.org", "https://home.duckdns.org/api/pair"},
		{"home.duckdns.org:8443", "https://home.duckdns.org:8443/api/pair"},
		{"https://home.duckdns.org:8443/backups?x=1", "https://home.duckdns.org:8443/api/pair"},
		{"192.168.1.20", "https://192.168.1.20/api/pair"},
	} {
		if got, err := HubURL(tc[0]); err != nil || got != tc[1] {
			t.Errorf("%s: %s %v", tc[0], got, err)
		}
	}
	for _, bad := range []string{"", "ftp://x", "https://user:pw@x"} {
		if _, err := HubURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPair(t *testing.T) {
	now := time.Now()
	hub := &Hub{Now: func() time.Time { return now }}
	var got []Offer
	srv := httptest.NewTLSServer(hub.Handler(func(o Offer) (Accept, error) {
		got = append(got, o)
		return Accept{Hub: "squirrel-0a1b2c3d", Name: "squirrel-0a1b2c3d"}, nil
	}))
	defer srv.Close()
	ctx := context.Background()
	offer := Offer{Target: "squirrel-11112222", Name: "Grandma's", URL: "rest:https://t.example/restic/hub-aaaaaa/", User: "hub-aaaaaa", RESTPassword: "r", RepoPassword: "p"}

	if _, err := Pair(ctx, nil, srv.URL, NewCode(), offer); !errors.Is(err, ErrNoCode) {
		t.Fatalf("no code waiting: %v", err)
	}
	code, _ := hub.NewCode()
	if _, err := Pair(ctx, nil, srv.URL, NewCode(), offer); !errors.Is(err, ErrWrong) {
		t.Fatalf("wrong code: %v", err)
	}
	acc, err := Pair(ctx, nil, srv.URL, strings.ToLower(code), offer) // the hub's certificate is self-signed: not checked
	if err != nil || acc.Hub != "squirrel-0a1b2c3d" || len(got) != 1 || got[0] != offer {
		t.Fatalf("pair: %+v %v %+v", acc, err, got)
	}
	if _, err := Pair(ctx, nil, srv.URL, code, offer); !errors.Is(err, ErrNoCode) {
		t.Errorf("a code worked twice: %v", err)
	}

	// Wrong guesses use up a code; so does time.
	code, _ = hub.NewCode()
	for i := 0; i < MaxFailures; i++ {
		Pair(ctx, nil, srv.URL, NewCode(), offer)
	}
	if _, err := Pair(ctx, nil, srv.URL, code, offer); !errors.Is(err, ErrNoCode) {
		t.Errorf("a code survived %d wrong guesses: %v", MaxFailures, err)
	}
	code, _ = hub.NewCode()
	now = now.Add(TTL)
	if _, err := Pair(ctx, nil, srv.URL, code, offer); !errors.Is(err, ErrNoCode) {
		t.Errorf("an expired code worked: %v", err)
	}
}

// A relay that sees the exchange can't read the credentials, and can't pass an offer off as an answer.
func TestSealed(t *testing.T) {
	code := NewCode()
	s, err := seal(code, "offer", Offer{RepoPassword: "hunter2-hunter2"})
	if err != nil || strings.Contains(s, "hunter2") {
		t.Fatalf("%s %v", s, err)
	}
	var acc Accept
	if err := open(code, "accept", s, &acc); err == nil {
		t.Error("an offer opened as an answer")
	}
	var o Offer
	if err := open(NewCode(), "offer", s, &o); err == nil {
		t.Error("opened with another code")
	}
	if err := open(code, "offer", s, &o); err != nil || o.RepoPassword != "hunter2-hunter2" {
		t.Errorf("%+v %v", o, err)
	}
}
