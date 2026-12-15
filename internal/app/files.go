package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abbyssoul/q-cast/internal/files"
	"github.com/abbyssoul/q-cast/internal/tablet"
)

// sessionWait is how long a page waits for a connection before it is told why
// there is none.
const sessionWait = 20 * time.Second

// Chosen is a file picked for sending.
type Chosen struct {
	Path    string `json:"-"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Problem string `json:"problem,omitempty"` // why it can't be sent
}

// SendState is what the send page shows: the files picked, and the folder used
// last time.
type SendState struct {
	Files  []Chosen `json:"files"`
	Folder string   `json:"folder"`
}

// Transfer says what is being copied. Names in it are for the page only.
type Transfer struct {
	Busy   bool   `json:"busy"`
	Text   string `json:"text"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
	Result string `json:"result"` // how the last batch ended
	Seq    int    `json:"seq"`    // grows with every change of Result
}

// job is one file to send or save.
type job struct {
	save   bool
	id     string // of the document to save
	path   string // where to save it, or the file to send
	folder string // to send to
	name   string // on the tablet
	keep   bool   // keep both if the name is taken; otherwise skip
}

// batch counts what happened to the jobs queued together.
type batch struct {
	sending                     bool
	total, done, skipped, moved int
	failed                      []string
	folder                      string // where sent files went, for the message
	saved                       string // path of the last file saved
}

// BrowseFiles opens the files page.
func (a *App) BrowseFiles() {
	a.post(func() {
		a.seen()
		a.deps.OpenFiles()
	})
}

// SendFiles opens the desktop's file picker, then the files page to choose the
// folder.
func (a *App) SendFiles() { a.pick(true) }

// PickHere opens the desktop's file picker for a files page that is open.
func (a *App) PickHere() { a.pick(false) }

func (a *App) pick(open bool) {
	a.post(func() {
		if a.picking || a.deps.PickFiles == nil {
			return
		}
		a.picking = true
		a.seen()
		go func() {
			paths, err := a.deps.PickFiles(a.ctx)
			a.post(func() {
				a.picking = false
				if err != nil {
					slog.Error("the file picker", "error", err)
					a.deps.Tell("q-cast can't open the file picker", err.Error())
					return
				}
				if len(paths) == 0 {
					return // the user changed their mind
				}
				a.choose(paths)
				a.seen()
				if open {
					a.deps.OpenFiles()
				}
			})
		}()
	})
}

// choose checks the picked files. It doesn't contact the tablet.
func (a *App) choose(paths []string) {
	var chosen []Chosen
	for _, p := range paths {
		c := Chosen{Path: p, Name: filepath.Base(p)}
		size, err := files.CheckPDF(p)
		switch {
		case errors.Is(err, files.ErrNotPDF):
			c.Problem = "Not a PDF document. The tablet shows PDFs only."
		case errors.Is(err, files.ErrEmpty):
			c.Problem = "The file is empty."
		case err != nil:
			c.Problem = "Can't be read."
		}
		c.Size = size
		chosen = append(chosen, c)
	}
	a.mu.Lock()
	a.chosen = chosen
	a.mu.Unlock()
}

// Chosen returns the files picked for sending and the folder to suggest.
func (a *App) Chosen() SendState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return SendState{Files: append([]Chosen(nil), a.chosen...), Folder: a.sendFolder}
}

// Forget drops the files picked for sending.
func (a *App) Forget() {
	a.mu.Lock()
	a.chosen = nil
	a.mu.Unlock()
}

