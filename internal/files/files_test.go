package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

// fake is an in-memory tablet. The tablet itself is faked in package tablet;
// here only the behaviour that Save and Send rely on matters.
type fake struct {
	mu        sync.Mutex
	docs      map[string][]byte // finished documents
	names     map[string]string // ID to folder/name, of finished and unfinished ones
	unfinish  map[string]bool
	next      int
	cutAfter  int   // a download fails after writing this many bytes
	failAfter int64 // an upload fails once the tablet has this many bytes
	deleted   []string
	reachable bool
}

func newFake() *fake {
	return &fake{docs: map[string][]byte{}, names: map[string]string{}, unfinish: map[string]bool{}, reachable: true}
}

func (f *fake) Entries(context.Context) ([]tablet.Entry, error) { return nil, nil }

func (f *fake) Download(_ context.Context, id string, w io.Writer) (int64, error) {
	f.mu.Lock()
	b, ok := f.docs[id]
	cut := f.cutAfter
	f.mu.Unlock()
	if !ok {
		return 0, errors.New("not found")
	}
	if cut > 0 {
		n, _ := w.Write(b[:cut])
		return int64(n), errors.New("cut short")
	}
	n, err := w.Write(b)
	return int64(n), err
}

func (f *fake) CreateDocument(_ context.Context, folder, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, n := range f.names {
		if !f.unfinish[id] && strings.EqualFold(n, folder+"/"+name) {
			return "", tablet.ErrNameTaken
		}
	}
	f.next++
	id := "new" + string(rune('0'+f.next))
	f.names[id], f.unfinish[id] = folder+"/"+name, true
	return id, nil
}

func (f *fake) Upload(_ context.Context, id string, r io.ReaderAt, size int64, progress func(int64)) error {
	b := make([]byte, size)
	if _, err := r.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	f.mu.Lock()
	fail := f.failAfter
	f.mu.Unlock()
	if progress == nil {
		progress = func(int64) {}
	}
	if fail > 0 {
		progress(fail)
		return errors.New("lost contact")
	}
	progress(size)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[id], f.unfinish[id] = b, false
	return nil
}

func (f *fake) DiscardUpload(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.reachable {
		return errors.New("no tablet")
	}
	if _, ok := f.names[id]; !ok {
		return nil
	}
	if !f.unfinish[id] {
		return tablet.ErrNotEmpty
	}
	delete(f.names, id)
	delete(f.unfinish, id)
	f.deleted = append(f.deleted, id)
	return nil
}

