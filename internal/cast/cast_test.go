package cast

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// start runs a Caster whose source takes 300 ms, like the tablet.
func start(t *testing.T, get func() ([]byte, error)) (*Caster, *atomic.Int32) {
	var shots atomic.Int32
	c := New(func(ctx context.Context) ([]byte, error) {
		time.Sleep(300 * time.Millisecond)
		shots.Add(1)
		return get()
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return c, &shots
}

func wait(c *Caster, after int) Update {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.Wait(ctx, after)
}

func TestOnlyWhenWatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, shots := start(t, func() ([]byte, error) { return []byte("a"), nil })
		if !wait(c, 0).Stopped {
			t.Error("casting was on from the start")
		}
		time.Sleep(time.Minute)
		c.Start()
		time.Sleep(time.Minute)
		if n := shots.Load(); n != 0 {
			t.Errorf("%d screenshots with nobody watching", n)
		}
		if u := wait(c, 0); string(u.Picture) != "a" {
			t.Errorf("no picture: %+v", u)
		}
		if !c.Watched() {
			t.Error("not watched just after a page asked")
		}
		time.Sleep(idleAfter + time.Second)
		if c.Watched() {
			t.Error("still watched after the page was closed")
		}
		n := shots.Load()
		time.Sleep(time.Minute)
		if shots.Load() != n {
			t.Error("screenshots went on after the page was closed")
		}
	})
}

func TestOnlyChangesAreSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var screen atomic.Value
		screen.Store("a")
		c, _ := start(t, func() ([]byte, error) { return []byte(screen.Load().(string)), nil })
		c.Start()
		u := wait(c, 0)
		if again := wait(c, u.Seq); again.Picture != nil || again.Err != nil {
			t.Errorf("unchanged picture sent again: %+v", again)
		}
		screen.Store("b")
		if u = wait(c, u.Seq); string(u.Picture) != "b" {
			t.Errorf("change not sent: %+v", u)
		}
	})
}

func TestErrorThenRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var broken atomic.Bool
		c, _ := start(t, func() ([]byte, error) {
			if broken.Load() {
				return nil, errors.New("unplugged")
			}
			return []byte("a"), nil
		})
		c.Start()
		u := wait(c, 0)
		broken.Store(true)
		if e := wait(c, u.Seq); e.Err == nil {
			t.Errorf("error not passed on: %+v", e)
		}
		broken.Store(false)
		time.Sleep(3 * time.Second)
		// Even the same picture must be sent again, to replace the message on the page.
		if u = wait(c, u.Seq); u.Picture == nil {
			t.Errorf("didn't recover: %+v", u)
		}
	})
}

func TestStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := start(t, func() ([]byte, error) { return []byte("a"), nil })
		c.Start()
		u := wait(c, 0)
		time.AfterFunc(time.Second, c.Stop)
		if !wait(c, u.Seq).Stopped {
			t.Error("a waiting page wasn't told")
		}
		time.Sleep(time.Second)
		c.Start()
		if next := wait(c, u.Seq); next.Picture == nil {
			t.Errorf("no picture after starting again: %+v", next)
		}
	})
}
