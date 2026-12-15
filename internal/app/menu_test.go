package app

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/abbyssoul/q-cast/internal/tablet"
	"github.com/abbyssoul/q-cast/internal/tabletmenu"
)

// noDocuments is a tablet without documents for the casting menu, for the fake
// sessions. Its files are in mem, if set.
type noDocuments struct{ mem *memTablet }

func (noDocuments) Documents(context.Context) ([]tablet.Document, error) { return nil, nil }
func (noDocuments) Attribute(context.Context, string) (tablet.Attribute, error) {
	return tablet.Attribute{}, nil
}
func (noDocuments) SetAttribute(context.Context, string, tablet.Attribute) error { return nil }
func (noDocuments) Viewing(context.Context) (string, error)                      { return "", nil }

func (n noDocuments) Entries(ctx context.Context) ([]tablet.Entry, error) {
	if n.mem == nil {
		return nil, nil
	}
	return n.mem.Entries(ctx)
}
func (n noDocuments) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	if n.mem == nil {
		return 0, errors.New("no such document")
	}
	return n.mem.Download(ctx, id, w)
}
func (n noDocuments) CreateDocument(ctx context.Context, folder, name string) (string, error) {
	if n.mem == nil {
		return "", errors.New("can't")
	}
	return n.mem.CreateDocument(ctx, folder, name)
}
func (n noDocuments) Upload(ctx context.Context, id string, r io.ReaderAt, size int64, progress func(int64)) error {
	if n.mem == nil {
		return errors.New("can't")
	}
	return n.mem.Upload(ctx, id, r, size, progress)
}
func (n noDocuments) DiscardUpload(ctx context.Context, id string) error {
	if n.mem == nil {
		return nil
	}
	return n.mem.DiscardUpload(ctx, id)
}

// fakeMenu has entries on the tablet or not. Updating takes 3 seconds and needs
// the session to work.
type fakeMenu struct {
	mu      sync.Mutex
	on      bool // the port is open
	addr    netip.Addr
	added   bool // the tablet has the entries
	stale   bool // they need a refresh
	updates int
	fail    error
}

func (m *fakeMenu) Set(on bool, addr netip.Addr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.on, m.addr = on && addr.IsValid(), addr
}

func (m *fakeMenu) Due(on bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !on {
		return m.added
	}
	return m.on && (!m.added || m.stale)
}

func (m *fakeMenu) Pending(on bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !on && m.added
}

func (m *fakeMenu) Update(ctx context.Context, t tabletmenu.Tablet, on bool) error {
	m.mu.Lock()
	m.updates++
	fail := m.fail
	m.mu.Unlock()
	time.Sleep(3 * time.Second)
	if fail != nil {
		return fail
	}
	if b, ok := t.(interface {
		Battery(context.Context) (int, error)
	}); ok {
		if _, err := b.Battery(ctx); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.added, m.stale = on, false
	return nil
}

func (m *fakeMenu) get() (updates int, added, open bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updates, m.added, m.on
}

func TestMenuOverWiFi(t *testing.T) {
	f := &fakeWiFi{here: true}
	m := &fakeMenu{}
	s := DefaultSettings
	s.TabletMenu = true
	runMenu(t, s, f, m, func(w *world, a *App) {
		time.Sleep(time.Minute)
		updates, added, open := m.get()
		if updates != 1 || !added || !open {
			t.Fatalf("updates %d, added %v, port open %v", updates, added, open)
		}
		// Connected only for that, and left again.
		expect(t, w, Available, "Tablet on Wi-Fi")
		if _, connects := f.count(); connects != 1 {
			t.Errorf("connected %d times", connects)
		}

		// A refresh is due: connects once more.
		m.mu.Lock()
		m.stale = true
		m.mu.Unlock()
		time.Sleep(time.Minute)
		if updates, _, _ := m.get(); updates != 2 {
			t.Errorf("updates %d after the refresh", updates)
		}
		expect(t, w, Available, "Tablet on Wi-Fi")

		// Turned off: the port closes and the entries go.
		a.Change(func(s *Settings) { s.TabletMenu = false })
		time.Sleep(time.Minute)
		if _, added, open := m.get(); added || open {
			t.Errorf("after turning off: added %v, port open %v", added, open)
		}
		if w.get().view.Removing {
			t.Error("still shows removing")
		}
	})
}

func TestMenuRemovalWaitsForTheTablet(t *testing.T) {
	f := &fakeWiFi{here: false}
	m := &fakeMenu{added: true}
	runMenu(t, DefaultSettings, f, m, func(w *world, a *App) {
		time.Sleep(time.Minute)
		if !w.get().view.Removing {
			t.Error("doesn't show that entries remain")
		}
		f.set(true)
		time.Sleep(time.Minute)
		if _, added, _ := m.get(); added || w.get().view.Removing {
			t.Error("not removed once the tablet was back")
		}
		expect(t, w, Available, "Tablet on Wi-Fi")
	})
}

func TestMenuFailureIsRetried(t *testing.T) {
	f := &fakeWiFi{here: true}
	m := &fakeMenu{fail: errors.New("connection lost")}
	s := DefaultSettings
	s.TabletMenu = true
	runMenu(t, s, f, m, func(w *world, a *App) {
		time.Sleep(30 * time.Second)
		if updates, _, _ := m.get(); updates != 1 {
			t.Fatalf("%d updates", updates)
		}
		expect(t, w, Available, "Tablet on Wi-Fi") // didn't stay connected
		m.mu.Lock()
		m.fail = nil
		m.mu.Unlock()
		time.Sleep(time.Minute)
		if updates, added, _ := m.get(); updates != 2 || !added {
			t.Errorf("updates %d, added %v", updates, added)
		}
	})
}

func TestMenuWaitsForUSBConnection(t *testing.T) {
	m := &fakeMenu{}
	s := DefaultSettings
	s.TabletMenu, s.AutoConnect = true, false
	runMenu(t, s, nil, m, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(time.Minute)
		if updates, _, _ := m.get(); updates != 0 || w.get().connects != 0 {
			t.Error("connected over USB although the user didn't want that")
		}
		a.StartCasting()
		time.Sleep(10 * time.Second)
		if updates, added, _ := m.get(); updates != 1 || !added {
			t.Errorf("updates %d, added %v while connected", updates, added)
		}
		expect(t, w, Casting, "Casting over USB, battery 92%")
		a.StopCasting()
		time.Sleep(time.Second)
	})
}

func TestStartFromTablet(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Minute)
		a.StartFromTablet()
		time.Sleep(5 * time.Second)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
		if w.get().pages != 1 {
			t.Fatalf("%d pages opened", w.get().pages)
		}
		closePage := page(a)
		time.Sleep(5 * time.Second)
		a.StartFromTablet() // tapped again: the page is showing already
		time.Sleep(time.Second)
		if w.get().pages != 1 {
			t.Errorf("%d pages opened while one was showing", w.get().pages)
		}
		closePage()
		time.Sleep(10 * time.Second)
		a.StartFromTablet() // the page was closed
		time.Sleep(time.Second)
		if w.get().pages != 2 {
			t.Errorf("%d pages opened after the page was closed", w.get().pages)
		}
		a.StopCasting()
		time.Sleep(time.Second)
		expect(t, w, Available, "Tablet on Wi-Fi")
	})
}

func TestStartFromTabletBeforeItWasFound(t *testing.T) {
	f := &fakeWiFi{here: false}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Minute)
		// It woke and asked before the next search: it is looked for at once.
		f.set(true)
		a.StartFromTablet()
		time.Sleep(2 * time.Second)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
		a.StopCasting()
		time.Sleep(time.Second)
	})
}