func TestSafeName(t *testing.T) {
	long := strings.Repeat("é", 200) + ".pdf" // 404 bytes
	for in, want := range map[string]string{
		"Notes.pdf":         "Notes.pdf",
		"Notes.PDF":         "Notes.PDF",
		"Notes":             "Notes.pdf",
		"../../.bashrc":     "_.._.bashrc.pdf",
		"..":                "document.pdf",
		".pdf":              "document.pdf",
		".hidden.pdf":       "hidden.pdf",
		"a/b\\c.pdf":        "a_b_c.pdf",
		"tab\there\n.pdf":   "tab_here_.pdf",
		"bad\xffutf8.pdf":   "bad_utf8.pdf",
		"  spaced  .pdf":    "spaced.pdf",
		"Meeting 12:30.pdf": "Meeting 12:30.pdf",
		"Ünïcödé 日本語.pdf":   "Ünïcödé 日本語.pdf",
	} {
		if got := SafeName(in); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	got := SafeName(long)
	if len(got) > maxName || !strings.HasSuffix(got, ".pdf") || !strings.HasPrefix(got, "é") || strings.ContainsRune(got, '�') {
		t.Errorf("long name: %d bytes, %q", len(got), got)
	}
	if n := Numbered(got, 12); len(n) > maxName || !strings.HasSuffix(n, " (12).pdf") {
		t.Errorf("numbered long name: %d bytes", len(n))
	}
	if Numbered("a.pdf", 1) != "a.pdf" || Numbered("a.pdf", 2) != "a (2).pdf" {
		t.Error("numbered names")
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSave(t *testing.T) {
	f := newFake()
	f.docs["d"] = []byte("%PDF-1 with ink")
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")

	got, err := Save(t.Context(), f, "d", path, false)
	if err != nil || got != path {
		t.Fatalf("save: %q, %v", got, err)
	}
	// Taken: a new name, the old file stays.
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = Save(t.Context(), f, "d", path, false)
	if err != nil || got != filepath.Join(dir, "a (2).pdf") {
		t.Fatalf("save beside: %q, %v", got, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Error("an existing file was replaced")
	}
	// Replacing, when the user said so.
	if got, err = Save(t.Context(), f, "d", path, true); err != nil || got != path {
		t.Fatalf("replace: %q, %v", got, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "%PDF-1 with ink" {
		t.Error("not replaced")
	}
	if st, _ := os.Stat(path); st.Mode().Perm()&0o600 != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}

	// Cut short: nothing left behind, nothing replaced.
	f.cutAfter = 3
	if _, err := Save(t.Context(), f, "d", path, true); err == nil {
		t.Error("a broken download was saved")
	}
	if _, err := Save(t.Context(), f, "d", filepath.Join(dir, "new.pdf"), false); err == nil {
		t.Error("a broken download was saved")
	}
	if names := files(t, dir); !slices.Equal(names, []string{"a (2).pdf", "a.pdf"}) {
		t.Errorf("files left: %q", names)
	}
	if b, _ := os.ReadFile(path); string(b) != "%PDF-1 with ink" {
		t.Error("a broken download replaced the file")
	}

	if _, err := Save(t.Context(), f, "d", filepath.Join(dir, "missing", "x.pdf"), false); err == nil {
		t.Error("saved into a folder that doesn't exist")
	}
}

func TestCheckPDF(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if n, err := CheckPDF(write("ok.pdf", []byte("%PDF-1.7\n..."))); err != nil || n != 12 {
		t.Errorf("PDF: %d, %v", n, err)
	}
	if _, err := CheckPDF(write("late.pdf", append(bytes.Repeat([]byte(" "), 500), "%PDF-1.4"...))); err != nil {
		t.Errorf("header after some bytes: %v", err)
	}
	if _, err := CheckPDF(write("text.pdf", []byte("hello"))); !errors.Is(err, ErrNotPDF) {
		t.Errorf("text named .pdf: %v", err)
	}
	if _, err := CheckPDF(write("empty.pdf", nil)); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty: %v", err)
	}
	if _, err := CheckPDF(dir); !errors.Is(err, ErrNotPDF) {
		t.Errorf("a folder: %v", err)
	}
}

func TestSend(t *testing.T) {
	f := newFake()
	dir := t.TempDir()
	pending := NewPending(filepath.Join(dir, "state", "uploads.json"))
	local := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(local, []byte("%PDF-1 paper"), 0o644); err != nil {
		t.Fatal(err)
	}
	var seen int64
	if err := Send(t.Context(), f, pending, local, "root", "paper.pdf", func(n int64) { seen = n }); err != nil {
		t.Fatal(err)
	}
	if seen != 12 || len(pending.IDs()) != 0 {
		t.Errorf("progress %d, pending %v", seen, pending.IDs())
	}
	if err := Send(t.Context(), f, pending, local, "root", "PAPER.pdf", nil); !errors.Is(err, tablet.ErrNameTaken) {
		t.Errorf("name taken: %v", err)
	}

	text := filepath.Join(dir, "notes.pdf")
	_ = os.WriteFile(text, []byte("just text"), 0o644)
	if err := Send(t.Context(), f, pending, text, "root", "notes.pdf", nil); !errors.Is(err, ErrNotPDF) {
		t.Errorf("text: %v", err)
	}
	if f.next != 1 {
		t.Error("a document was made for a file that was refused")
	}

	// Interrupted: the empty document goes at once.
	f.failAfter = 4
	if err := Send(t.Context(), f, pending, local, "root", "second.pdf", nil); err == nil {
		t.Fatal("no error")
	}
	if !slices.Equal(f.deleted, []string{"new2"}) || len(pending.IDs()) != 0 {
		t.Errorf("deleted %v, pending %v", f.deleted, pending.IDs())
	}

	// Interrupted with the tablet gone: removed at the next connection.
	f.reachable = false
	if err := Send(t.Context(), f, pending, local, "root", "third.pdf", nil); err == nil {
		t.Fatal("no error")
	}
	if !slices.Equal(pending.IDs(), []string{"new3"}) {
		t.Fatalf("pending %v", pending.IDs())
	}
	if err := Tidy(t.Context(), f, pending); err == nil {
		t.Error("tidied without a tablet")
	}
	f.reachable = true
	again := NewPending(filepath.Join(dir, "state", "uploads.json")) // as after a restart
	if err := Tidy(t.Context(), f, again); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.deleted, []string{"new2", "new3"}) || len(again.IDs()) != 0 {
		t.Errorf("deleted %v, pending %v", f.deleted, again.IDs())
	}
	if _, ok := f.docs["new1"]; !ok {
		t.Error("the finished document is gone")
	}
}
