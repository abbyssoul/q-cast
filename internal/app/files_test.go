package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abbyssoul/q-cast/internal/files"
	"github.com/abbyssoul/q-cast/internal/tablet"
)

// memTablet holds documents in memory. A transfer takes a second.
type memTablet struct {
	mu        sync.Mutex
	docs      map[string]memDoc
	next      int
	discarded []string
	lists     int
}

type memDoc struct {
	folder, name string
	content      []byte
	done         bool
}

func newMem() *memTablet { return &memTablet{docs: map[string]memDoc{}} }

func (m *memTablet) Entries(context.Context) ([]tablet.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lists++
	list := []tablet.Entry{{ID: "papers", Name: "Papers", Path: "Document/Papers", Parent: "root", Folder: true}}
	for id, d := range m.docs {
		if d.done {
			list = append(list, tablet.Entry{ID: id, Name: d.name, Parent: d.folder, Size: int64(len(d.content))})
		}
	}
	return list, nil
}

func (m *memTablet) Download(_ context.Context, id string, w io.Writer) (int64, error) {
	time.Sleep(time.Second)
	m.mu.Lock()
	d, ok := m.docs[id]
	m.mu.Unlock()
	if !ok || !d.done {
		return 0, errors.New("not found")
	}
	n, err := w.Write(d.content)
	return int64(n), err
}

func (m *memTablet) CreateDocument(_ context.Context, folder, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.docs {
		if d.done && d.folder == folder && strings.EqualFold(d.name, name) {
			return "", tablet.ErrNameTaken
		}
	}
	m.next++
	id := "doc" + string(rune('a'+m.next))
	m.docs[id] = memDoc{folder: folder, name: name}
	return id, nil
}

func (m *memTablet) Upload(_ context.Context, id string, r io.ReaderAt, size int64, progress func(int64)) error {
	time.Sleep(time.Second)
	b := make([]byte, size)
	if _, err := r.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	progress(size)
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.docs[id]
	d.content, d.done = b, true
	m.docs[id] = d
	return nil
}

func (m *memTablet) DiscardUpload(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.docs[id]; ok && d.done {
		return tablet.ErrNotEmpty
	}
	delete(m.docs, id)
	m.discarded = append(m.discarded, id)
	return nil
}

func (m *memTablet) put(id string, d memDoc) { m.mu.Lock(); m.docs[id] = d; m.mu.Unlock() }
func (m *memTablet) get(id string) memDoc    { m.mu.Lock(); defer m.mu.Unlock(); return m.docs[id] }

// names lists the finished documents in a folder.
func (m *memTablet) names(folder string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for _, d := range m.docs {
		if d.done && d.folder == folder {
			names = append(names, d.name)
		}
	}
	slices.Sort(names)
	return names
}

// filesPage plays an open files page, which asks for the status every 2 s.
func filesPage(a *App) (closePage func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			a.Status()
			time.Sleep(2 * time.Second)
		}
	}()
	return func() { cancel(); <-done }
}

func TestFilesPageKeepsWiFi(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Minute)
		if !w.get().view.CanFiles {
			t.Fatal("files can't be used over Wi-Fi")
		}
		a.BrowseFiles()
		closePage := filesPage(a)
		list, err := a.Entries(context.Background())
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %v, %v", list, err)
		}
		if w.get().filePages != 1 {
			t.Error("the page wasn't opened")
		}
		time.Sleep(5 * time.Minute)
		if _, connects := f.count(); connects != 1 || w.get().open != 1 {
			t.Errorf("%d connections, %d open, while the page is open", connects, w.get().open)
		}
		closePage()
		time.Sleep(time.Minute)
		if w.get().open != 0 {
			t.Error("still logged in a minute after the page closed")
		}
	})
}

func TestEntriesWithoutTablet(t *testing.T) {
	run(t, DefaultSettings, func(w *world, a *App) {
		start := time.Now()
		_, err := a.Entries(context.Background())
		if err == nil || time.Since(start) > sessionWait+time.Second {
			t.Errorf("no tablet: %v after %v", err, time.Since(start))
		}
	})
}

func TestSendFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	picked := []string{write("a.pdf", "%PDF-1 a"), write("b.pdf", "%PDF-1 b"), write("c.pdf", "%PDF-1 c"), write("notes.pdf", "text")}
	pending := files.NewPending(filepath.Join(dir, "uploads.json"))
	runSetup(t, DefaultSettings, nil, nil, func(w *world, d *Deps) {
		d.PickFiles = func(context.Context) ([]string, error) { time.Sleep(5 * time.Second); return picked, nil }
		d.Pending = pending
	}, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		w.mem.put("old", memDoc{folder: "papers", name: "B.pdf", content: []byte("mine"), done: true})

		a.SendFiles()
		time.Sleep(6 * time.Second)
		state := a.Chosen()
		if len(state.Files) != 4 || state.Files[3].Problem == "" || state.Files[0].Problem != "" || w.get().filePages != 1 {
			t.Fatalf("chosen: %+v, pages %d", state, w.get().filePages)
		}
		// b.pdf is taken (as B.pdf): skip it. c.pdf: keep both, though not taken.
		a.Send("papers", []bool{false, false, true, false})
		// Halfway through the first upload, which takes a second. At exactly one
		// second it may have ended or not, depending on scheduling.
		time.Sleep(500 * time.Millisecond)
		if s := a.Status(); !s.Busy || !strings.HasPrefix(s.Text, "Sending 1 of 3") {
			t.Errorf("status while sending: %+v", s)
		}
		if v := w.get().view; v.Transfer == "" {
			t.Error("the menu doesn't say that files are being sent")
		}
		time.Sleep(10500 * time.Millisecond)
		if got := w.mem.names("papers"); !slices.Equal(got, []string{"B.pdf", "a.pdf", "c.pdf"}) {
			t.Errorf("on the tablet: %q", got)
		}
		if string(w.mem.get("old").content) != "mine" {
			t.Error("a document was replaced")
		}
		s := a.Status()
		if s.Busy || !strings.Contains(s.Result, "Sent 2 files") || !strings.Contains(s.Result, "1 file skipped") {
			t.Errorf("result: %+v", s)
		}
		if g := w.get(); len(g.told2) != 1 || g.saved.SendFolder != "papers" || a.Chosen().Folder != "papers" {
			t.Errorf("messages %q, settings %+v", g.told2, g.saved)
		}

		// Again, keeping both: a (2).pdf.
		a.SendFiles()
		time.Sleep(6 * time.Second)
		a.Send("papers", []bool{true, false, false, false})
		time.Sleep(10 * time.Second)
		if got := w.mem.names("papers"); !slices.Contains(got, "a (2).pdf") || slices.Contains(got, "b (2).pdf") {
			t.Errorf("on the tablet: %q", got)
		}
		if s := a.Status(); !strings.Contains(s.Result, "kept under a new name") {
			t.Errorf("result: %q", s.Result)
		}
		if len(pending.IDs()) != 0 {
			t.Errorf("uploads left pending: %v", pending.IDs())
		}
	})
}

