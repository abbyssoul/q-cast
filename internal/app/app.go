// Package app decides what happens when the tablet comes and goes and when the
// user asks for something. It knows nothing about the desktop, USB or Avahi.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/abbyssoul/q-cast/internal/cast"
	"github.com/abbyssoul/q-cast/internal/files"
	"github.com/abbyssoul/q-cast/internal/tabletmenu"
)

const (
	lostContact = "Lost contact with the tablet. Connecting again..."
	notFound    = "Can't find the tablet. Wake it and check its Wi-Fi, or plug it in."
)

// State is what the icon shows.
type State int

const (
	Absent    State = iota // no tablet
	Available              // plugged in or on Wi-Fi, not connected
	Connecting
	Connected
	Casting
	Problem // there is a tablet, but something needs the user's attention
)

// link is a way to reach the tablet.
type link int

const (
	overUSB link = iota
	overWiFi
)

func (l link) String() string {
	if l == overWiFi {
		return "Wi-Fi"
	}
	return "USB"
}

// View is everything the desktop needs to show.
type View struct {
	State    State
	Status   string // the state in words
	Casting  bool   // casting is on, even if the tablet is away for the moment
	CanCast  bool
	CanRetry bool // connecting again on request makes sense
	CanPair  bool // pairing is needed or under way
	Settings Settings
	// Removing: the tablet's menu still has entries that are to be removed. That
	// needs a connection.
	Removing bool
	CanFiles bool   // sending and browsing make sense
	Transfer string // what is being copied, if anything
}

// Session is a connection to the tablet. A UserError from it means the connection
// itself is fine.
type Session interface {
	Battery(context.Context) (int, error)
	Screenshot(context.Context) ([]byte, error)
	Close()
	tabletmenu.Tablet
	files.Tablet
}

// Menu keeps "Start casting" in the menu of the documents on the tablet.
// *tabletmenu.Menu provides it.
type Menu interface {
	// Set opens or closes the port that the tablet rings. addr is this computer's
	// address on the tablet's network, if known.
	Set(on bool, addr netip.Addr)
	// Due reports whether Update has work to do.
	Due(on bool) bool
	// Pending reports whether entries remain to be removed.
	Pending(on bool) bool
	// Update adds or removes the entries. It may take a minute.
	Update(ctx context.Context, t tabletmenu.Tablet, on bool) error
}

// UserError is a problem that only the user can solve, so trying again by itself
// is pointless. Its text says what to do.
type UserError struct {
	Text     string
	Err      error
	Unpaired bool // pairing solves it
}

func (e *UserError) Error() string { return e.Text }
func (e *UserError) Unwrap() error { return e.Err }

// Wireless reaches the paired tablet without a cable.
type Wireless interface {
	// Find reports whether the tablet answers. It may take several seconds.
	Find(context.Context) bool
	// Connect opens a session with the tablet that Find found.
	Connect(context.Context) (Session, error)
	// Events says that Find may have a new answer.
	Events() <-chan struct{}
}

// Deps connects the app to the outside.
type Deps struct {
	// Find returns an ID that changes when the tablet is plugged in again or
	// changes mode, and whether there is a tablet at all.
	Find func() (id string, ok bool)
	// Connect opens a session over USB. It may take many seconds.
	Connect func(context.Context) (Session, error)
	// Pair makes the tablet show a PIN, asks for it, and stores the pairing.
	Pair func(ctx context.Context, askPIN func(context.Context) (string, error)) error
	// Paired reports whether there is a pairing. The tablet may still refuse it.
	Paired func() bool
	// Events says that Find may have a new answer. May be nil.
	Events <-chan struct{}
	// WiFi may be nil.
	WiFi Wireless

	Show        func(View)        // called when the view changes
	Plugged     func(paired bool) // tell the user that a tablet was plugged in
	Refused     func()            // tell the user that the tablet has to be paired again
	Removed     func()            // those messages are out of date
	OpenPage    func()            // open the casting page
	OpenPairing func()            // open the pairing page
	Save        func(Settings) error

	// Menu may be nil. Address returns this computer's address on the network
	// where the tablet was last seen, or an invalid one.
	Menu    Menu
	Address func() netip.Addr

	// Files. Any of these may be nil, except Tell and OpenFiles when the files
	// menu is used.
	PickFiles func(context.Context) ([]string, error)                     // nil when cancelled
	SaveAs    func(ctx context.Context, name, dir string) (string, error) // "" when cancelled
	OpenFiles func()                                                      // open the files page
	Saved     func(path string)                                           // a document was saved
	Tell      func(title, text string)
	Pending   *files.Pending // uploads under way
}

