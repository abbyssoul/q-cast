// Command q-cast is a top-bar app for e-paper tablets.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/abbyssoul/q-cast/internal/app"
	"github.com/abbyssoul/q-cast/internal/desktop"
	"github.com/abbyssoul/q-cast/internal/files"
	"github.com/abbyssoul/q-cast/internal/tablet"
	"github.com/abbyssoul/q-cast/internal/tabletmenu"
	"github.com/abbyssoul/q-cast/internal/usb"
	"github.com/abbyssoul/q-cast/internal/web"
	"github.com/abbyssoul/q-cast/internal/wifi"
)

var version = "dev" // set when building a release

// trayWait leaves a desktop that is still starting the time to make room for icons.
const trayWait = 15 * time.Second

// wifiTimeout is for one request over Wi-Fi. The slowest measured took 1.3 s.
const wifiTimeout = 8 * time.Second

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "log what the app does")
	flag.Parse()
	if *debug {
		slog.SetLogLoggerLevel(slog.LevelDebug)
		log.SetFlags(log.Ltime | log.Lmicroseconds)
	}
	if *showVersion {
		fmt.Println("q-cast", version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "q-cast:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	bus, err := desktop.Connect()
	if err != nil {
		return err
	}
	defer bus.Close()
	go func() {
		if !bus.WaitTray(ctx, trayWait) && ctx.Err() == nil {
			const text = "Your desktop doesn't show top-bar icons. On GNOME, install the extension " +
				"\"AppIndicator and KStatusNotifierItem Support\"."
			slog.Warn(text)
			bus.Tell("q-cast can't show its icon", text)
		}
	}()
	settingsPath, err := app.SettingsPath()
	if err != nil {
		return err
	}
	store, err := tablet.UserStore()
	if err != nil {
		return err
	}
	settings, err := app.LoadSettings(settingsPath)
	if err != nil {
		slog.Warn("using the default settings", "error", err)
	}
	events, err := usb.Watch(ctx)
	if err != nil {
		slog.Warn("no plug-in events, checking every few seconds instead", "error", err)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	var wireless app.Wireless
	var address func() netip.Addr // of this computer, where the tablet can reach it
	if finder, err := wifi.Watch(ctx, filepath.Join(cache, "q-cast", "tablet-address")); err != nil {
		slog.Warn("the tablet can be used over USB only", "error", err)
	} else {
		wireless = &overWiFi{Finder: finder, store: store}
		address = finder.Local
	}

	var a *app.App
	menu, err := tabletmenu.New(filepath.Join(filepath.Dir(settingsPath), "tablet-menu.json"),
		func(ctx context.Context, from netip.Addr) bool { return paired(ctx, store, from) },
		func(act tabletmenu.Action) {
			switch act {
			case tabletmenu.Start:
				a.StartFromTablet()
			case tabletmenu.Stop:
				a.StopCasting()
			}
		})
	if err != nil {
		slog.Warn("the tablet menu's state was lost", "error", err)
	}
	defer menu.Close()

	tray := desktop.NewTray()
	var pages *web.Server
	open := func(url string) {
		if err := desktop.OpenBrowser(url); err != nil {
			slog.Error("opening the browser", "error", err)
			bus.Tell("q-cast can't open your browser", err.Error())
		}
	}
	a = app.New(app.Deps{
		Find: func() (string, bool) {
			d, err := usb.System.Find()
			return d.ID, err == nil
		},
		Connect: func(ctx context.Context) (app.Session, error) { return connect(ctx, store) },
		Pair: func(ctx context.Context, askPIN func(context.Context) (string, error)) error {
			return pair(ctx, store, askPIN)
		},
		Paired:      func() bool { _, err := store.Load(); return err == nil },
		Events:      events,
		WiFi:        wireless,
		Show:        tray.Show,
		Plugged:     bus.Plugged,
		Refused:     bus.Refused,
		Removed:     bus.Removed,
		OpenPage:    func() { open(pages.CastURL()) },
		OpenPairing: func() { open(pages.PairURL()) },
		Save:        func(s app.Settings) error { return app.SaveSettings(settingsPath, s) },
		Menu:        menu,
		Address:     address,
		PickFiles:   bus.PickFiles,
		SaveAs:      bus.SaveAs,
		OpenFiles:   func() { open(pages.FilesURL()) },
		Saved:       bus.Saved,
		Tell:        bus.Tell,
		Pending:     files.NewPending(filepath.Join(cache, "q-cast", "uploads.json")),
	}, settings, app.DefaultTiming)
	if pages, err = web.Listen(a.Caster, a, a); err != nil {
		return err
	}
	bus.OnClick(a.StartCasting, a.Pair)

	var wg sync.WaitGroup
	wg.Go(func() { a.Run(ctx) })
	wg.Go(func() {
		if err := pages.Serve(ctx); err != nil {
			slog.Error("serving the pages", "error", err)
		}
	})
	tray.Run(a, ctx.Done())
	cancel()
	wg.Wait()
	return nil
}

// connect brings up the USB link and logs in.
func connect(ctx context.Context, store tablet.Store) (app.Session, error) {
	pairings, err := store.Load()
	if err != nil {
		return nil, explain(err)
	}
	addr, err := usb.System.Connect(ctx)
	if err != nil {
		return nil, explain(err)
	}
	c, err := login(ctx, addr, pairings)
	if err != nil {
		return nil, explain(err)
	}
	return session{c}, nil
}

// login tries the pairings in turn.
func login(ctx context.Context, addr string, pairings []*tablet.Pairing) (*tablet.Client, error) {
	// The quaderno tool may have paired this tablet after the app did.
	var refused error
	for _, p := range pairings {
		c, err := tablet.Dial(ctx, addr, p)
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, tablet.ErrNotPaired) && !errors.Is(err, tablet.ErrWrongTablet) {
			return nil, err
		}
		if refused == nil {
			refused = err
		}
	}
	return nil, refused
}

// paired reports whether the paired tablet answers at addr. It doesn't log in.
func paired(ctx context.Context, store tablet.Store, addr netip.Addr) bool {
	pairings, err := store.Load()
	if err != nil {
		return false
	}
	for _, p := range pairings {
		if tablet.Check(ctx, netip.AddrPortFrom(addr, 8443).String(), p) == nil {
			return true
		}
	}
	return false
}

// overWiFi finds the tablet on the local network and logs in.
type overWiFi struct {
	*wifi.Finder
	store tablet.Store

	mu   sync.Mutex
	addr string // where the tablet answered last
}

func (w *overWiFi) Find(ctx context.Context) bool {
	pairings, err := w.store.Load()
	if err != nil {
		return false // without a pairing there is nothing to look for
	}
	addr, ok := w.Finder.Find(ctx, pairings)
	if ok {
		w.mu.Lock()
		w.addr = addr
		w.mu.Unlock()
	}
	return ok
}

func (w *overWiFi) Connect(ctx context.Context) (app.Session, error) {
	pairings, err := w.store.Load()
	if err != nil {
		return nil, explain(err)
	}
	w.mu.Lock()
	addr := w.addr
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, wifiTimeout)
	defer cancel()
	c, err := login(ctx, addr, pairings)
	if errors.Is(err, tablet.ErrNotPaired) {
		return nil, &app.UserError{Text: "The tablet doesn't accept this computer any more. Plug it in to pair it again.", Err: err}
	}
	if err != nil {
		return nil, err
	}
	return wifiSession{session{c}}, nil
}

