// Package files copies documents between the tablet and this computer. It never
// replaces or deletes a document on the tablet: the only delete is of an upload
// of its own that didn't complete, and the tablet refuses to replace by name.
package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/abbyssoul/q-cast/internal/tablet"
)

// maxName is the longest file name most file systems take, in bytes.
const maxName = 255

// ErrNotPDF means that a file isn't a PDF, whatever its name.
var ErrNotPDF = errors.New("this isn't a PDF document")

// ErrEmpty means that a file has nothing in it.
var ErrEmpty = errors.New("this file is empty")

// Tablet is what transfers need. *tablet.Client provides it.
type Tablet interface {
	Entries(context.Context) ([]tablet.Entry, error)
	Download(ctx context.Context, id string, w io.Writer) (int64, error)
	CreateDocument(ctx context.Context, folder, name string) (string, error)
	Upload(ctx context.Context, id string, r io.ReaderAt, size int64, progress func(int64)) error
	DiscardUpload(ctx context.Context, id string) error
}

// SafeName turns a name from the tablet into a plain file name: no folders, not
// hidden, no control characters, not too long, and ending in ".pdf".
func SafeName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	stem, ext := name, ".pdf"
	if strings.HasSuffix(strings.ToLower(name), ".pdf") {
		stem, ext = name[:len(name)-4], name[len(name)-4:]
	}
	stem = strings.TrimSpace(strings.TrimLeft(stem, ". "))
	if stem == "" {
		stem = "document"
	}
	return trim(stem, maxName-len(ext)) + ext
}

// trim shortens s to at most n bytes without cutting a character.
func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Numbered returns the name for the nth copy: "a.pdf", "a (2).pdf", "a (3).pdf".
func Numbered(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := filepath.Ext(name)
	tag := fmt.Sprintf(" (%d)", n)
	return trim(strings.TrimSuffix(name, ext), maxName-len(ext)-len(tag)) + tag + ext
}

// Save downloads a document to path. If path exists, it is replaced only if
// replace is set; otherwise the file gets a free name like "a (2).pdf". Save
// returns where the file went. Until the download is complete and checked, it is
// in a hidden part file next to path, which is removed if anything fails.
func Save(ctx context.Context, t Tablet, id, path string, replace bool) (string, error) {
	dir := filepath.Dir(path)
	part, err := createPart(dir)
	if err != nil {
		return "", err
	}
	name := part.Name()
	done := false
	defer func() {
		if !done {
			part.Close()
			os.Remove(name)
		}
	}()
	if _, err := t.Download(ctx, id, part); err != nil {
		return "", err
	}
	if err := part.Sync(); err != nil {
		return "", err
	}
	if err := part.Close(); err != nil {
		return "", err
	}
	if replace {
		if err := os.Rename(name, path); err != nil {
			return "", err
		}
		done = true
		return path, nil
	}
	final, err := place(name, path)
	if err != nil {
		return "", err
	}
	done = true
	return final, nil
}

// createPart makes a new hidden file in dir.
func createPart(dir string) (*os.File, error) {
	for range 100 {
		name := filepath.Join(dir, ".q-cast-"+rand.Text()[:12]+".part")
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, errors.New("no free name for a temporary file")
}

// place gives the finished part file the first free name, without replacing
// anything, even a file that appears meanwhile.
func place(part, path string) (string, error) {
	base := filepath.Base(path)
	for n := 1; n < 1000; n++ {
		target := filepath.Join(filepath.Dir(path), Numbered(base, n))
		err := os.Link(part, target)
		if err == nil {
			os.Remove(part)
			return target, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		// Some file systems have no hard links. Then check first, which leaves a
		// moment in which a new file could be replaced.
		if _, serr := os.Lstat(target); serr == nil {
			continue
		} else if !errors.Is(serr, fs.ErrNotExist) {
			return "", serr
		}
		if err := os.Rename(part, target); err != nil {
			return "", err
		}
		return target, nil
	}
	return "", errors.New("no free file name")
}

// CheckPDF reports the size of a local file, or ErrNotPDF or ErrEmpty. The
// tablet itself accepts anything named ".pdf".
func CheckPDF(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, ErrNotPDF
	}
	if st.Size() == 0 {
		return 0, ErrEmpty
	}
	head := make([]byte, 1024)
	n, _ := io.ReadFull(f, head)
	// Adobe's PDF reference lets the header start anywhere in the first 1024 bytes.
	if !bytes.Contains(head[:n], []byte("%PDF-")) {
		return 0, ErrNotPDF
	}
	return st.Size(), nil
}

// Pending remembers uploads that have started but not completed, in a file, so
// that their empty documents can be removed even after a crash. The tablet
// leaves them out of every list, so nothing else would find them.
type Pending struct {
	path string
	mu   sync.Mutex
}

// NewPending keeps the record in path.
func NewPending(path string) *Pending { return &Pending{path: path} }

// IDs returns the recorded document IDs.
func (p *Pending) IDs() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.read()
}

func (p *Pending) read() []string {
	b, err := os.ReadFile(p.path)
	if err != nil {
		return nil
	}
	var ids []string
	_ = json.Unmarshal(b, &ids) // a damaged record has nothing usable
	return ids
}

func (p *Pending) change(f func([]string) []string) error {
	if p == nil {
		return errors.New("uploads under way aren't recorded")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := f(p.read())
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(ids)
	tmp := p.path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

func (p *Pending) add(id string) error {
	return p.change(func(ids []string) []string { return append(ids, id) })
}

func (p *Pending) remove(id string) error {
	return p.change(func(ids []string) []string {
		return slices.DeleteFunc(ids, func(s string) bool { return s == id })
	})
}

// discardTimeout bounds removing an unfinished upload after a failure.
const discardTimeout = 10 * time.Second

// Send uploads a local PDF to a folder on the tablet under name. If the name is
// taken it returns tablet.ErrNameTaken, and nothing is sent. progress, if not nil,
// learns how many bytes the tablet has.
func Send(ctx context.Context, t Tablet, p *Pending, local, folder, name string, progress func(int64)) error {
	size, err := CheckPDF(local)
	if err != nil {
		return err
	}
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	id, err := t.CreateDocument(ctx, folder, name)
	if err != nil {
		return err
	}
	// Written down at once: from here until the upload completes, there is an
	// empty document on the tablet that no list shows.
	recorded := p.add(id) == nil
	err = t.Upload(ctx, id, f, size, progress)
	if err == nil {
		if recorded {
			_ = p.remove(id)
		}
		return nil
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discardTimeout)
	defer cancel()
	if derr := t.DiscardUpload(dctx, id); derr == nil || errors.Is(derr, tablet.ErrNotEmpty) {
		_ = p.remove(id)
	}
	return err
}

// Tidy removes the documents of uploads that didn't complete, as recorded by
// Send. It leaves those it can't reach in the record, for next time.
func Tidy(ctx context.Context, t Tablet, p *Pending) error {
	var first error
	for _, id := range p.IDs() {
		err := t.DiscardUpload(ctx, id)
		if err == nil || errors.Is(err, tablet.ErrNotEmpty) {
			_ = p.remove(id)
			continue
		}
		if first == nil {
			first = err
		}
	}
	return first
}
