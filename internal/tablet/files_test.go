package tablet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeFiles are folders and documents, which behave as measured on 2026-12-15.
type fakeFiles struct {
	entries map[string]*fakeEntry
	order   []string
	next    int
	deleted []string // IDs, in order
	cutAt   int      // a download stops after this many bytes and the connection closes
	hangAt  int      // a download sends this many bytes, then nothing until the request ends
}

type fakeEntry struct {
	id, name, parent string
	folder           bool
	content          []byte
	complete         bool
	listed           int64 // size shown in the list, if not -1
	rev              int
}

// fakeRoot is the top folder's ID.
const fakeRoot = "root"

func (f *fakeTablet) serveFiles(mux *http.ServeMux, private func(http.HandlerFunc) http.HandlerFunc,
	refuse func(http.ResponseWriter, int, string)) {
	f.files.entries = map[string]*fakeEntry{fakeRoot: {id: fakeRoot, name: "Document", folder: true, complete: true, listed: -1}}
	f.files.order = []string{fakeRoot}
	mux.HandleFunc("GET /resolve/entry/path/Document", private(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.entryJSON(f.files.entries[fakeRoot]))
	}))
	mux.HandleFunc("GET /documents2/{id}", private(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		e := f.files.entries[r.PathValue("id")]
		if e == nil || e.folder {
			refuse(w, 404, "40401")
			return
		}
		_ = json.NewEncoder(w).Encode(f.entryJSON(e))
	}))
	mux.HandleFunc("POST /documents", private(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Parent string `json:"parent_folder_id"`
			Name   string `json:"file_name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		f.mu.Lock()
		defer f.mu.Unlock()
		if p := f.files.entries[v.Parent]; p == nil || !p.folder {
			refuse(w, 404, "40401")
			return
		}
		if !strings.HasSuffix(strings.ToLower(v.Name), ".pdf") {
			refuse(w, 400, "40006")
			return
		}
		for _, e := range f.files.entries {
			// Unfinished uploads don't block a name.
			if e.parent == v.Parent && e.complete && strings.EqualFold(e.name, v.Name) {
				refuse(w, 400, "40007")
				return
			}
		}
		id := f.addEntry(v.Parent, v.Name, false, nil)
		fmt.Fprintf(w, `{"document_id":%q}`, id)
	}))
	mux.HandleFunc("PUT /documents/{id}/file", private(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.FormValue("offset_bytes"))
		total, _ := strconv.Atoi(r.FormValue("total_bytes"))
		file, _, err := r.FormFile("file")
		if err != nil {
			refuse(w, 400, "40001")
			return
		}
		b, _ := io.ReadAll(file)
		f.mu.Lock()
		defer f.mu.Unlock()
		e := f.files.entries[r.PathValue("id")]
		if e == nil || e.folder {
			refuse(w, 404, "40401")
			return
		}
		if offset != len(e.content) || offset+len(b) > total {
			refuse(w, 400, "40011")
			return
		}
		e.content = append(e.content, b...)
		completed := "no"
		if len(e.content) == total {
			// Any content is accepted, also text named .pdf.
			e.complete, completed = true, "yes"
			e.rev++
		}
		fmt.Fprintf(w, `{"completed":%q,"current_bytes":"%d","received_bytes":"%d"}`, completed, len(e.content), len(e.content))
	}))
	mux.HandleFunc("GET /documents/{id}/file", private(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		e := f.files.entries[r.PathValue("id")]
		cut, hang := f.files.cutAt, f.files.hangAt
		var content []byte
		if e != nil && e.complete && !e.folder {
			content = bytes.Clone(e.content)
		}
		f.mu.Unlock()
		if content == nil {
			refuse(w, 404, "40401")
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		switch {
		case cut > 0:
			_, _ = w.Write(content[:cut])
			w.(http.Flusher).Flush()
			conn, _, _ := http.NewResponseController(w).Hijack()
			conn.Close()
		case hang > 0:
			_, _ = w.Write(content[:hang])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			_, _ = w.Write(content)
		}
	}))
	mux.HandleFunc("DELETE /documents/{id}", private(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Revision string `json:"target_revision"`
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		e := f.files.entries[id]
		if e == nil || e.folder {
			refuse(w, 404, "40401")
			return
		}
		if v.Revision != "" && v.Revision != f.revision(e) {
			refuse(w, 400, "40017")
			return
		}
		delete(f.files.entries, id)
		f.files.deleted = append(f.files.deleted, id)
		w.WriteHeader(204)
	}))
}

func (f *fakeTablet) revision(e *fakeEntry) string { return fmt.Sprintf("rev%s.%d", e.id, e.rev) }

// addEntry adds a folder or a document; content nil makes an unfinished upload.
// The caller holds mu.
func (f *fakeTablet) addEntry(parent, name string, folder bool, content []byte) string {
	f.files.next++
	id := fmt.Sprintf("e%d", f.files.next)
	f.files.entries[id] = &fakeEntry{id: id, name: name, parent: parent, folder: folder, content: content,
		complete: folder || content != nil, listed: -1}
	f.files.order = append(f.files.order, id)
	return id
}

// put adds a finished document or a folder, for tests.
func (f *fakeTablet) put(parent, name string, folder bool, content []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addEntry(parent, name, folder, content)
}

// The caller holds mu.
func (f *fakeTablet) path(e *fakeEntry) string {
	if e.parent == "" {
		return e.name
	}
	return f.path(f.files.entries[e.parent]) + "/" + e.name
}

// The caller holds mu.
func (f *fakeTablet) entryJSON(e *fakeEntry) map[string]any {
	m := map[string]any{"entry_id": e.id, "entry_name": e.name, "entry_path": f.path(e),
		"modified_date": "2026-12-15T10:00:00Z"}
	if e.parent != "" {
		m["parent_folder_id"] = e.parent
	}
	if e.folder {
		m["entry_type"] = "folder"
		return m
	}
	m["entry_type"], m["document_type"], m["mime_type"] = "document", "normal", "application/pdf"
	m["file_revision"] = f.revision(e)
	size := int64(len(e.content))
	switch {
	case !e.complete:
		size = 0 // measured: also with part of it sent
	case e.listed >= 0:
		size = e.listed
	}
	m["file_size"] = strconv.FormatInt(size, 10)
	return m
}

// listAll lists folders and finished documents, which is what the tablet does.
func (f *fakeTablet) listAll(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	offset, _ := strconv.Atoi(r.FormValue("offset"))
	limit, _ := strconv.Atoi(r.FormValue("limit"))
	var shown []map[string]any
	for _, id := range f.files.order {
		if e := f.files.entries[id]; e != nil && e.complete && id != fakeRoot {
			shown = append(shown, f.entryJSON(e))
		}
	}
	page := []map[string]any{}
	for i := offset; i < len(shown) && i < offset+limit; i++ {
		page = append(page, shown[i])
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"entry_list": page, "count": len(shown)})
}

func dialFake(t *testing.T) (*fakeTablet, *Client) {
	t.Helper()
	f, p := newFake(t)
	c, err := Dial(t.Context(), f.addr(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return f, c
}

func TestEntries(t *testing.T) {
	f, c := dialFake(t)
	papers := f.put(fakeRoot, "Papers", true, nil)
	f.put(papers, "a.pdf", false, []byte("%PDF-1 a"))
	for i := range 120 { // more than one page
		f.put(fakeRoot, fmt.Sprintf("n%03d.pdf", i), false, []byte("%PDF-1"))
	}
	f.mu.Lock()
	f.addEntry(papers, "hidden.pdf", false, nil) // an unfinished upload
	f.mu.Unlock()

	all, err := c.Entries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 123 {
		t.Fatalf("%d entries, want 123", len(all))
	}
	if e := all[0]; !e.Folder || e.ID != fakeRoot || e.Path != "Document" || e.Parent != "" {
		t.Errorf("top folder: %+v", e)
	}
	all = all[1:]
	if e := all[0]; !e.Folder || e.Name != "Papers" || e.Path != "Document/Papers" || e.Parent != fakeRoot {
		t.Errorf("folder: %+v", e)
	}
	if e := all[1]; e.Folder || e.Name != "a.pdf" || e.Parent != papers || e.Size != 8 || e.Path != "Document/Papers/a.pdf" {
		t.Errorf("document: %+v", e)
	}
}

func TestDownload(t *testing.T) {
	f, c := dialFake(t)
	content := bytes.Repeat([]byte("%PDF-1.7 handwriting "), 50000) // about 1 MB
	id := f.put(fakeRoot, "a.pdf", false, content)
	f.mu.Lock()
	f.files.entries[id].listed = 682 // the list can be out of date
	f.mu.Unlock()

	var b bytes.Buffer
	n, err := c.Download(t.Context(), id, &b)
	if err != nil || n != int64(len(content)) || !bytes.Equal(b.Bytes(), content) {
		t.Fatalf("download: %d bytes, %v", n, err)
	}

	f.mu.Lock()
	f.files.cutAt = 1000
	f.mu.Unlock()
	if _, err := c.Download(t.Context(), id, io.Discard); err == nil {
		t.Error("a download cut short was accepted")
	}

	f.mu.Lock()
	f.files.cutAt, f.files.hangAt = 0, 1000
	f.mu.Unlock()
	c.stall = 300 * time.Millisecond
	start := time.Now()
	_, err = c.Download(t.Context(), id, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "stopped sending") {
		t.Errorf("a download that hangs: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("gave up after %v", d)
	}

	if _, err := c.Download(t.Context(), "gone", io.Discard); !NotFound(err) {
		t.Errorf("missing document: %v", err)
	}
}

func TestDownloadRenewsSession(t *testing.T) {
	f, c := dialFake(t)
	id := f.put(fakeRoot, "a.pdf", false, []byte("%PDF-1"))
	f.mu.Lock()
	f.session = "someone else"
	f.mu.Unlock()
	var b bytes.Buffer
	if _, err := c.Download(t.Context(), id, &b); err != nil || b.String() != "%PDF-1" {
		t.Errorf("download after the session ended: %q, %v", b.String(), err)
	}
}

func TestUpload(t *testing.T) {
	f, c := dialFake(t)
	content := bytes.Repeat([]byte("x"), 2*piece+5)
	copy(content, "%PDF-")
	id, err := c.CreateDocument(t.Context(), fakeRoot, "big.pdf")
	if err != nil {
		t.Fatal(err)
	}
	var seen []int64
	err = c.Upload(t.Context(), id, bytes.NewReader(content), int64(len(content)), func(n int64) { seen = append(seen, n) })
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != fmt.Sprint([]int64{piece, 2 * piece, 2*piece + 5}) {
		t.Errorf("progress %v", seen)
	}
	f.mu.Lock()
	got := f.files.entries[id]
	f.mu.Unlock()
	if !got.complete || !bytes.Equal(got.content, content) {
		t.Error("the tablet doesn't have the content")
	}

	// Taken, also in another case. Nothing is replaced.
	for _, name := range []string{"big.pdf", "BIG.pdf"} {
		if _, err := c.CreateDocument(t.Context(), fakeRoot, name); !errors.Is(err, ErrNameTaken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := c.CreateDocument(t.Context(), fakeRoot, "notes.txt"); err == nil || errors.Is(err, ErrNameTaken) {
		t.Errorf("a .txt name: %v", err)
	}
	if err := c.Upload(t.Context(), id, bytes.NewReader(nil), 0, nil); err == nil {
		t.Error("an empty file was sent")
	}
}

func TestDiscardUpload(t *testing.T) {
	f, c := dialFake(t)
	whole := f.put(fakeRoot, "whole.pdf", false, []byte("%PDF-1"))
	half, err := c.CreateDocument(t.Context(), fakeRoot, "half.pdf")
	if err != nil {
		t.Fatal(err)
	}
	// Part of it arrives, then the upload stops.
	ctx, cancel := context.WithCancel(t.Context())
	content := bytes.Repeat([]byte("y"), piece+10)
	_ = c.Upload(ctx, half, bytes.NewReader(content), int64(len(content)), func(n int64) {
		if n < int64(len(content)) {
			cancel()
		}
	})
	cancel()

	if err := c.DiscardUpload(t.Context(), whole); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("a finished document: %v", err)
	}
	if err := c.DiscardUpload(t.Context(), half); err != nil {
		t.Errorf("an unfinished upload: %v", err)
	}
	if err := c.DiscardUpload(t.Context(), half); err != nil {
		t.Errorf("one that is gone already: %v", err)
	}
	// The tablet answers 404 for a folder's ID there (measured), so nothing happens.
	if err := c.DiscardUpload(t.Context(), fakeRoot); err != nil {
		t.Errorf("a folder: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if fmt.Sprint(f.files.deleted) != fmt.Sprint([]string{half}) {
		t.Errorf("deleted %v, want only the unfinished upload", f.files.deleted)
	}
}
