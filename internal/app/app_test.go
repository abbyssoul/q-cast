package app

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type fakeSession struct {
	noDocuments
	w      *world
	closed bool
	end    chan struct{}
}

func (s *fakeSession) use() error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.asleep {
		return &UserError{Text: "Asleep."}
	}
	if s.closed || s.w.id == "" || s.w.broken {
		return errors.New("no answer")
	}
	return nil
}

// answer takes 300 ms. Without a tablet, nothing comes back at all: a request
// hangs for 30 seconds, unless the session is closed.
func (s *fakeSession) answer(ctx context.Context) error {
	time.Sleep(300 * time.Millisecond)
	err := s.use()
	var ue *UserError
	if err != nil && !errors.As(err, &ue) {
		select {
		case <-s.end:
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
	return err
}
func (s *fakeSession) Battery(ctx context.Context) (int, error) { return 92, s.answer(ctx) }
func (s *fakeSession) Screenshot(ctx context.Context) ([]byte, error) {
	return []byte("picture"), s.answer(ctx)
}
func (s *fakeSession) Close() {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	s.closed = true
	close(s.end)
	s.w.open--
}

// world plays the USB port, the tablet and the desktop.
type world struct {
	mu        sync.Mutex
	id        string
	broken    bool
	asleep    bool
	refuse    error
	open      int // sessions
	connects  int
	told      int
	removed   int
	pages     int
	view      View
	saved     Settings
	events    chan struct{}
	unpaired  bool   // no pairing is stored
	pin       string // what the tablet shows
	offered   int    // notifications that offer pairing
	pairPages int
	modeReset bool // connecting makes the tablet vanish for a second, as the real one does
	mem       *memTablet
	told2     []string // titles of other messages
	savedAt   []string // paths of saved documents announced
	filePages int
}

var errUnpaired = &UserError{Text: "Not paired.", Unpaired: true}

func (w *world) plug(id string) {
	w.mu.Lock()
	w.id = id
	w.mu.Unlock()
	select {
	case w.events <- struct{}{}:
	default:
	}
}

func (w *world) connect(ctx context.Context) (Session, error) {
	w.mu.Lock()
	w.connects++
	refuse, reset, id := w.refuse, w.modeReset, w.id
	w.mu.Unlock()
	if reset {
		w.plug("")
		time.Sleep(time.Second)
		w.plug(id + "-network")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Second):
	}
	if refuse != nil {
		return nil, refuse
	}
	if w.get().unpaired {
		return nil, errUnpaired
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.open++
	return &fakeSession{noDocuments: noDocuments{w.mem}, w: w, end: make(chan struct{})}, nil
}

// pair plays the tablet, which shows a PIN after a second.
func (w *world) pair(ctx context.Context, askPIN func(context.Context) (string, error)) error {
	w.mu.Lock()
	reset, id := w.modeReset, w.id
	w.mu.Unlock()
	if reset {
		w.plug("")
		time.Sleep(time.Second)
		w.plug(id + "-network")
	}
	time.Sleep(time.Second)
	w.mu.Lock()
	broken := w.broken
	w.mu.Unlock()
	if broken {
		return errors.New("no answer")
	}
	pin, err := askPIN(ctx)
	if err != nil {
		time.Sleep(2 * time.Second) // taking the PIN off the screen
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if pin != w.pin {
		return &UserError{Text: "Wrong PIN."}
	}
	w.unpaired, w.refuse = false, nil
	return nil
}

func (w *world) get() world {
	w.mu.Lock()
	defer w.mu.Unlock()
	return world{connects: w.connects, told: w.told, removed: w.removed, pages: w.pages, view: w.view, saved: w.saved, open: w.open,
		offered: w.offered, pairPages: w.pairPages, unpaired: w.unpaired,
		told2: append([]string(nil), w.told2...), savedAt: append([]string(nil), w.savedAt...), filePages: w.filePages}
}

func run(t *testing.T, s Settings, body func(*world, *App)) { runWith(t, s, nil, body) }

func runWith(t *testing.T, s Settings, wifi *fakeWiFi, body func(*world, *App)) {
	runMenu(t, s, wifi, nil, body)
}

func runMenu(t *testing.T, s Settings, wifi *fakeWiFi, menu *fakeMenu, body func(*world, *App)) {
	runSetup(t, s, wifi, menu, nil, body)
}

// runSetup can change the app's connections before it runs.
func runSetup(t *testing.T, s Settings, wifi *fakeWiFi, menu *fakeMenu, setup func(*world, *Deps), body func(*world, *App)) {
	synctest.Test(t, func(t *testing.T) {
		w := &world{events: make(chan struct{}, 1), mem: newMem()}
		count := func(n *int) func() { return func() { w.mu.Lock(); *n++; w.mu.Unlock() } }
		var wireless Wireless
		if wifi != nil {
			wifi.w, wifi.events = w, make(chan struct{}, 1)
			wireless = wifi
		}
		a := New(Deps{
			WiFi:    wireless,
			Find:    func() (string, bool) { w.mu.Lock(); defer w.mu.Unlock(); return w.id, w.id != "" },
			Connect: w.connect, Events: w.events,
			Show: func(v View) { w.mu.Lock(); w.view = v; w.mu.Unlock() },
			Plugged: func(paired bool) {
				w.mu.Lock()
				defer w.mu.Unlock()
				w.told++
				if !paired {
					w.offered++
				}
			},
			Pair: w.pair, Paired: func() bool { return !w.get().unpaired },
			Refused: count(&w.offered), Removed: count(&w.removed),
			OpenPage: count(&w.pages), OpenPairing: count(&w.pairPages),
			Save: func(s Settings) error { w.mu.Lock(); w.saved = s; w.mu.Unlock(); return nil },
		}, s, DefaultTiming)
		if menu != nil {
			a.deps.Menu, a.deps.Address = menu, func() netip.Addr { return netip.MustParseAddr("192.0.2.7") }
		}
		a.deps.Tell = func(title, _ string) { w.mu.Lock(); w.told2 = append(w.told2, title); w.mu.Unlock() }
		a.deps.Saved = func(path string) { w.mu.Lock(); w.savedAt = append(w.savedAt, path); w.mu.Unlock() }
		a.deps.OpenFiles = count(&w.filePages)
		if setup != nil {
			setup(w, &a.deps)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { a.Run(ctx); close(done) }()
		time.Sleep(time.Second)
		body(w, a)
		cancel()
		<-done
		if n := w.get().open; n != 0 {
			t.Errorf("%d sessions left open", n)
		}
	})
}

func expect(t *testing.T, w *world, s State, status string) {
	t.Helper()
	if v := w.get().view; v.State != s || v.Status != status {
		t.Errorf("got state %d %q, want %d %q", v.State, v.Status, s, status)
	}
}

func TestPlugInAndOut(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.modeReset = true
		expect(t, w, Absent, "No tablet found")
		w.plug("1")
		time.Sleep(10 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
		if g := w.get(); g.told != 1 || g.connects != 1 {
			t.Errorf("told %d times, connected %d times, want once: changing mode isn't plugging in", g.told, g.connects)
		}
		w.plug("")
		time.Sleep(2900 * time.Millisecond)
		expect(t, w, Absent, "No tablet found")
		if w.get().removed != 1 {
			t.Error("the notification wasn't taken away")
		}
		w.plug("2")
		time.Sleep(10 * time.Second)
		if w.get().told != 2 {
			t.Error("the second plug-in wasn't announced")
		}
	})
}

func TestAlreadyPluggedIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &world{events: make(chan struct{}, 1), id: "1"}
		a := New(Deps{Find: func() (string, bool) { return "1", true }, Connect: w.connect,
			Show:    func(v View) { w.mu.Lock(); w.view = v; w.mu.Unlock() },
			Paired:  func() bool { return true },
			Plugged: func(bool) { t.Error("announced a tablet that was there all along") }, Removed: func() {},
		}, DefaultSettings, DefaultTiming)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { a.Run(ctx); close(done) }()
		time.Sleep(5 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
		cancel()
		<-done
	})
}

func TestCastingSurvivesReplug(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		watch := func() (picture bool, err error) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			u := a.Caster.Wait(ctx, -1)
			return u.Picture != nil, u.Err
		}
		w.plug("1")
		time.Sleep(5 * time.Second)
		a.StartCasting()
		time.Sleep(time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
		if ok, err := watch(); !ok {
			t.Errorf("no picture: %v", err)
		}
		w.plug("")
		time.Sleep(3 * time.Second)
		expect(t, w, Absent, "No tablet found, casting is paused")
		for range 3 { // the first answers may say that contact was lost
			_, _ = watch()
			time.Sleep(time.Second)
		}
		if _, err := watch(); err == nil || err.Error() != "The tablet is unplugged. Plug it in to carry on." {
			t.Errorf("the page isn't told why: %v", err)
		}
		time.Sleep(time.Minute)
		w.plug("2")
		time.Sleep(6 * time.Second)
		_, _ = watch()
		time.Sleep(time.Second)
		if ok, err := watch(); !ok {
			t.Errorf("casting didn't resume: %v", err)
		}
		a.StopCasting()
		time.Sleep(time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
		if w.get().pages != 1 {
			t.Errorf("%d pages opened, want 1", w.get().pages)
		}
	})
}