// Timing can be shortened in tests.
type Timing struct {
	Poll       time.Duration // look for the tablet this often even without events
	Grace      time.Duration // how long the tablet may vanish while changing mode
	Battery    time.Duration // read the battery level, which also checks the link
	RetryFirst time.Duration
	RetryMax   time.Duration
	PIN        time.Duration // how long to wait for the PIN
	Search     time.Duration // look for the tablet on Wi-Fi this often
	Check      time.Duration // check that it is still there this often
	Menu       time.Duration // try again this long after updating the menu failed
	Page       time.Duration // keep a Wi-Fi connection this long after a files page asked
}

// DefaultTiming suits a real tablet: changing mode takes it about a second.
var DefaultTiming = Timing{
	Poll: 5 * time.Second, Grace: 2500 * time.Millisecond, Battery: time.Minute,
	RetryFirst: 2 * time.Second, RetryMax: 30 * time.Second,
	PIN: 2 * time.Minute, // the tablet closes the PIN after 115 to 130 s
	// Searching costs a sleeping tablet nothing. A check is one short connection.
	Search: 10 * time.Second, Check: 30 * time.Second,
	Menu: time.Minute,
	// The files page asks every 2 s while open.
	Page: 30 * time.Second,
}

// App holds the state. All fields below "owned by Run" are touched only by the
// goroutine running Run. Everything else reaches them through do.
type App struct {
	deps   Deps
	timing Timing
	Caster *cast.Caster
	page   pairPage
	work   sync.WaitGroup // what Run waits for at the end
	do     chan func()
	done   chan struct{}

	// Owned by Run.
	ctx       context.Context
	settings  Settings
	plugged   bool
	id        string // last ID seen
	goneSince time.Time
	nearby    bool               // the tablet answers on Wi-Fi, as far as we know
	looking   bool               // finding that out
	wifiAt    time.Time          // when to find out again
	lookAgain bool               // what we are finding out may be out of date
	link      link               // of the session, or of the one being opened
	cancel    context.CancelFunc // set while connecting
	failure   error
	failures  int
	retryAt   time.Time
	casting   bool
	battery   int // -1 while unknown
	batteryAt time.Time
	offerPair bool                    // say so if the tablet refuses the pairing
	pairing   context.CancelCauseFunc // set while pairing
	pairID    string                  // ID of the tablet that shows a PIN
	shown     *View
	menuStop  context.CancelFunc // set while the tablet's menu is updated
	menuOn    bool               // what that update is doing: adding or removing
	menuAt    time.Time          // when to try updating it again after a failure
	pageSeen  time.Time          // when a files page last asked for something
	picking   bool               // the file picker is open
	queue     []job              // transfers waiting
	running   bool               // a transfer is under way
	batch     batch

	// Shared with the casting goroutine.
	mu         sync.Mutex
	session    Session
	missing    string // why there is no session, for the casting page
	chosen     []Chosen
	sendFolder string
	transfer   Transfer
}

// New returns an App. Nothing happens until Run.
func New(d Deps, s Settings, t Timing) *App {
	a := &App{deps: d, settings: s, timing: t, battery: -1,
		do: make(chan func()), done: make(chan struct{})}
	a.Caster = cast.New(a.picture)
	a.page.changed = make(chan struct{})
	a.page.now = PairStatus{Seq: 1, Step: PairIdle}
	a.sendFolder = s.SendFolder
	return a
}