// pair brings up the USB link, pairs, and stores the pairing once it has worked.
func pair(ctx context.Context, store tablet.Store, askPIN func(context.Context) (string, error)) error {
	addr, err := usb.System.Connect(ctx)
	if err != nil {
		return explain(err)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	p, err := tablet.Pair(ctx, net.JoinHostPort(host, tablet.PairingPort), askPIN)
	if err != nil {
		return explain(err)
	}
	c, err := tablet.Dial(ctx, addr, p)
	if err != nil {
		return err
	}
	c.Close()
	if err := store.Save(p); err != nil {
		return &app.UserError{Text: "The pairing can't be saved: " + err.Error(), Err: err}
	}
	return nil
}

type session struct{ *tablet.Client }

func (s session) Screenshot(ctx context.Context) ([]byte, error) {
	b, err := s.Client.Screenshot(ctx)
	if errors.Is(err, tablet.ErrAsleep) {
		return nil, explain(err)
	}
	return b, err
}

// wifiSession gives up sooner: nothing tells that a tablet has left the network.
type wifiSession struct{ session }

func (s wifiSession) Battery(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, wifiTimeout)
	defer cancel()
	return s.session.Battery(ctx)
}

func (s wifiSession) Screenshot(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, wifiTimeout)
	defer cancel()
	return s.session.Screenshot(ctx)
}

// explain adds a next step to the problems that only the user can solve.
func explain(err error) error {
	for _, k := range []struct {
		cause error
		text  string
	}{
		{tablet.ErrNotPaired, "Not paired. Choose \"Pair the tablet\"."},
		{tablet.ErrWrongTablet, "This isn't the paired tablet. Choose \"Pair the tablet\" to use it."},
		{tablet.ErrWrongPIN, "That wasn't the PIN on the tablet. Try again with a new one."},
		{tablet.ErrPINGone, "The tablet has closed the PIN. Try again with a new one."},
		{tablet.ErrAsleep, "The tablet is asleep. Press its power button to wake it."},
		{usb.ErrPermission, "No USB permission. Unplug the tablet and plug it in again. If that doesn't help, reinstall q-cast."},
	} {
		if errors.Is(err, k.cause) {
			unpaired := k.cause == tablet.ErrNotPaired || k.cause == tablet.ErrWrongTablet
			return &app.UserError{Text: k.text, Err: err, Unpaired: unpaired}
		}
	}
	return err
}
