package target

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/usage"
)

func TestStatus(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.BackupTarget = true
	doc.Target.Sources = []config.Source{
		{ID: "hub-aaaaaa", Name: "Hub", Kind: config.SourceHub},
		{ID: "old-bbbbbb", Name: "Old", Kind: config.SourceHub, Revoked: true},
	}
	secrets := mapSecrets{config.SourceRESTSecret("hub-aaaaaa"): "pw", config.SourceRESTSecret("old-bbbbbb"): "pw2"}
	space := &usage.Estimate{Size: 1000, Free: 50, HasRate: true, Rate: 2 << 20}
	status := StatusHandler(func() *config.Document { return doc }, secrets, func() *usage.Estimate { return space })

	// A stand-in rest-server, behind the front a relayed target's tunnel reaches.
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hub-aaaaaa/config" {
			w.Write([]byte("rest-server"))
			return
		}
		http.NotFound(w, r)
	}))
	defer rest.Close()
	front := httptest.NewServer(Front(status, strings.TrimPrefix(rest.URL, "http://")))
	defer front.Close()
	ctx := context.Background()

	st, err := FetchStatus(ctx, nil, "rest:"+front.URL+"/hub-aaaaaa/", "hub-aaaaaa", "pw")
	if err != nil || st.Unit != "squirrel-0a1b2c3d" || st.Space == nil || st.Space.Free != 50 || st.Space.Percent() != 95 {
		t.Fatalf("%+v %v", st, err)
	}
	if resp, err := http.Get(front.URL + "/hub-aaaaaa/config"); err != nil || resp.StatusCode != 200 {
		t.Errorf("the front doesn't pass the rest to rest-server: %v %v", resp, err)
	}
	for _, c := range []struct{ url, user, pw string }{
		{"/hub-aaaaaa/", "hub-aaaaaa", "wrong"},
		{"/hub-aaaaaa/", "old-bbbbbb", "pw2"}, // another account's password
		{"/old-bbbbbb/", "old-bbbbbb", "pw2"}, // revoked
		{"/nobody-cccccc/", "nobody-cccccc", ""},
	} {
		if _, err := FetchStatus(ctx, nil, "rest:"+front.URL+c.url, c.user, c.pw); err == nil || !strings.Contains(err.Error(), "401") {
			t.Errorf("%s as %s: %v", c.url, c.user, err)
		}
	}
	doc.Capabilities.BackupTarget = false
	if _, err := FetchStatus(ctx, nil, "rest:"+front.URL+"/hub-aaaaaa/", "hub-aaaaaa", "pw"); err == nil {
		t.Error("answered while not a target")
	}
	doc.Capabilities.BackupTarget = true

	// Another rest-server: no status.
	if _, err := FetchStatus(ctx, nil, "rest:"+rest.URL+"/hub-aaaaaa/", "hub-aaaaaa", "pw"); !errors.Is(err, ErrNoStatus) {
		t.Errorf("another rest-server: %v", err)
	}
	if _, err := FetchStatus(ctx, nil, "rest:http://t.example/restic/x/", "x", "y"); err == nil {
		t.Error("plain HTTP to another host")
	}

	// The watcher keeps a target's last answer while it can't be reached.
	url := "rest:" + front.URL + "/hub-aaaaaa/"
	w := &Watcher{Dests: func(context.Context) ([]Dest, error) {
		return []Dest{{ID: "t1", URL: url, User: "hub-aaaaaa", Password: "pw"}, {ID: "plain", URL: "rest:" + rest.URL + "/hub-aaaaaa/", User: "hub-aaaaaa", Password: "pw"}}, nil
	}, HTTP: &http.Client{Timeout: 2 * time.Second}}
	w.Check(ctx)
	if got, ok := w.Get("t1"); !ok || got.Status == nil || got.Err != "" {
		t.Errorf("t1: %+v", got)
	}
	if got, _ := w.Get("plain"); !got.NoStats || got.Err != "" {
		t.Errorf("plain: %+v", got)
	}
	url = "rest:http://127.0.0.1:1/hub-aaaaaa/"
	w.Check(ctx)
	if got, _ := w.Get("t1"); got.Err == "" || got.Status == nil || got.Status.Space.Free != 50 {
		t.Errorf("unreachable: %+v", got)
	}
	var none *Watcher
	if _, ok := none.Get("t1"); ok {
		t.Error("a nil watcher answered")
	}
}