// post runs f on Run's goroutine, or drops it if the app has ended.
func (a *App) post(f func()) {
	select {
	case a.do <- f:
	case <-a.done:
	}
}

// StartCasting turns casting on and opens the page. If the tablet isn't paired, it
// opens the pairing page instead, which leads on to casting.
func (a *App) StartCasting() {
	a.post(func() {
		if a.pairing != nil || a.needsPairing() {
			if a.pair() {
				a.deps.OpenPairing()
			}
			return
		}
		if a.startCasting() {
			a.deps.OpenPage()
		}
	})
}

// StartFromTablet turns casting on when the user asks on the tablet. A page opens
// unless one is showing the casting already.
func (a *App) StartFromTablet() {
	a.post(func() {
		watched := a.casting && a.Caster.Watched()
		a.casting = true
		a.Caster.Start()
		if a.plugged || a.nearby {
			a.connect()
		} else {
			// The tablet has just asked over the network, so look for it now
			// rather than at the next search.
			a.setMissing("Connecting to the tablet...")
			a.wifiAt, a.lookAgain = time.Time{}, a.looking
		}
		if !watched {
			a.deps.OpenPage()
		}
	})
}

// CastHere turns casting on for a page that is open already.
func (a *App) CastHere() { a.post(func() { a.startCasting() }) }

func (a *App) startCasting() bool {
	if !a.plugged && !a.nearby {
		return false // for instance from an old notification
	}
	a.casting = true
	a.Caster.Start()
	a.connect()
	return true
}

// StopCasting turns casting off.
func (a *App) StopCasting() {
	a.post(func() {
		a.casting = false
		a.Caster.Stop()
		if !a.wanted() {
			a.leaveWiFi()
		}
	})
}

// Retry connects again now.
func (a *App) Retry() { a.post(a.connect) }

// ShowPage opens the casting page again, in case it was closed.
func (a *App) ShowPage() {
	a.post(func() {
		if a.casting {
			a.deps.OpenPage()
		}
	})
}

// Change updates the settings and stores them.
func (a *App) Change(f func(*Settings)) {
	a.post(func() {
		f(&a.settings)
		if err := a.deps.Save(a.settings); err != nil {
			slog.Error("saving the settings", "error", err)
		}
		if a.settings.AutoConnect && a.plugged && a.failure == nil {
			a.connect()
		}
	})
}

// Run does the work until ctx ends.
func (a *App) Run(ctx context.Context) {
	defer close(a.done)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.ctx = ctx
	a.work.Go(func() { a.Caster.Run(ctx) })
	defer a.work.Wait()
	defer a.drop("q-cast is closing.")
	defer cancel()

	var wifi <-chan struct{}
	if a.deps.WiFi != nil {
		wifi = a.deps.WiFi.Events()
	}
	first := true
	timer := time.NewTimer(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.deps.Events:
			a.look(first)
		case <-timer.C:
			a.look(first)
			first = false
		case <-wifi:
			a.wifiAt, a.lookAgain = time.Time{}, a.looking
		case f := <-a.do:
			f()
		}
		a.checkLink()
		a.lookWiFi()
		a.tendMenu()
		a.tendFiles()
		a.release()
		a.show()
		timer.Reset(a.nextLook())
	}
}

// nextLook is sooner than usual while something is about to change.
func (a *App) nextLook() time.Duration {
	next := a.timing.Poll
	if !a.goneSince.IsZero() {
		next = min(next, time.Until(a.goneSince.Add(a.timing.Grace)))
	}
	if !a.retryAt.IsZero() {
		next = min(next, time.Until(a.retryAt))
	}
	if a.searching() {
		next = min(next, time.Until(a.wifiAt))
	}
	if !a.menuAt.IsZero() {
		next = min(next, time.Until(a.menuAt))
	}
	if a.hasSession() {
		next = min(next, time.Until(a.batteryAt.Add(a.timing.Battery)))
	}
	if !a.pageSeen.IsZero() {
		if end := time.Until(a.pageSeen.Add(a.timing.Page)); end > 0 {
			next = min(next, end)
		}
	}
	return max(next, time.Millisecond)
}