// Send queues the picked files for folder. keep says, for each, whether to keep
// both if the name is taken; otherwise such a file is skipped.
func (a *App) Send(folder string, keep []bool) {
	a.post(func() {
		a.mu.Lock()
		chosen := a.chosen
		a.chosen = nil
		a.mu.Unlock()
		var jobs []job
		for i, c := range chosen {
			if c.Problem != "" {
				continue
			}
			jobs = append(jobs, job{path: c.Path, folder: folder, name: c.Name, keep: i < len(keep) && keep[i]})
		}
		if len(jobs) == 0 {
			return
		}
		a.settings.SendFolder = folder
		a.mu.Lock()
		a.sendFolder = folder
		a.mu.Unlock()
		a.store()
		a.queue = append(a.queue, jobs...)
		a.seen()
	})
}

// SaveDocument asks where to save a document, then saves it. name is the
// document's name on the tablet; it is only a suggestion.
func (a *App) SaveDocument(id, name string) {
	a.post(func() {
		if a.deps.SaveAs == nil {
			return
		}
		a.seen()
		dir := a.settings.SaveFolder
		go func() {
			path, err := a.deps.SaveAs(a.ctx, files.SafeName(name), dir)
			a.post(func() {
				if err != nil {
					slog.Error("the save dialog", "error", err)
					a.deps.Tell("q-cast can't open the save dialog", err.Error())
					return
				}
				if path == "" {
					return
				}
				a.settings.SaveFolder = filepath.Dir(path)
				a.store()
				a.queue = append(a.queue, job{save: true, id: id, path: path})
				a.seen()
			})
		}()
	})
}

