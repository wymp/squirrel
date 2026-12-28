package wifi

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Ops are the helper's Wi-Fi operations, as the manager calls them.
type Ops interface {
	WiFiStatus(ctx context.Context) (st Status, saved string, err error)
	SetupNetwork(ctx context.Context, on bool) error
	JoinWiFi(ctx context.Context, c Choice, later bool) (JoinResult, error)
}

// Supervisor decides when the setup network is up (S15), in the manager:
//
//   - A unit being set up brings it up once it has waited Grace for a network it already knows (Raspberry Pi Imager's
//     Wi-Fi), whenever its Wi-Fi isn't a client: with Ethernet plugged in too, so a phone can still set it up.
//   - A unit that's set up brings it up after Rescue without any network (its Wi-Fi changed, or it moved house), so
//     the owner can give it the new one. While nobody is on it, it steps aside for RetryFor every Retry, so the unit
//     rejoins its own network if that comes back.
//   - It's down whenever the Wi-Fi is a client.
//
// Joining a network goes through it too: the phone that asked is on the setup network, which goes away as the unit
// joins, so the page answers first and the join happens here a moment later.
type Supervisor struct {
	Ops           Ops
	SetupComplete func() bool
	// OnChange is called when the setup network comes up or goes down (Caddy serves it, task 0015).
	OnChange func()
	Log      *slog.Logger
	Grace    time.Duration
	Rescue   time.Duration
	Retry    time.Duration
	RetryFor time.Duration
	// Interval between checks; a request to join is acted on at once.
	Interval time.Duration
	Now      func() time.Time

	mu           sync.Mutex
	started      time.Time
	offlineSince time.Time
	setupSince   time.Time
	retryUntil   time.Time
	on           bool
	status       Status
	saved        string
	pending      *Choice
	joining      string
	last         *Outcome
	kick         chan struct{}
}

// Outcome is the last attempt to join a network, for the Wi-Fi page.
type Outcome struct {
	SSID   string     `json:"ssid"`
	Result JoinResult `json:"result"`
	Err    string     `json:"err,omitempty"`
	At     time.Time  `json:"at"`
}

// State is what the Wi-Fi page shows.
type State struct {
	Status       Status
	Saved        string
	SetupNetwork bool
	Joining      string // the network the unit is joining right now
	Last         *Outcome
}

func (s *Supervisor) init() {
	if s.kick == nil {
		s.kick = make(chan struct{}, 1)
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.started.IsZero() {
		s.started = s.Now()
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
}

// Defaults are the timings on a unit.
func (s *Supervisor) defaults() {
	if s.Grace == 0 {
		s.Grace = time.Minute
	}
	if s.Rescue == 0 {
		s.Rescue = 5 * time.Minute
	}
	if s.Retry == 0 {
		s.Retry = 10 * time.Minute
	}
	if s.RetryFor == 0 {
		s.RetryFor = 90 * time.Second
	}
	if s.Interval == 0 {
		s.Interval = 10 * time.Second
	}
}

// Run checks every Interval until ctx ends.
func (s *Supervisor) Run(ctx context.Context) {
	s.mu.Lock()
	s.init()
	s.defaults()
	s.mu.Unlock()
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
			// Let the page that asked reach the phone before the setup network goes.
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}
}

// Tick checks once: a requested join, then whether the setup network should be up.
func (s *Supervisor) Tick(ctx context.Context) {
	s.mu.Lock()
	s.init()
	s.defaults()
	if p := s.pending; p != nil {
		s.pending, s.joining = nil, p.SSID
		s.mu.Unlock()
		res, err := s.Ops.JoinWiFi(ctx, *p, false)
		s.mu.Lock()
		out := &Outcome{SSID: p.SSID, Result: res, At: s.Now()}
		if err != nil {
			out.Err = err.Error()
			s.Log.Warn("joining Wi-Fi", "ssid", p.SSID, "err", err)
		} else if res.Joined {
			s.Log.Info("joined Wi-Fi", "ssid", p.SSID)
		} else {
			s.Log.Warn("couldn't join Wi-Fi", "ssid", p.SSID, "reason", res.Reason)
		}
		s.joining, s.last = "", out
	}
	s.mu.Unlock()

	st, saved, err := s.Ops.WiFiStatus(ctx)
	if err != nil {
		s.Log.Warn("Wi-Fi status", "err", err)
		return
	}
	s.mu.Lock()
	now := s.Now()
	s.status, s.saved = st, saved
	if st.Connected() {
		s.offlineSince = time.Time{}
	} else if s.offlineSince.IsZero() {
		s.offlineSince = now
	}
	if st.SetupNetwork && s.setupSince.IsZero() {
		s.setupSince = now
	}
	complete := s.SetupComplete()
	want := false
	if st.WiFi != "" && st.Client == "" {
		if !complete {
			want = now.Sub(s.started) >= s.Grace
		} else {
			want = !s.offlineSince.IsZero() && now.Sub(s.offlineSince) >= s.Rescue
		}
	}
	// Offline, with nobody on the setup network for a while: step aside, so NetworkManager can try the networks it
	// knows.
	if want && st.SetupNetwork && st.Stations == 0 && !st.Connected() && now.Sub(s.setupSince) >= s.Retry {
		s.retryUntil = now.Add(s.RetryFor)
		s.Log.Info("the setup network steps aside to look for a known network", "for", s.RetryFor)
	}
	if now.Before(s.retryUntil) {
		want = false
	}
	s.mu.Unlock()

	on := st.SetupNetwork
	if want != st.SetupNetwork {
		if err := s.Ops.SetupNetwork(ctx, want); err != nil {
			s.Log.Warn("the setup network", "on", want, "err", err)
		} else {
			on = want
			s.Log.Info("the setup network", "on", want)
		}
	}
	s.mu.Lock()
	changed := on != s.on
	s.on = on
	s.status.SetupNetwork = on
	if on && changed {
		s.setupSince = now
	}
	if !on {
		s.setupSince = time.Time{}
	}
	s.mu.Unlock()
	if changed && s.OnChange != nil {
		s.OnChange()
	}
}

// Join asks to join c now: the page answers, and the unit leaves its setup network a moment later. With later, it
// only saves c (for a network that isn't in range), at once.
func (s *Supervisor) Join(ctx context.Context, c Choice, later bool) (JoinResult, error) {
	if err := c.Validate(); err != nil {
		return JoinResult{}, err
	}
	if later {
		res, err := s.Ops.JoinWiFi(ctx, c, true)
		if err == nil {
			s.mu.Lock()
			s.saved = c.SSID
			s.mu.Unlock()
		}
		return res, err
	}
	s.mu.Lock()
	s.init()
	s.pending, s.joining, s.last = &c, c.SSID, nil
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return JoinResult{}, nil
}

// SetupNetworkOn reports whether the setup network is up, as last seen.
func (s *Supervisor) SetupNetworkOn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on
}

// State is the Wi-Fi page's view.
func (s *Supervisor) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Status: s.status, Saved: s.saved, SetupNetwork: s.on, Joining: s.joining}
	if s.last != nil {
		l := *s.last
		st.Last = &l
	}
	return st
}