// look compares what is on USB with what we knew.
func (a *App) look(first bool) {
	id, ok := a.deps.Find()
	now := time.Now()
	if !ok {
		if !a.plugged {
			return
		}
		// The tablet also vanishes for a moment while it changes mode.
		if a.goneSince.IsZero() {
			a.goneSince = now
		}
		if now.Sub(a.goneSince) >= a.timing.Grace {
			a.unplug()
		}
		return
	}
	a.goneSince = time.Time{}
	if a.pairing != nil && a.pairID != "" && id != a.pairID {
		a.pairing(errPairUnplugged)
	}
	if a.hasSession() && a.link == overUSB && id != a.id {
		a.drop("The tablet was plugged in again. Connecting...")
		a.failure, a.failures = nil, 0
		a.id = id
		a.connect()
	}
	a.id = id
	if !a.plugged {
		slog.Debug("plugged in")
		a.plugged = true
		if !a.hasSession() {
			a.setMissing("Connecting to the tablet...")
			a.failure, a.failures = nil, 0 // any of these were about Wi-Fi
		}
		paired := a.deps.Paired()
		tell := !first && a.settings.Notify
		if tell {
			a.deps.Plugged(paired)
		}
		a.offerPair = tell && paired
		// Without a pairing this doesn't reach the tablet. It only finds out that
		// the pairing is missing.
		if a.settings.AutoConnect || a.casting || !paired {
			a.connect()
		}
		return
	}
	if !a.retryAt.IsZero() && !now.Before(a.retryAt) {
		a.connect()
	}
}

// checkLink reads the battery from time to time, which also finds out whether
// the tablet still answers. Over Wi-Fi nothing else would tell while not casting.
func (a *App) checkLink() {
	if a.hasSession() && time.Since(a.batteryAt) >= a.timing.Battery {
		a.readBattery()
	}
}

