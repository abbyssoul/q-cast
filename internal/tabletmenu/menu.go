// Package tabletmenu puts "Start casting" and "Stop casting" in the menu of each
// document on the tablet, and answers when the user taps them.
//
// The tablet calls each such entry an action: tapping it makes the tablet send a
// plain HTTP request to an address written into the document. Measured on the
// tablet: only plain HTTP to the computer's number works, the request names the
// document by path and nothing else useful, and the tablet shows the message
// stored with the entry when the answer is a success. Any other answer shows
// nothing. No answer within 30 s, or no listener at all, shows the tablet's own
// error 50B003.
//
// Writing a document's entries replaces all of them, so the entries of other
// programs are read and written back unchanged. Ours are the ones whose address
// holds our secret.
package tabletmenu

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

// Refresh is how often the list of documents is checked for new ones and copies,
// which lack the entries. Each check is a login, which ends any other program's
// session with the tablet.
const Refresh = 10 * time.Minute

// saveEvery documents, the progress is stored, in case q-cast is stopped midway.
const saveEvery = 20

// Action is what an entry asks for.
type Action string

const (
	Start Action = "start"
	Stop  Action = "stop"
)

// Tablet is the part of a tablet session that the menu needs.
type Tablet interface {
	Documents(context.Context) ([]tablet.Document, error)
	Attribute(ctx context.Context, id string) (tablet.Attribute, error)
	SetAttribute(ctx context.Context, id string, a tablet.Attribute) error
	Viewing(context.Context) (string, error)
}

// state is kept in a file, readable only by the user: the secret is in it.
type state struct {
	Port   int               `json:"port"`
	Secret string            `json:"secret"`
	Done   map[string]string `json:"done"` // document ID: the address its entries point at
}

// Menu keeps the entries on the tablet and the port they ring.
type Menu struct {
	file   string
	verify func(context.Context, netip.Addr) bool
	act    func(Action)

	mu     sync.Mutex
	st     state
	listed time.Time // when the documents were last all seen to have entries
	bell   *bell     // nil while closed
}

// New loads the state from file. The tablet's request is passed to act only if
// verify confirms that it came from the paired tablet.
func New(file string, verify func(context.Context, netip.Addr) bool, act func(Action)) (*Menu, error) {
	m := &Menu{file: file, verify: verify, act: act, st: state{Done: map[string]string{}}}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m.st); err != nil {
		return m, fmt.Errorf("%s: %w", file, err)
	}
	if m.st.Done == nil {
		m.st.Done = map[string]string{}
	}
	return m, nil
}

// Set opens the port on addr while on is true and addr is known, and closes it
// otherwise. Taps then fail with the tablet's own message.
func (m *Menu) Set(on bool, addr netip.Addr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !on || !addr.IsValid() {
		m.close()
		return
	}
	if m.bell != nil && m.bell.addr == addr {
		return
	}
	m.close()
	if m.st.Secret == "" {
		m.st.Secret = rand.Text()
	}
	b, err := m.listen(addr)
	if err != nil {
		slog.Warn("the tablet's menu can't be answered", "error", err)
		return
	}
	m.bell = b
	if err := m.save(); err != nil {
		slog.Error("saving the tablet menu's state", "error", err)
	}
}

// listen opens the kept port, or another one if it is taken. Entries pointing at
// the old one are then rewritten. The caller holds mu.
func (m *Menu) listen(addr netip.Addr) (*bell, error) {
	if m.st.Port != 0 {
		l, err := net.Listen("tcp", netip.AddrPortFrom(addr, uint16(m.st.Port)).String())
		if err == nil {
			return serve(l, addr, m), nil
		}
		slog.Warn("the port for the tablet's menu is taken, changing it", "error", err)
	}
	l, err := net.Listen("tcp", netip.AddrPortFrom(addr, 0).String())
	if err != nil {
		return nil, err
	}
	m.st.Port = l.Addr().(*net.TCPAddr).Port
	return serve(l, addr, m), nil
}

