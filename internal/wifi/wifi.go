// Package wifi finds the paired tablet on the local network.
//
// The tablet announces itself with multicast DNS. Avahi, which runs on most Linux
// desktops, collects the announcements. They are only hints: the tablet doesn't say
// when it leaves the network to sleep, and anyone can announce anything. So
// everything found is checked against the certificate from pairing.
//
// Wi-Fi networks also lose multicast, sometimes for minutes, while the tablet can be
// reached all along. So the address at which it answered last is remembered.
package wifi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

const (
	service   = "_dp_fujitsu._tcp"
	httpsPort = "8443" // the announcement names the pairing port instead

	avahi        = "org.freedesktop.Avahi"
	avahiServer  = avahi + ".Server"
	avahiBrowser = avahi + ".ServiceBrowser"
	dbusName     = "org.freedesktop.DBus"

	retryWait    = time.Minute     // if Avahi refuses; when it starts later, it says so
	resolveTime  = 6 * time.Second // Avahi itself gives up after 5
	checkTime    = 4 * time.Second
	strangerTime = 10 * time.Minute // leave other people's tablets alone for this long
)

// item is an announcement as Avahi lists it, once per network and protocol.
type item struct {
	iface, proto       int32
	name, kind, domain string
}

// Finder keeps track of what is announced.
type Finder struct {
	events  chan struct{}
	resolve func(context.Context, item) (string, error)
	local   func(addr string) bool // the address belongs to a network of this computer
	file    string                 // where the last address is kept

	mu        sync.Mutex
	items     map[item]string      // with the last known address, if any
	last      string               // where the tablet answered last
	strangers map[string]time.Time // addresses of other tablets, and when they were checked
}

func newFinder(file string) *Finder {
	f := &Finder{events: make(chan struct{}, 1), local: onLocalNetwork, file: file,
		items: map[item]string{}, strangers: map[string]time.Time{}}
	if b, err := os.ReadFile(file); err == nil {
		if a, err := netip.ParseAddrPort(strings.TrimSpace(string(b))); err == nil {
			f.last = a.String()
		}
	}
	return f
}

// Watch starts listening for announcements until ctx ends. The tablet's address is
// remembered in file.
func Watch(ctx context.Context, file string) (*Finder, error) {
	conn, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	for _, match := range [][]dbus.MatchOption{
		{dbus.WithMatchInterface(avahiBrowser)},
		{dbus.WithMatchInterface(dbusName), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, avahi)},
	} {
		if err := conn.AddMatchSignal(match...); err != nil {
			conn.Close()
			return nil, err
		}
	}
	// Listen first: Avahi sends what it knows before it answers the call.
	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	f := newFinder(file)
	f.resolve = func(ctx context.Context, i item) (string, error) { return resolve(ctx, conn, i) }
	go func() {
		defer conn.Close()
		retry := time.NewTimer(0)
		for {
			select {
			case <-ctx.Done():
				return
			case <-retry.C:
				if err := browse(ctx, conn); err != nil && ctx.Err() == nil {
					slog.Debug("can't look for the tablet on Wi-Fi yet", "error", err)
					retry.Reset(retryWait)
				}
			case s, ok := <-signals:
				if !ok {
					return
				}
				if f.handle(s) {
					retry.Reset(0)
				}
			}
		}
	}()
	return f, nil
}

func browse(ctx context.Context, conn *dbus.Conn) error {
	const any = int32(-1)
	return conn.Object(avahi, "/").CallWithContext(ctx, avahiServer+".ServiceBrowserNew", 0,
		any, any, service, "local", uint32(0)).Err
}

// handle reports whether Avahi has started anew and has to be asked again.
func (f *Finder) handle(s *dbus.Signal) (restarted bool) {
	switch s.Name {
	case avahiBrowser + ".ItemNew", avahiBrowser + ".ItemRemove":
		var i item
		var flags uint32
		if err := dbus.Store(s.Body, &i.iface, &i.proto, &i.name, &i.kind, &i.domain, &flags); err != nil {
			return false
		}
		f.mu.Lock()
		if s.Name == avahiBrowser+".ItemNew" {
			f.items[i] = ""
			clear(f.strangers) // addresses get reused
		} else {
			delete(f.items, i)
		}
		f.mu.Unlock()
		f.changed()
	case dbusName + ".NameOwnerChanged":
		if len(s.Body) != 3 {
			return false
		}
		f.mu.Lock()
		clear(f.items)
		f.mu.Unlock()
		f.changed()
		owner, _ := s.Body[2].(string)
		return owner != ""
	}
	return false
}

func (f *Finder) changed() {
	select {
	case f.events <- struct{}{}:
	default: // one is already waiting
	}
}

// Events says that Find may have a new answer.
func (f *Finder) Events() <-chan struct{} { return f.events }

