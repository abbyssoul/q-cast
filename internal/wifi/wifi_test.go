package wifi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

// device answers with a certificate of its own, and counts the connections.
func device(t *testing.T) (addr string, p *tablet.Pairing, calls *atomic.Int32) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	calls = new(atomic.Int32)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			calls.Add(1)
			go func() { _ = c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	return l.Addr().String(), &tablet.Pairing{Cert: der}, calls
}

func testFinder(t *testing.T) *Finder {
	f := newFinder(filepath.Join(t.TempDir(), "q-cast", "address"))
	f.local = func(string) bool { return true }
	return f
}

func signal(kind, name string) *dbus.Signal {
	return &dbus.Signal{Name: avahiBrowser + "." + kind,
		Body: []any{int32(2), int32(0), name, service, "local", uint32(0)}}
}

func TestFind(t *testing.T) {
	ours, pairing, _ := device(t)
	other, _, otherCalls := device(t)
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone.Close() // nothing answers there any more
	addrs := map[string]string{"ours": ours, "other": other, "gone": gone.Addr().String()}

	f := testFinder(t)
	var resolved atomic.Int32
	f.resolve = func(_ context.Context, i item) (string, error) {
		resolved.Add(1)
		if a := addrs[i.name]; a != "" {
			return a, nil
		}
		return "", errors.New("no answer")
	}
	find := func(want string) {
		t.Helper()
		if got, ok := f.Find(t.Context(), []*tablet.Pairing{pairing}); got != want || ok != (want != "") {
			t.Errorf("got %q, %v, want %q", got, ok, want)
		}
	}

	find("") // nothing announced
	f.handle(signal("ItemNew", "other"))
	f.handle(signal("ItemNew", "gone"))
	f.handle(signal("ItemNew", "silent"))
	find("")
	find("")
	if n := otherCalls.Load(); n != 1 {
		t.Errorf("someone else's tablet was contacted %d times, want once", n)
	}
	f.handle(signal("ItemNew", "ours"))
	find(ours)
	before := resolved.Load()
	find(ours)
	if resolved.Load() != before {
		t.Error("asked for the address although the known one works")
	}
	if a, ok := f.Find(t.Context(), nil); ok {
		t.Errorf("found %q without a pairing", a)
	}

	// The tablet gets another address, which the announcement doesn't say.
	moved, movedPairing, _ := device(t)
	addrs["ours"], pairing = moved, movedPairing
	find(moved)

	// Back on the network, but the lookup gets no answer.
	f.handle(signal("ItemRemove", "ours"))
	delete(addrs, "ours")
	f.handle(signal("ItemNew", "ours"))
	find(moved)

	// Nothing is announced at all, and the app was started again.
	f = newFinder(f.file)
	f.local = func(string) bool { return true }
	find(moved)
	f.local = func(string) bool { return false }
	find("") // on another network
}

func TestRememberedAddress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "address")
	if err := os.WriteFile(file, []byte("not an address\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := newFinder(file); f.last != "" {
		t.Errorf("took %q for an address", f.last)
	}
	if onLocalNetwork("203.0.113.5:8443") || onLocalNetwork("127.0.0.1:8443") || onLocalNetwork("") {
		t.Error("took a foreign address for a local one")
	}
}

func TestLocal(t *testing.T) {
	f := newFinder(filepath.Join(t.TempDir(), "address"))
	if f.Local().IsValid() {
		t.Error("an address without knowing the tablet's")
	}
	f.local = func(string) bool { return true }
	f.last = "127.0.0.1:8443"
	if a := f.Local(); a != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("got %v", a)
	}
	f.last = "[::1]:8443"
	if f.Local().IsValid() {
		t.Error("an IPv6 address, which the tablet's menu wasn't tried with")
	}
	f.last = "127.0.0.1:8443"
	f.local = func(string) bool { return false }
	if f.Local().IsValid() {
		t.Error("an address on a network the computer has left")
	}
}

func TestHandle(t *testing.T) {
	f := testFinder(t)
	f.handle(signal("ItemNew", "a"))
	select {
	case <-f.Events():
	default:
		t.Error("no event")
	}
	owner := func(to string) *dbus.Signal {
		return &dbus.Signal{Name: dbusName + ".NameOwnerChanged", Body: []any{avahi, ":1.1", to}}
	}
	if f.handle(owner("")) || len(f.items) != 0 {
		t.Error("Avahi ended, but its list was kept or it was asked again")
	}
	if !f.handle(owner(":1.2")) {
		t.Error("Avahi started anew, but isn't asked again")
	}
	for _, s := range []*dbus.Signal{
		{Name: avahiBrowser + ".ItemNew", Body: []any{"odd"}},
		{Name: dbusName + ".NameOwnerChanged"},
		{Name: avahiBrowser + ".AllForNow"},
	} {
		if f.handle(s) || len(f.items) != 0 {
			t.Errorf("%s: a malformed signal had an effect", s.Name)
		}
	}
}

// As seen on a real network: one of the lookups gets no answer.
func TestOneStuckLookupDoesNotHoldUpTheOthers(t *testing.T) {
	ours, pairing, calls := device(t)
	f := testFinder(t)
	f.resolve = func(ctx context.Context, i item) (string, error) {
		if i.name == "stuck" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return ours, nil
	}
	for _, name := range []string{"stuck", "a", "b", "c"} {
		f.handle(signal("ItemNew", name))
	}
	start := time.Now()
	if got, _ := f.Find(t.Context(), []*tablet.Pairing{pairing}); got != ours {
		t.Errorf("got %q", got)
	}
	if d := time.Since(start); d > resolveTime/2 {
		t.Errorf("took %v", d)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d connections to one address, want 1", n)
	}
}
