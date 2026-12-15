// Package cast turns the tablet's screenshots into a live picture.
package cast

import (
	"bytes"
	"context"
	"sync"
	"time"
)

const (
	idleAfter  = 5 * time.Second // keep capturing this long after the last viewer asked
	minBackoff = 250 * time.Millisecond
	maxBackoff = 2 * time.Second
)

// Source returns the current screen as an image.
type Source func(context.Context) ([]byte, error)

// Update is what a viewer should show next.
type Update struct {
	Seq     int    // number of the newest picture
	Picture []byte // nil if there is none newer than the viewer's
	Err     error  // why there is no picture at the moment
	Stopped bool   // casting was turned off
}

// Caster takes pictures while casting is on and somebody is watching.
type Caster struct {
	source Source

	mu       sync.Mutex
	changed  chan struct{} // closed and replaced on every change
	on       bool
	viewers  int
	lastSeen time.Time
	seq      int
	picture  []byte
	err      error
}

// New returns a Caster that is off. Run must be running for it to do anything.
func New(source Source) *Caster {
	return &Caster{source: source, changed: make(chan struct{})}
}

// notify wakes everyone waiting. The caller holds mu.
func (c *Caster) notify() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Start turns casting on.
func (c *Caster) Start() { c.set(true) }

// Stop turns casting off and forgets the last picture.
func (c *Caster) Stop() { c.set(false) }

func (c *Caster) set(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.on == on {
		return
	}
	c.on, c.err, c.picture = on, nil, nil
	c.notify()
}

// Watched reports whether a page is showing the casting, or was a moment ago.
func (c *Caster) Watched() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.on && (c.viewers > 0 || time.Since(c.lastSeen) < idleAfter)
}

// Wait returns when there is a picture other than number after, or something
// else to tell the viewer, or ctx ends.
func (c *Caster) Wait(ctx context.Context, after int) Update {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.viewers++
	c.notify()
	defer func() {
		c.viewers--
		c.lastSeen = time.Now()
	}()
	for {
		switch {
		case !c.on:
			return Update{Seq: c.seq, Stopped: true}
		case c.err != nil:
			return Update{Seq: c.seq, Err: c.err}
		case c.picture != nil && c.seq != after:
			return Update{Seq: c.seq, Picture: c.picture}
		case ctx.Err() != nil:
			return Update{Seq: c.seq}
		}
		c.sleep(ctx)
	}
}

// sleep waits for a change or the end of ctx. The caller holds mu.
func (c *Caster) sleep(ctx context.Context) {
	changed := c.changed
	c.mu.Unlock()
	defer c.mu.Lock()
	select {
	case <-changed:
	case <-ctx.Done():
	}
}

// Run takes pictures until ctx ends.
func (c *Caster) Run(ctx context.Context) {
	backoff := minBackoff
	for c.waitForViewer(ctx) {
		picture, err := c.source(ctx)
		c.mu.Lock()
		switch {
		case !c.on: // turned off in the meantime
		case err != nil:
			// Forget the picture, so that the next one counts as new and replaces
			// the error on the page at once.
			c.err, c.picture = err, nil
			c.notify()
		default:
			c.err = nil
			if !bytes.Equal(picture, c.picture) {
				c.picture = picture
				c.seq++
				c.notify()
			}
		}
		c.mu.Unlock()
		if err == nil {
			backoff = minBackoff
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

// waitForViewer returns true once a picture is wanted, or false when ctx ends.
func (c *Caster) waitForViewer(ctx context.Context) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ctx.Err() == nil {
		if c.on && (c.viewers > 0 || time.Since(c.lastSeen) < idleAfter) {
			return true
		}
		c.sleep(ctx)
	}
	return false
}
