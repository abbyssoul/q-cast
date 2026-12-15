package desktop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName    = "io.github.abbyssoul.QCast"
	trayHost   = "org.kde.StatusNotifierWatcher"
	notifyName = "org.freedesktop.Notifications"
	notifyPath = "/org/freedesktop/Notifications"
)

// ErrRunning means another copy of the app is running for this user.
var ErrRunning = errors.New("q-cast is already running: look for its icon in the top bar")

// Bus is the connection to the user's desktop session.
type Bus struct {
	conn *dbus.Conn

	mu      sync.Mutex
	current uint32            // notification on screen, 0 if none
	action  string            // what a click on it does
	actions map[string]func() // what the buttons do
	saved   string            // path of the file a "folder" button shows
}

// Connect joins the desktop session. Only one copy of the app can do so.
func Connect() (*Bus, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("no desktop session found: %w", err)
	}
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
		err = ErrRunning
	}
	if err == nil {
		err = conn.AddMatchSignal(dbus.WithMatchInterface(notifyName), dbus.WithMatchObjectPath(notifyPath))
	}
	b := &Bus{conn: conn}
	if errors.Is(err, ErrRunning) {
		// Opened from the app list there is no terminal to say so.
		b.Tell("q-cast is already running", "Look for its icon in the top bar.")
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return b, nil
}

// Close leaves the session.
func (b *Bus) Close() { b.conn.Close() }

// WaitTray reports whether the desktop can show top-bar icons, or can do so
// within the given time. GNOME can't while it starts or the screen is locked. The
// icon appears by itself once it can.
func (b *Bus) WaitTray(ctx context.Context, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for !b.hasTray() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return true
}

func (b *Bus) hasTray() bool {
	var has bool
	err := b.conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, trayHost).Store(&has)
	return err == nil && has
}

// OnClick sets what the buttons on notifications do, and starts listening.
func (b *Bus) OnClick(cast, pair func()) {
	b.mu.Lock()
	b.actions = map[string]func(){"cast": cast, "pair": pair}
	b.mu.Unlock()
	signals := make(chan *dbus.Signal, 16)
	b.conn.Signal(signals)
	go func() {
		for s := range signals {
			b.handle(s)
		}
	}()
}

func (b *Bus) handle(s *dbus.Signal) {
	if len(s.Body) < 2 {
		return
	}
	clicked := s.Name == notifyName+".ActionInvoked"
	if !clicked && s.Name != notifyName+".NotificationClosed" {
		return // such as ActivationToken, which comes before a click
	}
	id, _ := s.Body[0].(uint32)
	b.mu.Lock()
	ours := id != 0 && id == b.current
	if ours {
		b.current = 0
	}
	f := b.actions[b.action]
	if b.action == "folder" {
		saved := b.saved
		f = func() { b.showFile(saved) }
	}
	b.mu.Unlock()
	if ours && clicked && f != nil {
		f()
	}
}

// Plugged tells the user that a tablet was plugged in.
func (b *Bus) Plugged(paired bool) {
	if !paired {
		b.notify("Tablet plugged in", "Pair it with this computer to use it.", "pair", "Pair")
		return
	}
	b.notify("Tablet plugged in", "", "cast", "Start casting")
}

// Refused tells the user that the tablet doesn't accept the pairing.
func (b *Bus) Refused() {
	b.notify("The tablet isn't paired", "Pair it with this computer to use it.", "pair", "Pair")
}

// Saved says that a document was saved, with a button that shows it in the
// file manager.
func (b *Bus) Saved(path string) {
	b.mu.Lock()
	b.saved = path
	b.mu.Unlock()
	b.notify("Saved from the tablet", filepath.Base(path), "folder", "Show in folder")
}

// showFile opens the file manager at a file, or at least its folder.
func (b *Bus) showFile(path string) {
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	err := b.conn.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").Call(
		"org.freedesktop.FileManager1.ShowItems", 0, []string{uri}, "").Err
	if err == nil {
		return
	}
	dir := (&url.URL{Scheme: "file", Path: filepath.Dir(path)}).String()
	if err := OpenBrowser(dir); err != nil {
		slog.Error("opening the folder", "error", err)
	}
}

// Tell shows a plain message.
func (b *Bus) Tell(title, text string) { b.notify(title, text, "", "") }

// notify shows a message with one button, or none if action is empty. A click next
// to the button does the same as the button.
func (b *Bus) notify(title, text, action, label string) {
	// Without a "default" action GNOME would start the app again.
	actions := []string{"default", label}
	if action != "" {
		actions = append(actions, action, label)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// The app waits for this, so don't let a stuck desktop hold it up.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var id uint32
	err := b.conn.Object(notifyName, notifyPath).CallWithContext(ctx, notifyName+".Notify", 0,
		"q-cast", b.current, "input-tablet", title, text, actions,
		map[string]dbus.Variant{}, int32(-1)).Store(&id)
	if err != nil {
		slog.Warn("showing a notification", "error", err)
		return
	}
	b.current, b.action = id, action
}

// Removed takes the notification away: its button has nothing to act on.
func (b *Bus) Removed() {
	b.mu.Lock()
	id := b.current
	b.current = 0
	b.mu.Unlock()
	if id != 0 {
		b.conn.Object(notifyName, notifyPath).Go(notifyName+".CloseNotification", dbus.FlagNoReplyExpected, nil, id)
	}
}

// OpenBrowser opens a page in the user's browser.
func OpenBrowser(url string) error {
	cmd := exec.Command("xdg-open", url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