// close closes the port. The caller holds mu.
func (m *Menu) close() {
	if m.bell != nil {
		m.bell.close()
		m.bell = nil
	}
}

// Close closes the port for good.
func (m *Menu) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.close()
}

// Due reports whether Update has work to do.
func (m *Menu) Due(on bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !on {
		return len(m.st.Done) > 0
	}
	if m.bell == nil {
		return false // nothing to point the entries at
	}
	if time.Since(m.listed) >= Refresh {
		return true
	}
	base := m.base()
	for _, b := range m.st.Done {
		if b != base {
			return true
		}
	}
	return false
}

// Pending reports whether entries are still to be removed.
func (m *Menu) Pending(on bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !on && len(m.st.Done) > 0
}

// base is the address the entries point at, "" while closed. The caller holds mu.
func (m *Menu) base() string {
	if m.bell == nil {
		return ""
	}
	return "http://" + netip.AddrPortFrom(m.bell.addr, uint16(m.st.Port)).String()
}

// Update adds the entries to every document that lacks them, or removes them all
// if on is false. It may take a minute: about 0.1 s per document at home.
func (m *Menu) Update(ctx context.Context, t Tablet, on bool) error {
	start := time.Now()
	update := m.removeAll
	if on {
		update = m.add
	}
	n, err := update(ctx, t)
	if n > 0 && err == nil {
		slog.Info("the tablet's menu is up to date", "documents", n, "took", time.Since(start).Round(time.Second))
	}
	return err
}

// add returns the number of documents written.
func (m *Menu) add(ctx context.Context, t Tablet) (int, error) {
	docs, err := t.Documents(ctx)
	if err != nil {
		return 0, err
	}
	// The open document first: the user may be about to tap. Then the ones read
	// most recently.
	open, err := t.Viewing(ctx)
	if err != nil {
		slog.Debug("no open document", "error", err)
	}
	slices.SortStableFunc(docs, func(a, b tablet.Document) int {
		if (a.ID == open) != (b.ID == open) {
			if a.ID == open {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Reading, a.Reading)
	})

	m.mu.Lock()
	base, secret := m.base(), m.st.Secret
	present := map[string]bool{}
	for _, d := range docs {
		present[d.ID] = true
	}
	for id := range m.st.Done {
		if !present[id] {
			delete(m.st.Done, id) // deleted on the tablet
		}
	}
	var todo []string
	for _, d := range docs {
		if m.st.Done[d.ID] != base {
			todo = append(todo, d.ID)
		}
	}
	m.mu.Unlock()
	if base == "" {
		return 0, errors.New("the port for the tablet's menu isn't open")
	}

	if len(todo) > 0 {
		slog.Info("adding entries to the tablet's menu", "documents", len(todo))
	}
	err = m.each(ctx, todo, func(id string) error {
		return m.rewrite(ctx, t, id, func(a tablet.Attribute) tablet.Attribute {
			return withEntries(withoutOurs(a, secret), base, secret)
		}, base)
	})
	if err == nil {
		m.mu.Lock()
		m.listed = time.Now()
		m.mu.Unlock()
	}
	return len(todo), err
}

// removeAll returns the number of documents written.
func (m *Menu) removeAll(ctx context.Context, t Tablet) (int, error) {
	m.mu.Lock()
	secret := m.st.Secret
	todo := make([]string, 0, len(m.st.Done))
	for id := range m.st.Done {
		todo = append(todo, id)
	}
	m.mu.Unlock()
	if len(todo) > 0 {
		slog.Info("removing entries from the tablet's menu", "documents", len(todo))
	}
	return len(todo), m.each(ctx, todo, func(id string) error {
		return m.rewrite(ctx, t, id, func(a tablet.Attribute) tablet.Attribute { return withoutOurs(a, secret) }, "")
	})
}

// each runs f on every ID, storing the progress now and then.
func (m *Menu) each(ctx context.Context, ids []string, f func(string) error) error {
	var err error
	for i, id := range ids {
		if err = ctx.Err(); err != nil {
			break
		}
		if err = f(id); err != nil {
			break
		}
		if (i+1)%saveEvery == 0 {
			m.saveLocked()
		}
	}
	m.saveLocked()
	return err
}

// rewrite reads a document's entries, changes them and writes them back. done is
// what to remember for it: the address, or "" for none.
func (m *Menu) rewrite(ctx context.Context, t Tablet, id string, change func(tablet.Attribute) tablet.Attribute, done string) error {
	a, err := t.Attribute(ctx, id)
	if err == nil {
		err = t.SetAttribute(ctx, id, change(a))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case tablet.NotFound(err):
		delete(m.st.Done, id) // deleted meanwhile
		return nil
	case err != nil:
		return err
	case done == "":
		delete(m.st.Done, id)
	default:
		m.st.Done[id] = done
	}
	return nil
}

func (m *Menu) saveLocked() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save(); err != nil {
		slog.Error("saving the tablet menu's state", "error", err)
	}
}

