package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/abbyssoul/q-cast/internal/app"
	"github.com/abbyssoul/q-cast/internal/tablet"
)

// Files is what the files page can ask for. *app.App provides it.
type Files interface {
	Entries(context.Context) ([]tablet.Entry, error)
	Chosen() app.SendState
	Forget()
	Send(folder string, keep []bool)
	PickHere()
	SaveDocument(id, name string)
	Status() app.Transfer
}

// FilesURL returns an address that opens the files page once.
func (s *Server) FilesURL() string { return s.url("/files") }

func (s *Server) filesHandlers(mux *http.ServeMux) {
	mux.HandleFunc("GET /files/list", s.private(s.list))
	mux.HandleFunc("GET /files/status", s.private(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.files.Status())
	}))
	mux.HandleFunc("GET /files/chosen", s.private(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.files.Chosen())
	}))
	mux.HandleFunc("POST /files/forget", s.private(func(http.ResponseWriter, *http.Request) { s.files.Forget() }))
	mux.HandleFunc("POST /files/pick", s.private(func(http.ResponseWriter, *http.Request) { s.files.PickHere() }))
	mux.HandleFunc("POST /files/send", s.private(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Folder string `json:"folder"`
			Keep   []bool `json:"keep"`
		}
		if !readJSON(w, r, &v) {
			return
		}
		if v.Folder == "" {
			http.Error(w, "no folder", http.StatusBadRequest)
			return
		}
		s.files.Send(v.Folder, v.Keep)
	}))
	mux.HandleFunc("POST /files/save", s.private(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if !readJSON(w, r, &v) {
			return
		}
		if v.ID == "" {
			http.Error(w, "no document", http.StatusBadRequest)
			return
		}
		s.files.SaveDocument(v.ID, v.Name)
	}))
}

type entry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Parent   string `json:"parent"`
	Folder   bool   `json:"folder,omitempty"`
	Note     bool   `json:"note,omitempty"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	list, err := s.files.Entries(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	out := make([]entry, 0, len(list))
	for _, e := range list {
		out = append(out, entry{ID: e.ID, Name: e.Name, Path: e.Path, Parent: e.Parent, Folder: e.Folder,
			Note: e.Note, Size: e.Size, Modified: e.Modified})
	}
	writeJSON(w, out)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil || json.Unmarshal(b, v) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}
