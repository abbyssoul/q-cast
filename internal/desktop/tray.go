// Package desktop is the part the user sees: icon, menu and notifications.
package desktop

import (
	"sync"
	"time"

	"fyne.io/systray"

	"github.com/abbyssoul/q-cast/internal/app"
)

// Actions is what the menu can ask for. *app.App provides it.
type Actions interface {
	StartCasting()
	StopCasting()
	ShowPage()
	Retry()
	Pair()
	SendFiles()
	BrowseFiles()
	Change(func(*app.Settings))
}

// Tray is the top-bar icon with its menu.
type Tray struct {
	mu    sync.Mutex
	view  app.View
	icons map[app.State][]byte
	items *items // nil until the menu exists
}

type items struct {
	status, pair, cast, page, retry, send, browse, auto, notify, menu, quit *systray.MenuItem
}

// NewTray returns a tray that isn't visible yet.
func NewTray() *Tray {
	t := &Tray{icons: map[app.State][]byte{}}
	for s := app.Absent; s <= app.Problem; s++ {
		t.icons[s] = icon(s)
	}
	return t
}

// Show updates the icon and menu.
func (t *Tray) Show(v app.View) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.view = v
	t.draw()
}

// draw applies the view. The caller holds mu.
func (t *Tray) draw() {
	m, v := t.items, t.view
	if m == nil {
		return
	}
	systray.SetIcon(t.icons[v.State])
	systray.SetTooltip("q-cast: " + v.Status)
	status := v.Status
	if v.Transfer != "" {
		status = v.Transfer
	}
	m.status.SetTitle(status)
	visible(m.pair, v.CanPair)
	if v.Casting {
		m.cast.SetTitle("Stop casting")
	} else {
		m.cast.SetTitle("Start casting")
	}
	enable(m.cast, v.Casting || v.CanCast)
	visible(m.page, v.Casting)
	visible(m.retry, v.CanRetry)
	enable(m.send, v.CanFiles)
	enable(m.browse, v.CanFiles)
	check(m.auto, v.Settings.AutoConnect)
	check(m.notify, v.Settings.Notify)
	check(m.menu, v.Settings.TabletMenu)
	if v.Removing {
		m.menu.SetTitle(menuTitle + " (removing...)")
		m.menu.SetTooltip("The entries go once the tablet is on Wi-Fi or connected.")
	} else {
		m.menu.SetTitle(menuTitle)
		m.menu.SetTooltip("Needs Wi-Fi. Adds an entry to the menu of each document on the tablet.")
	}
}

// menuTitle is the setting for the tablet's own menu.
const menuTitle = "Add \"Start casting\" to the tablet"

func enable(i *systray.MenuItem, on bool) {
	if on {
		i.Enable()
	} else {
		i.Disable()
	}
}

func visible(i *systray.MenuItem, on bool) {
	if on {
		i.Show()
	} else {
		i.Hide()
	}
}

func check(i *systray.MenuItem, on bool) {
	if on {
		i.Check()
	} else {
		i.Uncheck()
	}
}

// Run shows the icon until the user quits or stop is closed. It must be called
// from the main goroutine.
func (t *Tray) Run(a Actions, stop <-chan struct{}) {
	systray.Run(func() {
		systray.SetTitle("q-cast")
		m := &items{}
		m.status = systray.AddMenuItem("Looking for a tablet...", "")
		m.status.Disable()
		systray.AddSeparator()
		m.pair = systray.AddMenuItem("Pair the tablet", "")
		m.cast = systray.AddMenuItem("Start casting", "")
		m.page = systray.AddMenuItem("Show the casting page", "")
		m.retry = systray.AddMenuItem("Try again", "")
		systray.AddSeparator()
		m.send = systray.AddMenuItem("Send files...", "Copy PDFs from this computer to the tablet")
		m.browse = systray.AddMenuItem("Browse files", "See the tablet's documents and save them here")
		systray.AddSeparator()
		m.auto = systray.AddMenuItemCheckbox("Connect when plugged in", "", true)
		m.notify = systray.AddMenuItemCheckbox("Show notifications", "", true)
		m.menu = systray.AddMenuItemCheckbox(menuTitle, "", false)
		systray.AddSeparator()
		m.quit = systray.AddMenuItem("Quit", "")
		t.mu.Lock()
		t.items = m
		t.draw()
		t.mu.Unlock()
		go t.handle(m, a, stop)
	}, func() {})
}

// quit removes the icon. Later changes are ignored, since there is nothing left
// to show them on.
func (t *Tray) quit() {
	t.mu.Lock()
	t.items = nil
	t.mu.Unlock()
	systray.Quit()
}

func (t *Tray) handle(m *items, a Actions, stop <-chan struct{}) {
	// The library drops icon changes made while it is still registering with the
	// desktop, so draw once more when that is over.
	redraw := time.After(2 * time.Second)
	for {
		select {
		case <-m.cast.ClickedCh:
			t.mu.Lock()
			casting := t.view.Casting
			t.mu.Unlock()
			if casting {
				a.StopCasting()
			} else {
				a.StartCasting()
			}
		case <-m.pair.ClickedCh:
			a.Pair()
		case <-m.page.ClickedCh:
			a.ShowPage()
		case <-m.retry.ClickedCh:
			a.Retry()
		case <-m.send.ClickedCh:
			a.SendFiles()
		case <-m.browse.ClickedCh:
			a.BrowseFiles()
		case <-m.auto.ClickedCh:
			a.Change(func(s *app.Settings) { s.AutoConnect = !s.AutoConnect })
		case <-m.notify.ClickedCh:
			a.Change(func(s *app.Settings) { s.Notify = !s.Notify })
		case <-m.menu.ClickedCh:
			a.Change(func(s *app.Settings) { s.TabletMenu = !s.TabletMenu })
		case <-redraw:
			t.mu.Lock()
			t.draw()
			t.mu.Unlock()
		case <-m.quit.ClickedCh:
			t.quit()
			return
		case <-stop:
			t.quit()
			return
		}
	}
}
