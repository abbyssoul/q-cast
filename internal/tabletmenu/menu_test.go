package tabletmenu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

// fakeTablet keeps attributes as JSON, as the tablet does, so types come back as
// they would over the network. Writing replaces the whole attribute.
type fakeTablet struct {
	mu      sync.Mutex
	docs    []tablet.Document
	attrs   map[string][]byte
	viewing string
	writes  []string // IDs in the order written
	failAt  int      // fail the write with this number (1-based), 0 for never
}

func newTablet(ids ...string) *fakeTablet {
	f := &fakeTablet{attrs: map[string][]byte{}}
	for i, id := range ids {
		f.docs = append(f.docs, tablet.Document{ID: id, Reading: fmt.Sprintf("2026-12-%02dT10:00:00+1100", 1+i)})
		f.attrs[id] = []byte(`{"action_entry":[],"action_performer":[]}`)
	}
	return f
}

func (f *fakeTablet) Documents(context.Context) ([]tablet.Document, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tablet.Document(nil), f.docs...), nil
}

func (f *fakeTablet) Attribute(_ context.Context, id string) (tablet.Attribute, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.attrs[id]
	if !ok {
		return tablet.Attribute{}, &tablet.StatusError{Status: 404}
	}
	var a tablet.Attribute
	return a, json.Unmarshal(b, &a)
}

func (f *fakeTablet) SetAttribute(_ context.Context, id string, a tablet.Attribute) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.attrs[id]; !ok {
		return &tablet.StatusError{Status: 404}
	}
	f.writes = append(f.writes, id)
	if a.Entries == nil { // as tablet.Client sends it
		a.Entries = []map[string]any{}
	}
	if a.Performers == nil {
		a.Performers = []map[string]any{}
	}
	if len(f.writes) == f.failAt {
		return fmt.Errorf("connection lost")
	}
	b, err := json.Marshal(a)
	f.attrs[id] = b
	return err
}

func (f *fakeTablet) Viewing(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.viewing, nil
}

// captions lists a document's entries, and the addresses of its requests.
func (f *fakeTablet) captions(t *testing.T, id string) (caps, urls []string) {
	t.Helper()
	a, err := f.Attribute(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range a.Entries {
		caps = append(caps, e["by_user"].(map[string]any)["caption"].(string))
	}
	for _, p := range a.Performers {
		if r, ok := p["request"].(map[string]any); ok {
			urls = append(urls, r["url"].(string))
		}
	}
	return caps, urls
}

func (f *fakeTablet) reset() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.writes
	f.writes = nil
	return w
}

// other is an entry that another program added.
const other = `{"action_entry":[{"index":"0","by_user":{"caption":"Other"},"performers":["0","1"]}],
"action_performer":[{"index":"0","request":{"url":"http://192.0.2.1/x"}},{"index":"1","result":{}}]}`

var local = netip.MustParseAddr("127.0.0.1")

