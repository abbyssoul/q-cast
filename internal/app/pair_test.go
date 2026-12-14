package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func expectStep(t *testing.T, a *App, step PairStep, text string) {
	t.Helper()
	if s := a.WaitPairing(t.Context(), 0); s.Step != step || s.Text != text {
		t.Errorf("the page shows %s %q, want %s %q", s.Step, s.Text, step, text)
	}
}

// newTablet is a world where nothing is paired, and the tablet shows 1234.
func newTablet(w *world) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unpaired, w.pin = true, "1234"
}

func TestPairNewTablet(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		newTablet(w)
		w.modeReset = true
		w.plug("1")
		time.Sleep(10 * time.Second)
		expect(t, w, Problem, "Not paired.")
		if g := w.get(); !g.view.CanPair || g.told != 1 || g.offered != 1 {
			t.Errorf("told %d times, offered %d times, want once each", g.told, g.offered)
		}
		w.modeReset = true
		a.Pair()
		time.Sleep(5 * time.Second)
		expectStep(t, a, PairPIN, "")
		expect(t, w, Connecting, "Pairing. Type the PIN in your browser.")

		a.EnterPIN("9999")
		a.EnterPIN("1234") // too late for this attempt
		time.Sleep(time.Second)
		expectStep(t, a, PairFailed, "Wrong PIN.")
		expect(t, w, Problem, "Not paired.")

		w.mu.Lock()
		w.modeReset = false
		w.mu.Unlock()
		a.PairAgain()
		time.Sleep(3 * time.Second)
		a.EnterPIN("1234")
		time.Sleep(3 * time.Second)
		expectStep(t, a, PairDone, "")
		expect(t, w, Connected, "Connected over USB, battery 92%")
		if g := w.get(); g.pairPages != 1 || g.view.CanPair {
			t.Errorf("%d pairing pages opened, want 1; still offered: %v", g.pairPages, g.view.CanPair)
		}
		a.CastHere()
		time.Sleep(time.Second)
		expect(t, w, Casting, "Casting over USB, battery 92%")
		if w.get().pages != 0 {
			t.Error("opened a second page")
		}
	})
}

func TestCastingLeadsToPairing(t *testing.T) {
	run(t, Settings{}, func(w *world, a *App) {
		newTablet(w)
		w.plug("1")
		time.Sleep(3 * time.Second)
		expect(t, w, Problem, "Not paired.") // even without connecting by itself
		a.StartCasting()
		time.Sleep(3 * time.Second)
		a.StartCasting() // shows the page again, and the same PIN stays valid
		time.Sleep(time.Second)
		if g := w.get(); g.pages != 0 || g.pairPages != 2 || g.told != 0 {
			t.Errorf("pages: %d casting, %d pairing; %d notifications", g.pages, g.pairPages, g.told)
		}
		expectStep(t, a, PairPIN, "")
	})
}

func TestRefusedPairingIsOfferedAgain(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.mu.Lock()
		w.refuse, w.pin = errUnpaired, "1234"
		w.mu.Unlock()
		w.plug("1")
		time.Sleep(5 * time.Second)
		a.Retry()
		time.Sleep(5 * time.Second)
		if g := w.get(); g.told != 1 || g.offered != 1 || !g.view.CanPair {
			t.Errorf("told %d times, offered %d times, want once each", g.told, g.offered)
		}
		a.Pair()
		time.Sleep(3 * time.Second)
		a.EnterPIN("1234")
		time.Sleep(5 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
	})
}

func TestPairingIsCutOff(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		newTablet(w)
		w.plug("1")
		time.Sleep(3 * time.Second)

		a.Pair()
		time.Sleep(3 * time.Second)
		w.plug("")
		time.Sleep(10 * time.Second)
		expectStep(t, a, PairFailed, errPairUnplugged.Text)
		expect(t, w, Absent, "No tablet found")
		a.PairAgain() // does nothing without a tablet
		time.Sleep(time.Second)
		expectStep(t, a, PairFailed, errPairUnplugged.Text)

		w.plug("2")
		time.Sleep(3 * time.Second)
		a.Pair()
		time.Sleep(3 * time.Second)
		w.plug("")
		time.Sleep(time.Second)
		w.plug("3") // too quick to count as unplugged
		time.Sleep(5 * time.Second)
		expectStep(t, a, PairFailed, errPairUnplugged.Text)
		expect(t, w, Problem, "Not paired.")

		a.Pair()
		time.Sleep(DefaultTiming.PIN + 5*time.Second)
		expectStep(t, a, PairFailed, errPairLate.Text)

		w.mu.Lock()
		w.broken = true
		w.mu.Unlock()
		a.Pair()
		time.Sleep(3 * time.Second)
		expectStep(t, a, PairFailed, "The tablet doesn't answer. Wake it, check the cable and try again.")
		w.mu.Lock()
		w.broken = false
		w.mu.Unlock()

		a.Pair() // and the app ends while a PIN is wanted
		time.Sleep(3 * time.Second)
		expectStep(t, a, PairPIN, "")
	})
}

func TestPairWhileConnecting(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		w.mu.Lock()
		w.refuse = errors.New("no answer")
		w.pin = "1234"
		w.mu.Unlock()
		w.plug("1")
		time.Sleep(1500 * time.Millisecond) // failed once, about to try again
		a.Pair()
		time.Sleep(time.Minute)
		if n := w.get().connects; n != 1 {
			t.Errorf("connected %d times in the middle of pairing", n-1)
		}
		a.EnterPIN("wrong")
		w.mu.Lock()
		w.refuse = nil
		w.mu.Unlock()
		time.Sleep(5 * time.Second)
		expect(t, w, Connected, "Connected over USB, battery 92%")
		a.Pair() // from an old notification
		time.Sleep(time.Second)
		if w.get().pairPages != 1 {
			t.Error("offered to pair a tablet that is connected")
		}
	})
}

func TestWaitPairing(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if s := a.WaitPairing(ctx, 1); s.Seq != 1 || s.Step != PairIdle || ctx.Err() == nil {
			t.Errorf("got %+v before anything changed", s)
		}
	})
}