func (a *App) unplug() {
	slog.Debug("unplugged")
	a.plugged, a.goneSince = false, time.Time{}
	a.deps.Removed()
	if a.link == overWiFi && (a.cancel != nil || a.hasSession()) {
		return // the cable didn't matter
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	if a.pairing != nil {
		a.pairing(errPairUnplugged)
	}
	a.failure, a.failures, a.retryAt = nil, 0, time.Time{}
	a.drop("The tablet is unplugged. Plug it in to carry on.")
	a.nearby, a.wifiAt = false, time.Time{} // casting may carry on over Wi-Fi
}

// lookWiFi finds out from time to time whether the tablet can be used over Wi-Fi.
// While it is plugged in or connected, that doesn't matter.
func (a *App) lookWiFi() {
	if !a.searching() || time.Now().Before(a.wifiAt) {
		return
	}
	a.looking = true
	go func() {
		ok := a.deps.WiFi.Find(a.ctx)
		a.post(func() { a.looked(ok) })
	}()
}

// searching reports whether there is a reason to look on Wi-Fi.
func (a *App) searching() bool {
	return a.deps.WiFi != nil && !a.looking && !a.plugged && a.pairing == nil && a.cancel == nil && !a.hasSession()
}

func (a *App) looked(ok bool) {
	a.looking = false
	wait := a.timing.Search
	if ok {
		wait = a.timing.Check
	}
	a.wifiAt = time.Now().Add(wait)
	if a.lookAgain && !ok {
		a.wifiAt = time.Time{}
	}
	a.lookAgain = false
	if a.plugged {
		return
	}
	if a.nearby != ok {
		slog.Debug("on Wi-Fi", "found", ok)
	}
	a.nearby = ok
	switch {
	case !ok:
		a.failure = nil
		a.setMissing(notFound)
	case a.wanted() && a.failure == nil:
		a.connect()
	}
}

// release ends a connection over Wi-Fi that has no use any more.
func (a *App) release() {
	if a.link == overWiFi && a.hasSession() && !a.wanted() {
		a.leaveWiFi()
	}
}

// leaveWiFi ends a connection over Wi-Fi. There is one only while it is needed, so
// that the tablet's battery lasts.
func (a *App) leaveWiFi() {
	if a.link != overWiFi {
		return
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.drop("Casting has stopped.")
	if a.plugged && a.settings.AutoConnect {
		a.connect()
	}
}

// tendMenu keeps the entries in the tablet's menu up to date. Over Wi-Fi it
// connects for that, and leaves again when done, unless casting.
func (a *App) tendMenu() {
	if a.deps.Menu == nil {
		return
	}
	on := a.settings.TabletMenu
	var addr netip.Addr
	if on && a.deps.Address != nil {
		addr = a.deps.Address()
	}
	a.deps.Menu.Set(on, addr)
	if a.menuStop != nil {
		if a.menuOn != on {
			a.menuStop() // the user changed their mind; it starts again when it ends
		}
		return
	}
	if !a.menuAt.IsZero() && time.Now().Before(a.menuAt) || !a.deps.Menu.Due(on) {
		return
	}
	a.menuAt = time.Time{}
	a.mu.Lock()
	s := a.session
	a.mu.Unlock()
	if s == nil {
		// Over USB the user decides when to connect. Over Wi-Fi q-cast connects
		// only when there is a reason, and this is one.
		if !a.plugged && a.nearby && a.failure == nil {
			a.connect()
		}
		return
	}
	ctx, stop := context.WithCancel(a.ctx)
	a.menuStop, a.menuOn = stop, on
	go func() {
		err := a.deps.Menu.Update(ctx, s, on)
		stopped := ctx.Err() != nil // on purpose, not a failure
		a.post(func() {
			stop()
			a.menuStop = nil
			if err != nil && !stopped {
				slog.Warn("the tablet's menu wasn't updated", "error", err)
				a.menuAt = time.Now().Add(a.timing.Menu)
			}
			a.release()
		})
	}()
}

// connect starts connecting, unless that is done or under way.
func (a *App) connect() {
	if !a.plugged && !a.nearby || a.cancel != nil || a.pairing != nil || a.hasSession() {
		return
	}
	open := a.deps.Connect
	a.link = overUSB
	if !a.plugged {
		open = a.deps.WiFi.Connect
		a.link = overWiFi
	}
	a.retryAt = time.Time{}
	a.setMissing("Connecting to the tablet...")
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel = cancel
	go func() {
		s, err := open(ctx)
		battery := -1
		if err == nil {
			slog.Debug("logged in")
			if battery, err = s.Battery(ctx); err != nil {
				s.Close()
			}
		}
		kept := false // set on Run's goroutine
		a.post(func() {
			if ctx.Err() != nil {
				return // unplugged while connecting
			}
			a.cancel = nil
			cancel()
			if err != nil {
				a.fail(err)
				return
			}
			kept = true
			a.connected(s, battery)
		})
		// Once Run takes another function it has finished the one above, and if it
		// doesn't, Run has ended. Either way kept is settled now.
		a.post(func() {})
		if !kept && err == nil {
			s.Close()
		}
	}()
}

func (a *App) connected(s Session, battery int) {
	if id, ok := a.deps.Find(); ok && a.link == overUSB {
		a.id = id // connecting may have changed the mode, and so the ID
	}
	slog.Debug("connected", "over", a.link)
	a.failure, a.failures = nil, 0
	a.battery, a.batteryAt = battery, time.Now()
	a.mu.Lock()
	a.session = s
	a.mu.Unlock()
	a.tidy(s)
}

// fail records why there is no connection, and when to try again.
func (a *App) fail(err error) {
	a.failure = err
	a.failures++
	slog.Warn("no connection", "over", a.link, "error", err)
	var ue *UserError
	if errors.As(err, &ue) {
		a.setMissing(ue.Text)
		if ue.Unpaired && a.offerPair {
			a.offerPair = false // once per plug-in
			a.deps.Refused()
		}
		return
	}
	if a.link == overWiFi {
		a.failure, a.failures = nil, 0
		a.setMissing(lostContact)
		a.nearby = false
		a.wifiAt = time.Now().Add(a.timing.RetryFirst)
		a.connect() // over USB, if it was plugged in meanwhile
		return
	}
	a.setMissing("The tablet doesn't answer. Wake it, or plug it in again.")
	wait := a.timing.RetryMax
	if a.failures < 10 {
		wait = min(wait, a.timing.RetryFirst<<(a.failures-1))
	}
	a.retryAt = time.Now().Add(wait)
}

func (a *App) hasSession() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.session != nil
}

func (a *App) setMissing(why string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.missing = why
}

// drop closes the session, if any.
func (a *App) drop(why string) {
	a.mu.Lock()
	s := a.session
	a.session, a.missing = nil, why
	a.mu.Unlock()
	a.battery = -1
	if s != nil {
		s.Close()
	}
}

// broken handles a session that stopped working, unless it was replaced already.
func (a *App) broken(s Session, err error) {
	a.mu.Lock()
	current := a.session == s
	a.mu.Unlock()
	if !current {
		return
	}
	a.drop(lostContact)
	a.fail(err)
}

func (a *App) readBattery() {
	a.batteryAt = time.Now()
	a.mu.Lock()
	s := a.session
	a.mu.Unlock()
	go func() {
		level, err := s.Battery(a.ctx)
		a.post(func() {
			if err != nil {
				a.broken(s, err)
				return
			}
			if a.hasSession() {
				a.battery = level
			}
		})
	}()
}

// picture is the Caster's source. It runs on the Caster's goroutine.
func (a *App) picture(ctx context.Context) ([]byte, error) {
	a.mu.Lock()
	s, missing := a.session, a.missing
	a.mu.Unlock()
	if s == nil {
		return nil, errors.New(missing)
	}
	b, err := s.Screenshot(ctx)
	var ue *UserError
	if err == nil || errors.As(err, &ue) {
		return b, err
	}
	if ctx.Err() == nil {
		a.post(func() { a.broken(s, err) })
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session == s {
		return nil, errors.New(lostContact)
	}
	return nil, errors.New(a.missing)
}

func (a *App) show() {
	v := View{Casting: a.casting, Settings: a.settings, CanCast: a.plugged || a.nearby}
	v.CanFiles = v.CanCast
	a.mu.Lock()
	if a.transfer.Busy {
		v.Transfer = "Copying files..."
		if a.batch.sending {
			v.Transfer = "Sending files to the tablet..."
		}
	}
	a.mu.Unlock()
	v.Removing = a.deps.Menu != nil && a.deps.Menu.Pending(a.settings.TabletMenu)
	var ue *UserError
	switch {
	case a.hasSession():
		v.State, v.Status = Connected, "Connected over "+a.link.String()
		if a.casting {
			v.State, v.Status = Casting, "Casting over "+a.link.String()
		}
		if a.battery >= 0 {
			v.Status += fmt.Sprintf(", battery %d%%", a.battery)
		}
	case !a.plugged && !a.nearby && a.cancel == nil:
		v.State, v.Status = Absent, "No tablet found"
		if a.casting {
			v.Status = "No tablet found, casting is paused"
		}
	case a.pairing != nil:
		v.State, v.Status, v.CanPair = Connecting, "Pairing. Type the PIN in your browser.", true
	case a.cancel != nil:
		v.State, v.Status = Connecting, "Connecting to the tablet..."
	case errors.As(a.failure, &ue):
		v.State, v.Status, v.CanRetry = Problem, ue.Text, true
		v.CanPair = ue.Unpaired
	case a.failure != nil:
		v.State, v.Status, v.CanRetry = Problem, "The tablet doesn't answer. Trying again...", true
	case a.plugged:
		v.State, v.Status = Available, "Tablet plugged in"
	default:
		v.State, v.Status = Available, "Tablet on Wi-Fi"
	}
	if a.shown != nil && *a.shown == v {
		return
	}
	a.shown = &v
	a.deps.Show(v)
}
