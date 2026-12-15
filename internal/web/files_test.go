package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/abbyssoul/q-cast/internal/app"
	"github.com/abbyssoul/q-cast/internal/tablet"
)

type fileActions struct {
	mu    sync.Mutex
	calls []string
	fail  bool
}

func (f *fileActions) record(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fileActions) Entries(context.Context) ([]tablet.Entry, error) {
	if f.fail {
		return nil, errors.New("Can't find the tablet.")
	}
	return []tablet.Entry{{ID: "r", Name: "Document", Path: "Document", Folder: true},
		{ID: "d", Name: "<b>x</b>.pdf", Path: "Document/<b>x</b>.pdf", Parent: "r", Size: 5}}, nil
}
func (f *fileActions) Chosen() app.SendState {
	return app.SendState{Files: []app.Chosen{{Path: "/home/me/secret/a.pdf", Name: "a.pdf", Size: 3}}, Folder: "r"}
}
func (f *fileActions) Forget() { f.record("forget") }
func (f *fileActions) Send(folder string, keep []bool) {
	f.record(fmt.Sprintf("send %s %v", folder, keep))
}
func (f *fileActions) PickHere()                    { f.record("pick") }
func (f *fileActions) SaveDocument(id, name string) { f.record("save " + id + " " + name) }
func (f *fileActions) Status() app.Transfer         { return app.Transfer{Busy: true, Text: "Sending 1 of 1"} }

func TestFilesPage(t *testing.T) {
	fa := &fileActions{}
	s, err := Listen(&viewer{}, &actions{}, fa)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = s.Serve(ctx) }()
	base := "http://" + s.listener.Addr().String()
	address, _, _ := strings.Cut(s.FilesURL(), "#")
	if address != base+"/files" {
		t.Errorf("address %s", address)
	}
	if status, _, body := ask(t, "GET", base+"/files", ""); status != 200 || !strings.Contains(body, "files.js") {
		t.Errorf("page: %d", status)
	}
	for _, p := range []string{"GET /files/list", "GET /files/status", "GET /files/chosen", "POST /files/save", "POST /files/send", "POST /files/pick", "POST /files/forget"} {
		method, path, _ := strings.Cut(p, " ")
		if status, _, _ := ask(t, method, base+path, `{"id":"d","folder":"r"}`); status != 403 {
			t.Errorf("%s without the key: %d", p, status)
		}
	}
	k := []string{KeyHeader, s.key}
	status, _, body := ask(t, "GET", base+"/files/list", "", k...)
	if status != 200 || !strings.Contains(body, `"parent":"r"`) || strings.Contains(body, "<b>") {
		t.Errorf("list: %d %s", status, body) // JSON escapes < and >, so no markup either way
	}
	if _, _, body := ask(t, "GET", base+"/files/chosen", "", k...); strings.Contains(body, "secret") {
		t.Error("the page learns local paths")
	}
	ask(t, "POST", base+"/files/save", `{"id":"d","name":"x.pdf"}`, k...)
	ask(t, "POST", base+"/files/send", `{"folder":"r","keep":[true]}`, k...)
	if status, _, _ := ask(t, "POST", base+"/files/send", `{"keep":[true]}`, k...); status != 400 {
		t.Errorf("send without a folder: %d", status)
	}
	ask(t, "POST", base+"/files/pick", "", k...)
	fa.mu.Lock()
	got := strings.Join(fa.calls, "|")
	fa.mu.Unlock()
	if got != "save d x.pdf|send r [true]|pick" {
		t.Errorf("calls %q", got)
	}
	fa.fail = true
	if status, _, body := ask(t, "GET", base+"/files/list", "", k...); status != 503 || !strings.Contains(body, "Can't find") {
		t.Errorf("no tablet: %d %s", status, body)
	}
}