func newMenu(t *testing.T, verify func(context.Context, netip.Addr) bool, act func(Action)) *Menu {
	t.Helper()
	m, err := New(filepath.Join(t.TempDir(), "menu.json"), verify, act)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestAddAndRemove(t *testing.T) {
	f := newTablet("a", "b", "c", "d")
	f.attrs["b"] = []byte(other)
	f.viewing = "a"
	m := newMenu(t, nil, nil)
	if m.Due(true) {
		t.Error("due without an open port")
	}
	m.Set(true, local)
	if !m.Due(true) {
		t.Fatal("not due after turning on")
	}
	if err := m.Update(t.Context(), f, true); err != nil {
		t.Fatal(err)
	}
	// The open document first, then the most recently read.
	if w := f.reset(); strings.Join(w, "") != "adcb" {
		t.Errorf("written in the order %v", w)
	}
	caps, urls := f.captions(t, "b")
	if strings.Join(caps, ",") != "Other,Start casting,Stop casting" || len(urls) != 3 ||
		!strings.HasPrefix(urls[1], "http://127.0.0.1:") || !strings.HasSuffix(urls[1], "/start") {
		t.Errorf("entries %v %v", caps, urls)
	}
	if m.Due(true) {
		t.Error("due right after adding")
	}

	// Nothing to do: no writes.
	m.listed = time.Time{}
	if err := m.Update(t.Context(), f, true); err != nil || len(f.reset()) != 0 {
		t.Errorf("second update wrote: %v", err)
	}

	// A new document, a copy without entries, and a deleted one.
	f.mu.Lock()
	f.docs = append(f.docs[1:], tablet.Document{ID: "e"})
	f.attrs["e"] = []byte(`{"action_entry":[],"action_performer":[]}`)
	delete(f.attrs, "a")
	f.mu.Unlock()
	m.listed = time.Time{}
	if !m.Due(true) {
		t.Fatal("not due after the refresh time")
	}
	if err := m.Update(t.Context(), f, true); err != nil {
		t.Fatal(err)
	}
	if w := f.reset(); strings.Join(w, "") != "e" {
		t.Errorf("wrote %v, want only the new document", w)
	}
	if _, ok := m.st.Done["a"]; ok {
		t.Error("a deleted document is still remembered")
	}

	// The computer's address changes: everything points at the new one, with no
	// entries twice.
	m.Set(true, netip.MustParseAddr("127.0.0.2"))
	if !m.Due(true) {
		t.Fatal("not due after the address changed")
	}
	if err := m.Update(t.Context(), f, true); err != nil {
		t.Fatal(err)
	}
	if w := f.reset(); len(w) != 4 {
		t.Errorf("rewrote %v", w)
	}
	caps, urls = f.captions(t, "b")
	if len(caps) != 3 || !strings.HasPrefix(urls[1], "http://127.0.0.2:") {
		t.Errorf("after the address changed: %v %v", caps, urls)
	}

	// Turning off removes ours only, even though the port is closed.
	m.Set(false, local)
	if !m.Due(false) || !m.Pending(false) {
		t.Fatal("removal not due")
	}
	if err := m.Update(t.Context(), f, false); err != nil {
		t.Fatal(err)
	}
	if caps, _ := f.captions(t, "b"); strings.Join(caps, ",") != "Other" {
		t.Errorf("left %v", caps)
	}
	if string(f.attrs["c"]) != `{"action_entry":[],"action_performer":[]}` {
		t.Errorf("left %s", f.attrs["c"])
	}
	if m.Due(false) || m.Pending(false) {
		t.Error("still due after removing")
	}
}

func TestProgressKept(t *testing.T) {
	f := newTablet("a", "b", "c")
	f.failAt = 2
	file := filepath.Join(t.TempDir(), "menu.json")
	m, err := New(file, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Set(true, local)
	if err := m.Update(t.Context(), f, true); err == nil {
		t.Fatal("no error from a failed write")
	}
	m.Close()
	// Started again: the port and secret are the same, and the done one isn't redone.
	again, err := New(file, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.st.Port != m.st.Port || again.st.Secret != m.st.Secret || len(again.st.Done) != 1 {
		t.Fatalf("state not kept: %+v", again.st)
	}
	f.reset()
	f.failAt = 0
	again.Set(true, local)
	if err := again.Update(t.Context(), f, true); err != nil {
		t.Fatal(err)
	}
	if w := f.reset(); len(w) != 2 {
		t.Errorf("wrote %v, want the two that were missing", w)
	}
}

func TestPortTaken(t *testing.T) {
	m := newMenu(t, nil, nil)
	m.Set(true, local)
	port := m.st.Port
	m.Close()
	taken := newMenu(t, nil, nil)
	taken.st.Port = port
	taken.Set(true, local) // takes the port
	m.Set(true, local)
	if m.bell == nil || m.st.Port == port {
		t.Errorf("no other port: %d", m.st.Port)
	}
}

func TestBell(t *testing.T) {
	var mu sync.Mutex
	var acts []Action
	paired := true
	m := newMenu(t, func(_ context.Context, from netip.Addr) bool {
		mu.Lock()
		defer mu.Unlock()
		return paired && from == local
	}, func(a Action) {
		mu.Lock()
		defer mu.Unlock()
		acts = append(acts, a)
	})
	m.Set(true, local)
	base := m.base()
	ring := func(method, path string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(`{"entry":{}}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	good := path(m.st.Secret, Start)
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"POST", path("wrong", Start), 404},
		{"POST", "/q-cast/" + m.st.Secret + "/delete", 404},
		{"GET", good, 404},
		{"POST", "/", 404},
		{"POST", good, 200},
		{"POST", good, 200}, // a second tap at once does nothing more
		{"POST", path(m.st.Secret, Stop), 200},
	} {
		if s := ring(c.method, c.path); s != c.status {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, s, c.status)
		}
	}
	mu.Lock()
	paired = false
	mu.Unlock()
	if s := ring("POST", path(m.st.Secret, Stop)); s != 403 {
		t.Errorf("not from the tablet: %d", s)
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(acts) != "[start stop]" {
		t.Errorf("actions %v", acts)
	}

	// Closed: the tablet can't connect, and shows its own message.
	m.Set(false, local)
	if _, err := http.Post(base+good, "application/json", nil); err == nil {
		t.Error("the port is still open")
	}
}
