package tabletmenu

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	verifyTime = 5 * time.Second // the tablet waits up to 30 s, showing that it is busy
	repeatGap  = 2 * time.Second // a second tap within this time does nothing more
	maxBody    = 4 << 10         // the tablet sends about 150 bytes
)

// bell is the port the tablet rings. The request is plain HTTP on the local
// network, so anyone there may copy it. It is only a doorbell: it carries nothing
// that is trusted, it is acted on only if the paired tablet answers at the address
// it came from, and the most it can do is start or stop casting.
type bell struct {
	addr     netip.Addr
	listener net.Listener
	server   *http.Server
	m        *Menu
	busy     chan struct{} // one request at a time

	mu   sync.Mutex
	last map[Action]time.Time
}

func serve(l net.Listener, addr netip.Addr, m *Menu) *bell {
	b := &bell{addr: addr, listener: l, m: m, busy: make(chan struct{}, 1), last: map[Action]time.Time{}}
	b.server = &http.Server{
		Handler:           b,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	go func() {
		if err := b.server.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			slog.Warn("the port for the tablet's menu closed", "error", err)
		}
	}()
	return b
}

// close closes the port at once. The server alone would leave it open if it
// hadn't started serving yet.
func (b *bell) close() {
	_ = b.server.Close()
	_ = b.listener.Close()
}

func (b *bell) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	act, ok := b.action(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxBody)) // it names a document; ignored
	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), verifyTime)
	defer cancel()
	if !b.m.verify(ctx, from.Addr().Unmap()) {
		slog.Warn("a request for the tablet's menu didn't come from the paired tablet")
		http.Error(w, "", http.StatusForbidden)
		return
	}
	b.mu.Lock()
	repeat := time.Since(b.last[act]) < repeatGap
	b.last[act] = time.Now()
	b.mu.Unlock()
	if !repeat {
		slog.Info("asked on the tablet", "action", act)
		b.m.act(act)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, "{}")
}

// action reads the request's address. Anything but ours with the secret is unknown.
func (b *bell) action(r *http.Request) (Action, bool) {
	if r.Method != http.MethodPost {
		return "", false
	}
	b.m.mu.Lock()
	secret := b.m.st.Secret
	b.m.mu.Unlock()
	rest, ok := strings.CutPrefix(r.URL.Path, "/q-cast/")
	if !ok {
		return "", false
	}
	key, name, ok := strings.Cut(rest, "/")
	if !ok || secret == "" || subtle.ConstantTimeCompare([]byte(key), []byte(secret)) != 1 {
		return "", false
	}
	switch a := Action(name); a {
	case Start, Stop:
		return a, true
	}
	return "", false
}
