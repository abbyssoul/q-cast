// Command q-cast is a top-bar app for e-paper tablets.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/abbyssoul/q-cast/internal/app"
	"github.com/abbyssoul/q-cast/internal/desktop"
	"github.com/abbyssoul/q-cast/internal/tablet"
	"github.com/abbyssoul/q-cast/internal/usb"
	"github.com/abbyssoul/q-cast/internal/web"
)

var version = "dev" // set when building a release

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
	if !bus.HasTray() {
		const text = "Your desktop doesn't show top-bar icons. On GNOME, install the extension " +
			"\"AppIndicator and KStatusNotifierItem Support\"."
		slog.Warn(text)
		bus.Tell("q-cast can't show its icon", text)
	}
	settingsPath, err := app.SettingsPath()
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

	tray := desktop.NewTray()
	var pages *web.Server
	a := app.New(app.Deps{
		Find: func() (string, bool) {
			d, err := usb.System.Find()
			return d.ID, err == nil
		},
		Connect: connect,
		Events:  events,
		Show:    tray.Show,
		Plugged: bus.Plugged,
		Removed: bus.Removed,
		OpenPage: func() {
			if err := desktop.OpenBrowser(pages.CastURL()); err != nil {
				slog.Error("opening the browser", "error", err)
				bus.Tell("q-cast can't open your browser", err.Error())
			}
		},
		Save: func(s app.Settings) error { return app.SaveSettings(settingsPath, s) },
	}, settings, app.DefaultTiming)
	if pages, err = web.Listen(a.Caster); err != nil {
		return err
	}
	bus.OnCast(a.StartCasting)

	var wg sync.WaitGroup
	wg.Go(func() { a.Run(ctx) })
	wg.Go(func() {
		if err := pages.Serve(ctx); err != nil {
			slog.Error("serving the casting page", "error", err)
		}
	})
	tray.Run(a, ctx.Done())
	cancel()
	wg.Wait()
	return nil
}

// connect brings up the USB link and logs in.
func connect(ctx context.Context) (app.Session, error) {
	dir, err := tablet.PairingDir()
	if err != nil {
		return nil, err
	}
	pairing, err := tablet.LoadPairing(dir)
	if err != nil {
		return nil, explain(err)
	}
	addr, err := usb.System.Connect(ctx)
	if err != nil {
		return nil, explain(err)
	}
	c, err := tablet.Dial(ctx, addr, pairing)
	if err != nil {
		return nil, explain(err)
	}
	return session{c}, nil
}

type session struct{ *tablet.Client }

func (s session) Screenshot(ctx context.Context) ([]byte, error) {
	b, err := s.Client.Screenshot(ctx)
	if errors.Is(err, tablet.ErrAsleep) {
		return nil, explain(err)
	}
	return b, err
}

// explain adds a next step to the problems that only the user can solve.
func explain(err error) error {
	for _, k := range []struct {
		cause error
		text  string
	}{
		{tablet.ErrNotPaired, "Not paired. Run: quaderno pair --force"},
		{tablet.ErrWrongTablet, "Not the paired tablet. Run: quaderno pair --force"},
		{tablet.ErrAsleep, "The tablet is asleep. Press its power button to wake it."},
		{usb.ErrPermission, "No USB permission. Run: quaderno linux-setup | sh"},
	} {
		if errors.Is(err, k.cause) {
			return &app.UserError{Text: k.text, Err: err}
		}
	}
	return err
}