func TestWithoutAutoConnect(t *testing.T) {
	run(t, Settings{}, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(time.Minute)
		expect(t, w, Available, "Tablet plugged in")
		if g := w.get(); g.connects != 0 || g.told != 0 {
			t.Errorf("connected %d times and told %d times, against the settings", g.connects, g.told)
		}
		a.StartCasting()
		time.Sleep(3 * time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
	})
}

func TestProblems(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.refuse = &UserError{Text: "Not paired."}
		w.plug("1")
		time.Sleep(time.Hour)
		expect(t, w, Problem, "Not paired.")
		if g := w.get(); g.connects != 1 || !g.view.CanRetry {
			t.Errorf("%d attempts, want 1 and a way to try again", g.connects)
		}
		w.mu.Lock()
		w.refuse = errors.New("asleep")
		w.mu.Unlock()
		a.Retry()
		time.Sleep(time.Minute)
		expect(t, w, Problem, "The tablet doesn't answer. Trying again...")
		w.mu.Lock()
		w.refuse = nil
		w.mu.Unlock()
		time.Sleep(time.Minute)
		expect(t, w, Connected, "Connected over USB, battery 92%")
	})
}

func TestLostContactIsNoticed(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		w.mu.Lock()
		w.broken = true
		w.mu.Unlock()
		time.Sleep(2 * time.Minute)
		if s := w.get().view.State; s != Problem && s != Connecting {
			t.Errorf("state %d while the tablet doesn't answer", s)
		}
		w.mu.Lock()
		w.broken = false
		w.mu.Unlock()
		time.Sleep(time.Minute)
		expect(t, w, Connected, "Connected over USB, battery 92%")
	})
}

func TestAsleepTabletStaysConnected(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		w.mu.Lock()
		w.asleep = true
		w.mu.Unlock()
		a.StartCasting()
		time.Sleep(time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if u := a.Caster.Wait(ctx, -1); u.Err == nil || u.Err.Error() != "Asleep." {
			t.Errorf("the page isn't told: %+v", u)
		}
		time.Sleep(time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
		if w.get().connects != 1 {
			t.Error("connected again for no reason")
		}
	})
}

func TestUnplugWhileConnecting(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(100 * time.Millisecond)
		w.plug("")
		time.Sleep(5 * time.Second)
		expect(t, w, Absent, "No tablet found")
	})
}

func TestSettingsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q-cast", "settings.json")
	if s, err := LoadSettings(path); err != nil || s != DefaultSettings {
		t.Errorf("no file: %+v, %v", s, err)
	}
	want := Settings{Notify: true}
	if err := SaveSettings(path, want); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadSettings(path); err != nil || s != want {
		t.Errorf("got %+v, %v, want %+v", s, err, want)
	}
}