// save replaces the file in one step. The caller holds mu.
func (m *Menu) save() error {
	b, err := json.Marshal(m.st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.file), 0o700); err != nil {
		return err
	}
	tmp := m.file + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.file)
}

// path is where an action's request goes.
func path(secret string, a Action) string { return "/q-cast/" + secret + "/" + string(a) }

// withEntries adds ours after the others, with numbers that the others don't use.
// The numbers of entries set the order on the tablet.
func withEntries(a tablet.Attribute, base, secret string) tablet.Attribute {
	next := 0
	for _, list := range [][]map[string]any{a.Entries, a.Performers} {
		for _, e := range list {
			if n, err := strconv.Atoi(fmt.Sprint(e["index"])); err == nil && n >= next {
				next = n + 1
			}
		}
	}
	add := func(caption string, act Action, done string) {
		entry, request, result := strconv.Itoa(next), strconv.Itoa(next), strconv.Itoa(next+1)
		next += 2
		a.Entries = append(a.Entries, map[string]any{
			"index":      entry,
			"by_user":    map[string]any{"caption": caption},
			"performers": []any{request, result},
		})
		a.Performers = append(a.Performers,
			// Each performer does one thing. "restrict" shows that the tablet waits.
			map[string]any{"index": request, "request": map[string]any{"url": base + path(secret, act), "restrict": "true"}},
			map[string]any{"index": result, "result": map[string]any{
				"success_dialog_params": map[string]any{"title": "q-cast", "message": done, "button_caption": "OK"},
			}},
		)
	}
	add("Start casting", Start, "Casting starts on the computer.")
	add("Stop casting", Stop, "Casting stops on the computer.")
	return a
}

// withoutOurs removes our entries and their performers, and leaves the rest as
// they were.
func withoutOurs(a tablet.Attribute, secret string) tablet.Attribute {
	mark := "/q-cast/" + secret + "/"
	ours := map[string]bool{} // performer numbers
	for _, p := range a.Performers {
		if r, ok := p["request"].(map[string]any); ok && strings.Contains(fmt.Sprint(r["url"]), mark) {
			ours[fmt.Sprint(p["index"])] = true
		}
	}
	if len(ours) == 0 {
		return a
	}
	performers := func(e map[string]any) []string {
		list, _ := e["performers"].([]any)
		var s []string
		for _, p := range list {
			s = append(s, fmt.Sprint(p))
		}
		return s
	}
	var out tablet.Attribute
	used := map[string]bool{} // performers that remaining entries need
	var dropped [][]string
	for _, e := range a.Entries {
		ps := performers(e)
		if slices.ContainsFunc(ps, func(p string) bool { return ours[p] }) {
			dropped = append(dropped, ps)
			continue
		}
		out.Entries = append(out.Entries, e)
		for _, p := range ps {
			used[p] = true
		}
	}
	for _, ps := range dropped {
		for _, p := range ps {
			if !used[p] {
				ours[p] = true
			}
		}
	}
	for _, p := range a.Performers {
		if !ours[fmt.Sprint(p["index"])] {
			out.Performers = append(out.Performers, p)
		}
	}
	return out
}