func TestUnfinishedUploadsAreTidied(t *testing.T) {
	record := filepath.Join(t.TempDir(), "uploads.json")
	// As if a crash had left both in the record. Only the unfinished one goes.
	if err := os.WriteFile(record, []byte(`["half","whole"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	pending := files.NewPending(record)
	runSetup(t, DefaultSettings, nil, nil, func(w *world, d *Deps) {
		d.Pending = pending
		w.mem.put("half", memDoc{folder: "root", name: "x.pdf"})
		w.mem.put("whole", memDoc{folder: "root", name: "y.pdf", content: []byte("%PDF"), done: true})
	}, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		w.mem.mu.Lock()
		defer w.mem.mu.Unlock()
		if !slices.Equal(w.mem.discarded, []string{"half"}) || len(pending.IDs()) != 0 {
			t.Errorf("discarded %v, pending %v", w.mem.discarded, pending.IDs())
		}
		if _, ok := w.mem.docs["whole"]; !ok {
			t.Error("a finished document was deleted")
		}
	})
}

func TestSaveDocument(t *testing.T) {
	dir := t.TempDir()
	var asked []string
	runSetup(t, DefaultSettings, nil, nil, func(w *world, d *Deps) {
		d.SaveAs = func(_ context.Context, name, folder string) (string, error) {
			w.mu.Lock()
			asked = append(asked, name+"|"+folder)
			w.mu.Unlock()
			time.Sleep(3 * time.Second)
			if name == "cancel.pdf" {
				return "", nil
			}
			return filepath.Join(dir, "chosen.pdf"), nil
		}
	}, func(w *world, a *App) {
		w.plug("1")
		time.Sleep(5 * time.Second)
		w.mem.put("n", memDoc{folder: "root", name: "../Note", content: []byte("%PDF-1 ink"), done: true})
		a.SaveDocument("n", "../Note")
		time.Sleep(6 * time.Second)
		if b, err := os.ReadFile(filepath.Join(dir, "chosen.pdf")); err != nil || string(b) != "%PDF-1 ink" {
			t.Errorf("saved: %q, %v", b, err)
		}
		g := w.get()
		if !slices.Equal(g.savedAt, []string{filepath.Join(dir, "chosen.pdf")}) || g.saved.SaveFolder != dir {
			t.Errorf("announced %v, settings %+v", g.savedAt, g.saved)
		}
		a.SaveDocument("n", "cancel.pdf")
		time.Sleep(6 * time.Second)
		w.mu.Lock()
		got := slices.Clone(asked)
		w.mu.Unlock()
		if !slices.Equal(got, []string{"_Note.pdf|", "cancel.pdf|" + dir}) {
			t.Errorf("asked %q", asked)
		}
		if len(w.get().savedAt) != 1 || len(w.get().told2) != 0 {
			t.Error("a cancelled save did something")
		}
	})
}

func TestQuietErrors(t *testing.T) {
	_, err := os.Open("/nowhere/Secret note.pdf")
	if got := quiet(err).Error(); strings.Contains(got, "Secret") || !strings.Contains(got, "no such file") {
		t.Errorf("logged as %q", got)
	}
	err = os.Link("/nowhere/Secret.pdf", "/nowhere/Other.pdf")
	if got := quiet(err).Error(); strings.Contains(got, "Secret") {
		t.Errorf("logged as %q", got)
	}
}

// Measured: with the tablet's Wi-Fi turned off and only a files page open, the
// app showed "Connected over Wi-Fi" for 7 minutes, until the cable went in.
func TestWiFiLossNoticedWithoutCasting(t *testing.T) {
	f := &fakeWiFi{here: true}
	runWith(t, DefaultSettings, f, func(w *world, a *App) {
		time.Sleep(time.Minute)
		closePage := filesPage(a)
		defer closePage()
		if _, err := a.Entries(context.Background()); err != nil {
			t.Fatal(err)
		}
		expect(t, w, Connected, "Connected over Wi-Fi, battery 80%")
		f.set(false)
		time.Sleep(2 * time.Minute)
		if v := w.get().view; v.State == Connected {
			t.Errorf("still %q two minutes after the tablet left", v.Status)
		}
	})
}
