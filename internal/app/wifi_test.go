package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

// fakeWiFi behaves as measured: a tablet that leaves the network says nothing,
// and requests to it hang. The program gives up on them after 8 seconds.
type fakeWiFi struct {
	w      *world
	events chan struct{}

	// Guarded by w.mu.
	here     bool
	refuse   error
	finds    int
	connects int
}

type wifiSession struct {
	noDocuments
	*fakeWiFi
	closed chan struct{}
}

func (f *fakeWiFi) set(here bool) { f.w.mu.Lock(); f.here = here; f.w.mu.Unlock() }
func (f *fakeWiFi) announce()     { f.events <- struct{}{} }
func (f *fakeWiFi) count() (finds, connects int) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	return f.finds, f.connects
}

func (f *fakeWiFi) reach(ctx context.Context, closed <-chan struct{}) error {
	time.Sleep(100 * time.Millisecond)
	f.w.mu.Lock()
	here := f.here
	f.w.mu.Unlock()
	if here {
		return nil
	}
	select {
	case <-closed:
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	return errors.New("no answer")
}

func (f *fakeWiFi) Events() <-chan struct{} { return f.events }
func (f *fakeWiFi) Find(ctx context.Context) bool {
	f.w.mu.Lock()
	f.finds++
	f.w.mu.Unlock()
	return f.reach(ctx, nil) == nil
}

func (f *fakeWiFi) Connect(ctx context.Context) (Session, error) {
	f.w.mu.Lock()
	f.connects++
	refuse := f.refuse
	f.w.mu.Unlock()
	if err := f.reach(ctx, nil); err != nil {
		return nil, err
	}
	if refuse != nil {
		return nil, refuse
	}
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	f.w.open++
	return &wifiSession{noDocuments: noDocuments{f.w.mem}, fakeWiFi: f, closed: make(chan struct{})}, nil
}

func (s *wifiSession) Battery(ctx context.Context) (int, error) { return 80, s.reach(ctx, s.closed) }
func (s *wifiSession) Screenshot(ctx context.Context) ([]byte, error) {
	return []byte("picture"), s.reach(ctx, s.closed)
}
func (s *wifiSession) Close() {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	close(s.closed)
	s.w.open--
}

// page is an open casting page: it keeps asking for pictures until it is closed.
func page(a *App) (closePage func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			once, stop := context.WithTimeout(ctx, time.Second)
			a.Caster.Wait(once, -1)
			stop()
			time.Sleep(time.Second)
		}
	}()
	return func() { cancel(); <-done }
}

func TestWiFiIsUsedOnlyWhileCasting(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Hour)
		expect(t, w, Available, "Tablet on Wi-Fi")
		finds, connects := f.count()
		if connects != 0 || !w.get().view.CanCast {
			t.Errorf("connected %d times without being asked", connects)
		}
		if finds < 100 || finds > 125 {
			t.Errorf("checked %d times in an hour", finds)
		}
		if w.get().told != 0 {
			t.Error("showed a notification")
		}
		a.StartCasting()
		time.Sleep(time.Second)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
		if w.get().pages != 1 {
			t.Error("the page wasn't opened")
		}
		a.StopCasting()
		time.Sleep(time.Second)
		expect(t, w, Available, "Tablet on Wi-Fi")
		if w.get().open != 0 {
			t.Error("still logged in after casting")
		}
	})
}

func TestWiFiComesAndGoes(t *testing.T) {
	f := &fakeWiFi{}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(10 * time.Second)
		expect(t, w, Absent, "No tablet found")
		if w.get().view.CanCast {
			t.Error("offers casting without a tablet")
		}
		f.set(true)
		time.Sleep(20 * time.Second)
		expect(t, w, Available, "Tablet on Wi-Fi")
		f.set(false)
		time.Sleep(time.Minute)
		expect(t, w, Absent, "No tablet found")
	})
}

func TestWiFiAnnouncementIsCheckedAtOnce(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		before, _ := f.count()
		f.announce()
		time.Sleep(time.Second)
		if after, _ := f.count(); after != before+1 {
			t.Errorf("checked %d times, want once", after-before)
		}
	})
}

func TestWiFiCastingResumesAfterSleep(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		a.StartCasting()
		time.Sleep(time.Second)
		defer page(a)()
		f.set(false)
		time.Sleep(time.Minute)
		expect(t, w, Absent, "No tablet found, casting is paused")
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		u := a.Caster.Wait(ctx, -1)
		cancel()
		if u.Err == nil || u.Err.Error() != notFound {
			t.Errorf("the page says %v", u.Err)
		}
		if !w.get().view.Casting {
			t.Error("casting can't be stopped")
		}
		f.set(true)
		time.Sleep(20 * time.Second)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
	})
}

func TestUnpluggingCarriesOnOverWiFi(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
		before, _ := f.count()
		time.Sleep(time.Hour)
		if after, _ := f.count(); after != before {
			t.Error("looked on Wi-Fi while plugged in")
		}
		a.StartCasting()
		time.Sleep(time.Second)
		w.plug("")
		time.Sleep(4 * time.Second)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
	})
}

func TestPluggingInDoesNotDisturbCasting(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		a.StartCasting()
		time.Sleep(time.Second)
		w.plug("1")
		time.Sleep(time.Minute)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
		w.plug("")
		time.Sleep(time.Minute)
		expect(t, w, Casting, "Casting over Wi-Fi, battery 80%")
		if _, n := f.count(); n != 1 {
			t.Errorf("connected %d times, want once", n)
		}
		w.plug("2")
		time.Sleep(5 * time.Second)
		a.StopCasting()
		time.Sleep(5 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
	})
}

func TestLosingWiFiWhilePluggedInFallsBackToUSB(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		a.StartCasting()
		time.Sleep(time.Second)
		defer page(a)()
		w.plug("1")
		time.Sleep(5 * time.Second)
		f.set(false)
		time.Sleep(20 * time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
	})
}

func TestStoppingWhileConnectingOverWiFi(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		a.StartCasting()
		time.Sleep(50 * time.Millisecond)
		a.StopCasting()
		time.Sleep(5 * time.Second)
		expect(t, w, Available, "Tablet on Wi-Fi")
		if w.get().open != 0 {
			t.Error("logged in although casting was stopped")
		}
	})
}

func TestRefusedOverWiFi(t *testing.T) {
	f := &fakeWiFi{here: true, refuse: &UserError{Text: "Plug it in to pair."}}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		a.StartCasting()
		time.Sleep(time.Hour)
		expect(t, w, Problem, "Plug it in to pair.")
		if _, n := f.count(); n != 1 {
			t.Errorf("tried %d times, want once", n)
		}
		w.plug("1")
		time.Sleep(5 * time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
	})
}

func TestWiFiAnnouncementDuringASearch(t *testing.T) {
	f := &fakeWiFi{}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Second) // a search is under way, and will fail
		f.set(true)
		f.announce()
		time.Sleep(8 * time.Second)
		expect(t, w, Available, "Tablet on Wi-Fi")
	})
}
