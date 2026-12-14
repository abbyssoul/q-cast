package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/abbyssoul/q-cast/internal/cast"
)

type viewer struct{ next cast.Update }

func (v *viewer) Wait(context.Context, int) cast.Update { return v.next }

func serve(t *testing.T) (*Server, *viewer, string) {
	t.Helper()
	v := &viewer{}
	s, err := Listen(v)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return s, v, "http://" + s.listener.Addr().String()
}

func ask(t *testing.T, method, url, body string, header ...string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1]
		} else {
			req.Header.Set(header[i], header[i+1])
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(b)
}

func TestKey(t *testing.T) {
	s, v, base := serve(t)
	v.next = cast.Update{Seq: 7, Picture: []byte("jpeg")}
	address, code, _ := strings.Cut(s.CastURL(), "#")
	if address != base+"/" || strings.Contains(address, s.key) || code == s.key {
		t.Fatalf("the address gives away the key or is wrong: %s", address)
	}
	status, _, body := ask(t, "POST", base+"/key", code)
	var got struct{ Key string }
	if err := json.Unmarshal([]byte(body), &got); status != 200 || err != nil {
		t.Fatalf("%d %s", status, body)
	}
	if status, _, _ := ask(t, "POST", base+"/key", code); status != 403 {
		t.Errorf("the code worked twice: %d", status)
	}
	if status, _, _ := ask(t, "POST", base+"/key", "guess"); status != 403 {
		t.Errorf("a guess was accepted: %d", status)
	}
	if status, h, body := ask(t, "GET", base+"/frame?after=0", "", KeyHeader, got.Key); status != 200 ||
		body != "jpeg" || h.Get("X-Seq") != "7" || h.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("frame: %d %v %s", status, h, body)
	}
	for _, key := range []string{"", "wrong"} {
		if status, _, body := ask(t, "GET", base+"/frame?after=0", "", KeyHeader, key); status != 403 || body == "jpeg" {
			t.Errorf("key %q: %d", key, status)
		}
	}
	if status, _, _ := ask(t, "GET", base+"/frame?after=0", "", KeyHeader, got.Key, "Host", "evil.example"); status != 403 {
		t.Errorf("foreign name: %d", status)
	}
}

func TestAnswers(t *testing.T) {
	s, v, base := serve(t)
	for _, c := range []struct {
		next cast.Update
		want int
	}{
		{cast.Update{}, 204},
		{cast.Update{Stopped: true}, 410},
		{cast.Update{Err: errors.New("unplugged")}, 503},
	} {
		v.next = c.next
		if status, _, _ := ask(t, "GET", base+"/frame?after=0", "", KeyHeader, s.key); status != c.want {
			t.Errorf("%+v: got %d, want %d", c.next, status, c.want)
		}
	}
	for path, want := range map[string]int{"/": 200, "/cast.js": 200, "/cast.css": 200, "/nothing": 404, "/frame": 403} {
		if status, _, _ := ask(t, "GET", base+path, ""); status != want {
			t.Errorf("%s: got %d, want %d", path, status, want)
		}
	}
}
