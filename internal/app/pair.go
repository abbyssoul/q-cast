package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// PairStep is how far pairing has got.
type PairStep string

const (
	PairIdle     PairStep = "idle"
	PairStarting PairStep = "starting" // the tablet is about to show a PIN
	PairPIN      PairStep = "pin"      // waiting for the user to type it
	PairChecking PairStep = "checking"
	PairDone     PairStep = "done"
	PairFailed   PairStep = "failed"
)

// PairStatus is what the pairing page shows.
type PairStatus struct {
	Seq  int      `json:"seq"` // changes with every status
	Step PairStep `json:"step"`
	Text string   `json:"text"` // why it failed, and what to do
}

var (
	errPairUnplugged = &UserError{Text: "The tablet was unplugged. Plug it in and try again."}
	errPairLate      = &UserError{Text: "The PIN is no longer valid. Try again with a new one."}
)

// pairPage passes the status to the page and the PIN back.
type pairPage struct {
	mu      sync.Mutex
	changed chan struct{} // closed and replaced on every change
	now     PairStatus
	pin     chan string
}

func (p *pairPage) set(step PairStep, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setLocked(step, text)
}

func (p *pairPage) setLocked(step PairStep, text string) {
	p.now = PairStatus{Seq: p.now.Seq + 1, Step: step, Text: text}
	close(p.changed)
	p.changed = make(chan struct{})
}

// WaitPairing returns the status once it isn't number after, or when ctx ends.
func (a *App) WaitPairing(ctx context.Context, after int) PairStatus {
	p := &a.page
	for {
		p.mu.Lock()
		now, changed := p.now, p.changed
		p.mu.Unlock()
		if now.Seq != after {
			return now
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return now
		}
	}
}

// EnterPIN passes on what the user typed. It is ignored unless a PIN is wanted.
func (a *App) EnterPIN(pin string) {
	p := &a.page
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now.Step != PairPIN {
		return
	}
	p.pin <- pin // has room: there is one PIN for each time one is wanted
	p.setLocked(PairChecking, "")
}

// askPIN waits for the user to type the PIN that the tablet shows.
func (a *App) askPIN(ctx context.Context) (string, error) {
	// Connecting may have changed the USB mode, which is over by now. From here
	// on a new ID means that the tablet was plugged in again and forgot the PIN.
	select {
	case a.do <- func() { a.pairID, _ = a.deps.Find() }:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	p := &a.page
	p.set(PairPIN, "")
	ctx, cancel := context.WithTimeoutCause(ctx, a.timing.PIN, errPairLate)
	defer cancel()
	select {
	case pin := <-p.pin:
		return pin, nil
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

// Pair opens the pairing page and starts pairing, unless that is under way.
func (a *App) Pair() {
	a.post(func() {
		if a.pair() {
			a.deps.OpenPairing()
		}
	})
}

// PairAgain makes the tablet show a new PIN. The page is open already.
func (a *App) PairAgain() { a.post(func() { a.pair() }) }

// pair reports whether pairing is under way.
func (a *App) pair() bool {
	if a.pairing != nil {
		return true
	}
	if !a.plugged || a.hasSession() {
		return false // for instance from an old notification
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.retryAt = time.Time{}
	a.page.mu.Lock()
	a.page.pin = make(chan string, 1)
	a.page.setLocked(PairStarting, "")
	a.page.mu.Unlock()
	a.setMissing("Pair the tablet first.")
	ctx, cancel := context.WithCancelCause(a.ctx)
	a.pairing, a.pairID = cancel, ""
	a.work.Go(func() {
		err := a.deps.Pair(ctx, a.askPIN)
		if err != nil && ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		cancel(nil)
		// Not part of a.work: Run doesn't take functions while it waits for that.
		go a.post(func() { a.paired(err) })
	})
	return true
}

func (a *App) paired(err error) {
	a.pairing = nil
	if err == nil {
		slog.Debug("paired")
		a.failure, a.failures = nil, 0
		a.page.set(PairDone, "")
		a.connect()
		return
	}
	slog.Warn("not paired", "error", err)
	text := "The tablet doesn't answer. Wake it, check the cable and try again."
	var ue *UserError
	if errors.As(err, &ue) {
		text = ue.Text
	}
	a.page.set(PairFailed, text)
	if a.needsPairing() {
		a.setMissing(a.failure.Error())
	} else {
		a.connect() // pairing took the place of connecting
	}
}

// needsPairing reports whether the last attempt to connect failed for want of a pairing.
func (a *App) needsPairing() bool {
	var ue *UserError
	return errors.As(a.failure, &ue) && ue.Unpaired
}
