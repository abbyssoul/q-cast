// Package web serves the app's pages to this computer's browser.
//
// Other users of this computer can reach the port too, so every request for data
// needs a key. Command lines are visible to them as well, and the page's address
// ends up on one, so the address holds only a code that works once, for a short
// time. The page trades it for the key.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/abbyssoul/q-cast/internal/cast"
)

const (
	longPoll  = 10 * time.Second // how long a viewer waits before asking again
	codeLives = time.Minute

	// KeyHeader carries the key. Other websites can't add a header of their own
	// to a request without this server's consent, which it never gives.
	KeyHeader = "X-Qcast-Key"
)

//go:embed cast.html cast.css cast.js
var assets embed.FS

// Viewer provides the picture.
type Viewer interface {
	Wait(ctx context.Context, after int) cast.Update
}

// Server serves the pages on a local port.
type Server struct {
	viewer   Viewer
	listener net.Listener
	key      string

	mu    sync.Mutex
	codes map[string]time.Time // one-time codes and when they expire
}

// Listen opens a free port on this computer only.
func Listen(v Viewer) (*Server, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &Server{viewer: v, listener: l, key: rand.Text(), codes: map[string]time.Time{}}, nil
}

// CastURL returns an address that opens the casting page once.
func (s *Server) CastURL() string {
	code := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c, expires := range s.codes {
		if time.Now().After(expires) {
			delete(s.codes, c)
		}
	}
	s.codes[code] = time.Now().Add(codeLives)
	return "http://" + s.listener.Addr().String() + "/#" + code
}

func (s *Server) redeem(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	expires, ok := s.codes[code]
	delete(s.codes, code)
	return ok && time.Now().Before(expires)
}

// Serve answers requests until ctx ends.
func (s *Server) Serve(ctx context.Context) error {
	srv := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	err := srv.Serve(s.listener)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	asset := func(pattern, name, kind string) {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			b, err := assets.ReadFile(name)
			if err != nil {
				http.Error(w, "missing page", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(b)
		})
	}
	asset("/{$}", "cast.html", "text/html; charset=utf-8")
	asset("/cast.css", "cast.css", "text/css; charset=utf-8")
	asset("/cast.js", "cast.js", "text/javascript; charset=utf-8")
	mux.HandleFunc("POST /key", s.giveKey)
	mux.HandleFunc("GET /frame", s.frame)

	host := s.listener.Addr().String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A website can point its own name at 127.0.0.1. Answer to our address only.
		if r.Host != host {
			http.Error(w, "unknown address", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"connect-src 'self'; img-src blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) giveKey(w http.ResponseWriter, r *http.Request) {
	code, err := io.ReadAll(io.LimitReader(r.Body, 100))
	if err != nil || !s.redeem(string(code)) {
		http.Error(w, "This address has already been used.", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"key": s.key})
}

func (s *Server) frame(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(KeyHeader)), []byte(s.key)) != 1 {
		http.Error(w, "wrong key", http.StatusForbidden)
		return
	}
	after, err := strconv.Atoi(r.FormValue("after"))
	if err != nil {
		http.Error(w, "bad picture number", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), longPoll)
	defer cancel()
	u := s.viewer.Wait(ctx, after)
	switch {
	case u.Stopped:
		http.Error(w, "stopped", http.StatusGone)
	case u.Err != nil:
		http.Error(w, u.Err.Error(), http.StatusServiceUnavailable)
	case u.Picture == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Seq", strconv.Itoa(u.Seq))
		_, _ = w.Write(u.Picture)
	}
}