// Entries lists the tablet's folders and documents, connecting if needed.
func (a *App) Entries(ctx context.Context) ([]tablet.Entry, error) {
	s, err := a.waitSession(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.Entries(ctx)
	if err != nil {
		slog.Warn("listing the documents", "error", err)
		return nil, errors.New("The tablet didn't send its list of documents. Try again.")
	}
	return list, nil
}

// Status returns what is being copied. A page that asks keeps the connection
// over Wi-Fi for a while.
func (a *App) Status() Transfer {
	a.post(a.seen)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.transfer
}

// waitSession returns the session, connecting first if there is none.
func (a *App) waitSession(ctx context.Context) (Session, error) {
	ctx, cancel := context.WithTimeout(ctx, sessionWait)
	defer cancel()
	for {
		a.post(func() {
			a.seen()
			a.connect()
		})
		a.mu.Lock()
		s, missing := a.session, a.missing
		a.mu.Unlock()
		if s != nil {
			return s, nil
		}
		select {
		case <-ctx.Done():
			if missing == "" {
				missing = "Not connected to the tablet."
			}
			return nil, errors.New(missing)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// seen notes that a files page is open, or a transfer under way.
func (a *App) seen() { a.pageSeen = time.Now() }

// store saves the settings.
func (a *App) store() {
	if err := a.deps.Save(a.settings); err != nil {
		slog.Error("saving the settings", "error", err)
	}
}

// wanted reports whether a connection over Wi-Fi has a use.
func (a *App) wanted() bool {
	return a.casting || a.menuStop != nil || a.running || len(a.queue) > 0 ||
		!a.pageSeen.IsZero() && time.Since(a.pageSeen) < a.timing.Page
}

// tendFiles starts the next transfer, connecting first if needed.
func (a *App) tendFiles() {
	if a.running || len(a.queue) == 0 {
		return
	}
	a.mu.Lock()
	s := a.session
	a.mu.Unlock()
	if s == nil {
		a.connect()
		return
	}
	j := a.queue[0]
	a.queue = a.queue[1:]
	if a.batch.total == 0 {
		a.batch = batch{sending: !j.save, folder: j.folder}
	}
	a.batch.total++
	a.running = true
	text := a.describe(j)
	a.progress(text, 0, 0)
	ctx := a.ctx
	go func() {
		err := a.do1(ctx, s, j, text)
		a.post(func() {
			a.running = false
			a.finish(j, err)
		})
	}()
}

func (a *App) describe(j job) string {
	n := a.batch.done + a.batch.skipped + len(a.batch.failed) + 1
	total := n + len(a.queue)
	if j.save {
		return fmt.Sprintf("Saving %s", filepath.Base(j.path))
	}
	return fmt.Sprintf("Sending %d of %d: %s", n, total, j.name)
}

func (a *App) progress(text string, done, total int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.transfer.Busy, a.transfer.Text, a.transfer.Done, a.transfer.Total = true, text, done, total
}

// do1 runs a job on its own goroutine.
func (a *App) do1(ctx context.Context, s Session, j job, text string) error {
	if j.save {
		path, err := files.Save(ctx, s, j.id, j.path, true)
		if err == nil {
			a.post(func() { a.batch.saved = path })
		}
		return err
	}
	var total int64
	if size, err := files.CheckPDF(j.path); err == nil {
		total = size
	}
	report := func(n int64) { a.progress(text, n, total) }
	name := j.name
	for n := 1; ; n++ {
		name = files.Numbered(j.name, n)
		err := files.Send(ctx, s, a.deps.Pending, j.path, j.folder, name, report)
		if !errors.Is(err, tablet.ErrNameTaken) {
			if err == nil && n > 1 {
				a.post(func() { a.batch.moved++ })
			}
			return err
		}
		if !j.keep || n >= 100 {
			return err
		}
	}
}

// finish records how a job ended, and reports the batch once the queue is empty.
func (a *App) finish(j job, err error) {
	switch {
	case err == nil:
		a.batch.done++
	case errors.Is(err, tablet.ErrNameTaken):
		a.batch.skipped++
	default:
		slog.Warn("a transfer failed", "save", j.save, "error", quiet(err))
		name := j.name
		if j.save {
			name = filepath.Base(j.path)
		}
		a.batch.failed = append(a.batch.failed, name)
	}
	if len(a.queue) > 0 {
		return
	}
	b := a.batch
	a.batch = batch{}
	title, text := a.summary(b)
	a.mu.Lock()
	a.transfer = Transfer{Result: title + " " + text, Seq: a.transfer.Seq + 1}
	a.mu.Unlock()
	if !b.sending && b.done == 1 && len(b.failed) == 0 && a.deps.Saved != nil {
		a.deps.Saved(b.saved)
		return
	}
	a.deps.Tell(title, text)
}

// summary puts the result of a batch in words.
func (a *App) summary(b batch) (title, text string) {
	verb, noun := "Sent", "file"
	if !b.sending {
		verb, noun = "Saved", "document"
	}
	plural := func(n int) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", noun)
		}
		return fmt.Sprintf("%d %ss", n, noun)
	}
	title = fmt.Sprintf("%s %s", verb, plural(b.done))
	if b.sending && b.done > 0 {
		title = fmt.Sprintf("%s to the tablet", title)
	}
	var notes []string
	if b.moved > 0 {
		notes = append(notes, fmt.Sprintf("%d kept under a new name, as its name was taken.", b.moved))
	}
	if b.skipped > 0 {
		notes = append(notes, fmt.Sprintf("%s skipped: the name is taken in that folder.", plural(b.skipped)))
	}
	if len(b.failed) > 0 {
		title = fmt.Sprintf("%s, %d failed", title, len(b.failed))
		notes = append(notes, "Not copied: "+strings.Join(b.failed, ", ")+". Check the connection and try again.")
	}
	return title, strings.Join(notes, " ")
}

// quiet leaves file names out of an error, for the log: the path of a saved
// document holds its name.
func quiet(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", pe.Op, pe.Err)
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return fmt.Errorf("%s: %w", le.Op, le.Err)
	}
	return err
}

// tidy removes uploads that didn't complete last time. They are empty and
// hidden on the tablet.
func (a *App) tidy(s Session) {
	if a.deps.Pending == nil || len(a.deps.Pending.IDs()) == 0 {
		return
	}
	go func() {
		if err := files.Tidy(a.ctx, s, a.deps.Pending); err != nil {
			slog.Warn("removing unfinished uploads", "error", err)
		}
	}()
}
