package wifi

import (
	"context"
	"testing"
	"time"
)

type fakeOps struct {
	st       Status
	saved    string
	setupErr error
	joinRes  JoinResult
	joins    []Choice
	toggles  []bool
}

func (f *fakeOps) WiFiStatus(context.Context) (Status, string, error) { return f.st, f.saved, nil }
func (f *fakeOps) SetupNetwork(_ context.Context, on bool) error {
	f.toggles = append(f.toggles, on)
	if f.setupErr != nil {
		return f.setupErr
	}
	f.st.SetupNetwork = on
	return nil
}
func (f *fakeOps) JoinWiFi(_ context.Context, c Choice, later bool) (JoinResult, error) {
	f.joins = append(f.joins, c)
	if later {
		f.saved = c.SSID
		return JoinResult{Saved: true}, nil
	}
	if f.joinRes.Joined {
		f.st.SetupNetwork, f.st.Client, f.saved = false, ClientProfile, c.SSID
	}
	return f.joinRes, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newSupervisor(f *fakeOps, complete *bool, c *clock, changes *int) *Supervisor {
	return &Supervisor{Ops: f, SetupComplete: func() bool { return *complete }, Now: c.now,
		OnChange: func() { *changes++ }, Grace: time.Minute, Rescue: 5 * time.Minute, Retry: 10 * time.Minute,
		RetryFor: 90 * time.Second}
}

func TestSupervisorSetup(t *testing.T) {
	ctx := context.Background()
	f := &fakeOps{st: Status{WiFi: "wlan0"}}
	complete, changes := false, 0
	c := &clock{t: time.Unix(1_000_000, 0)}
	s := newSupervisor(f, &complete, c, &changes)

	// A unit being set up waits for a network it knows, then brings the setup network up.
	s.Tick(ctx)
	if s.SetupNetworkOn() || len(f.toggles) != 0 {
		t.Fatal("up during the grace period")
	}
	c.advance(time.Minute)
	s.Tick(ctx)
	if !s.SetupNetworkOn() || changes != 1 {
		t.Fatalf("not up after the grace period: %v %d", f.toggles, changes)
	}

	// The owner chooses a network: the page answers first, the unit joins on the next check.
	f.joinRes = JoinResult{Joined: true, Saved: true}
	if _, err := s.Join(ctx, Choice{SSID: "Home", Password: "correct horse"}, false); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); st.Joining != "Home" || len(f.joins) != 0 {
		t.Fatalf("joined before the page answered: %+v", st)
	}
	s.Tick(ctx)
	st := s.State()
	if st.Joining != "" || st.Last == nil || !st.Last.Result.Joined || st.SetupNetwork || st.Saved != "Home" || changes != 2 {
		t.Fatalf("after joining: %+v changes=%d", st, changes)
	}
	// On Wi-Fi as a client, it stays down, set up or not.
	c.advance(time.Hour)
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Error("up while the Wi-Fi is a client")
	}
}

func TestSupervisorEthernet(t *testing.T) {
	ctx := context.Background()
	f := &fakeOps{st: Status{WiFi: "wlan0", Ethernet: true}}
	complete, changes := false, 0
	c := &clock{t: time.Unix(1_000_000, 0)}
	s := newSupervisor(f, &complete, c, &changes)
	s.Tick(ctx)
	c.advance(time.Minute)
	s.Tick(ctx)
	if !s.SetupNetworkOn() {
		t.Fatal("a unit being set up over Ethernet should still offer the setup network")
	}
	// Setup finished (over Ethernet): it goes.
	complete = true
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Error("still up after setup")
	}
	// Set up and on Ethernet, the setup network stays away.
	c.advance(time.Hour)
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Error("up on a connected unit")
	}
}

func TestSupervisorRescue(t *testing.T) {
	ctx := context.Background()
	f := &fakeOps{st: Status{WiFi: "wlan0", Client: ClientProfile}}
	complete, changes := true, 0
	c := &clock{t: time.Unix(1_000_000, 0)}
	s := newSupervisor(f, &complete, c, &changes)
	s.Tick(ctx)
	// The network goes away (the unit moved house).
	f.st.Client = ""
	s.Tick(ctx)
	c.advance(4 * time.Minute)
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Fatal("up before the rescue delay")
	}
	c.advance(time.Minute)
	s.Tick(ctx)
	if !s.SetupNetworkOn() {
		t.Fatal("no setup network for a unit that lost its network")
	}
	// Nobody comes: after a while it steps aside to look for its network, then comes back.
	c.advance(10 * time.Minute)
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Fatal("didn't step aside")
	}
	c.advance(time.Minute)
	s.Tick(ctx)
	if s.SetupNetworkOn() {
		t.Fatal("came back too soon")
	}
	c.advance(time.Minute)
	s.Tick(ctx)
	if !s.SetupNetworkOn() {
		t.Fatal("didn't come back")
	}
	// Someone's on it: it stays.
	f.st.Stations = 1
	c.advance(30 * time.Minute)
	s.Tick(ctx)
	if !s.SetupNetworkOn() {
		t.Error("stepped aside with a phone on it")
	}
	// A failed join: the helper brings the setup network back, and the page says why.
	f.joinRes = JoinResult{Reason: "the password was wrong"}
	s.Join(ctx, Choice{SSID: "Dad's", Password: "wrong horse"}, false)
	s.Tick(ctx)
	if st := s.State(); st.Last == nil || st.Last.Result.Reason != "the password was wrong" || !st.SetupNetwork {
		t.Errorf("failed join: %+v", st)
	}
}

func TestSupervisorLater(t *testing.T) {
	f := &fakeOps{st: Status{WiFi: "wlan0", Ethernet: true}}
	complete, changes := true, 0
	s := newSupervisor(f, &complete, &clock{t: time.Unix(1_000_000, 0)}, &changes)
	res, err := s.Join(context.Background(), Choice{SSID: "Dad's", Password: "his password"}, true)
	if err != nil || !res.Saved || s.State().Saved != "Dad's" || s.State().Joining != "" {
		t.Errorf("later: %+v %v %+v", res, err, s.State())
	}
	if _, err := s.Join(context.Background(), Choice{SSID: "x", Password: "short"}, true); err == nil {
		t.Error("accepted a short password")
	}
}

func TestSupervisorNoWiFi(t *testing.T) {
	f := &fakeOps{st: Status{}}
	complete, changes := false, 0
	c := &clock{t: time.Unix(1_000_000, 0)}
	s := newSupervisor(f, &complete, c, &changes)
	c.advance(time.Hour)
	s.Tick(context.Background())
	if len(f.toggles) != 0 {
		t.Error("tried a setup network without Wi-Fi")
	}
}