// Find returns the address at which the tablet of one of the pairings answers.
func (f *Finder) Find(ctx context.Context, pairings []*tablet.Pairing) (addr string, ok bool) {
	if len(pairings) == 0 {
		return "", false
	}
	ctx, cancel := context.WithCancel(ctx) // once one answers, the rest doesn't matter
	defer cancel()
	f.mu.Lock()
	known := map[string]bool{}
	items := make([]item, 0, len(f.items))
	for i, a := range f.items {
		items = append(items, i)
		if a != "" {
			known[a] = true
		}
	}
	last := f.last
	f.mu.Unlock()
	if last != "" && f.local(last) {
		known[last] = true
	}

	// The tablet usually has the same address as before, also when it or this
	// computer returns to the network. Lookups fail now and then.
	found := make(chan string, len(known)+len(items))
	var wg sync.WaitGroup
	for a := range known {
		wg.Go(func() {
			if f.check(ctx, a, pairings) {
				found <- a
			}
		})
	}
	if addr, ok := first(&wg, found); ok {
		return addr, true
	}

	// Lookups sometimes get no answer, so don't wait for all of them. Several
	// announcements usually lead to the same address.
	found = make(chan string, len(items))
	var rest sync.WaitGroup
	for _, i := range items {
		rest.Go(func() {
			a, err := f.lookUp(ctx, i)
			if err != nil {
				if ctx.Err() == nil {
					slog.Debug("no address for an announcement", "error", err)
				}
				return
			}
			f.mu.Lock()
			tried := known[a]
			known[a] = true
			f.mu.Unlock()
			if !tried && f.check(ctx, a, pairings) {
				found <- a
			}
		})
	}
	return first(&rest, found)
}

// first returns what comes first, or false if everyone ends without a result.
func first(wg *sync.WaitGroup, found chan string) (string, bool) {
	go func() { wg.Wait(); close(found) }()
	a, ok := <-found
	return a, ok
}

// lookUp gets the address of an announcement and remembers it.
func (f *Finder) lookUp(ctx context.Context, i item) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTime)
	defer cancel()
	a, err := f.resolve(ctx, i)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, listed := f.items[i]; listed {
		f.items[i] = a
	}
	return a, nil
}

// check reports whether the right tablet answers at this address.
func (f *Finder) check(ctx context.Context, addr string, pairings []*tablet.Pairing) bool {
	f.mu.Lock()
	seen, stranger := f.strangers[addr]
	f.mu.Unlock()
	if stranger && time.Since(seen) < strangerTime {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	var err error
	for _, p := range pairings {
		if err = tablet.Check(ctx, addr, p); !errors.Is(err, tablet.ErrWrongTablet) {
			break
		}
	}
	if errors.Is(err, tablet.ErrWrongTablet) {
		f.mu.Lock()
		f.strangers[addr] = time.Now()
		f.mu.Unlock()
	}
	if err != nil {
		return false
	}
	f.remember(addr)
	return true
}

func (f *Finder) remember(addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last == addr {
		return
	}
	f.last = addr
	err := os.MkdirAll(filepath.Dir(f.file), 0o700)
	if err == nil {
		err = os.WriteFile(f.file, []byte(addr+"\n"), 0o600)
	}
	if err != nil {
		slog.Warn("the tablet's address can't be saved", "error", err)
	}
}

// Local returns this computer's address on the network where the tablet answered
// last, if the computer is on that network now. The tablet can reach it there.
// Only IPv4 addresses are returned: the tablet's menu was tried only with those.
func (f *Finder) Local() netip.Addr {
	f.mu.Lock()
	last := f.last
	f.mu.Unlock()
	if last == "" || !f.local(last) {
		return netip.Addr{}
	}
	// A UDP socket sends nothing when it connects: it only picks the route.
	c, err := net.Dial("udp", last)
	if err != nil {
		return netip.Addr{}
	}
	defer c.Close()
	a, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil || !a.Addr().Unmap().Is4() {
		return netip.Addr{}
	}
	return a.Addr().Unmap()
}

// onLocalNetwork reports whether the computer is on a network with such addresses.
// On any other network the address means nothing.
func onLocalNetwork(addr string) bool {
	a, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false
	}
	networks, _ := net.InterfaceAddrs()
	for _, n := range networks {
		if p, ok := n.(*net.IPNet); ok && !p.IP.IsLoopback() && p.Contains(a.Addr().WithZone("").AsSlice()) {
			return true
		}
	}
	return false
}

// resolve asks Avahi for the address behind an announcement.
func resolve(ctx context.Context, conn *dbus.Conn, i item) (string, error) {
	var (
		iface, proto, aproto             int32
		name, kind, domain, host, number string
		port                             uint16
		txt                              [][]byte
		flags                            uint32
	)
	err := conn.Object(avahi, "/").CallWithContext(ctx, avahiServer+".ResolveService", 0,
		i.iface, i.proto, i.name, i.kind, i.domain, int32(-1), uint32(0)).
		Store(&iface, &proto, &name, &kind, &domain, &host, &aproto, &number, &port, &txt, &flags)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(number, "fe80:") { // means nothing without its network
		n, err := net.InterfaceByIndex(int(iface))
		if err != nil {
			return "", err
		}
		number += "%" + n.Name
	}
	return net.JoinHostPort(number, httpsPort), nil
}
