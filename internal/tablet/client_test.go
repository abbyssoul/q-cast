package tablet

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakeTablet behaves as measured on a real one: a login ends the one before.
type fakeTablet struct {
	*httptest.Server
	key *rsa.PrivateKey

	mu      sync.Mutex
	session string
	logins  int
	screen  []byte
	unknown bool              // has forgotten the computer
	docs    []string          // document IDs in listing order
	attrs   map[string][]byte // attribute of each document as last written
	viewing string
	files   fakeFiles
}

func newFake(t *testing.T) (*fakeTablet, *Pairing) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTablet{key: key, screen: []byte{0xff, 0xd8, 0xff, 1}}
	mux := http.NewServeMux()
	refuse := func(w http.ResponseWriter, status int, code string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error_code":%q,"message":"no"}`, code)
	}
	mux.HandleFunc("GET /auth/nonce/{id}", func(w http.ResponseWriter, r *http.Request) {
		if f.unknown || r.PathValue("id") != "me" {
			refuse(w, 404, "40401")
			return
		}
		fmt.Fprint(w, `{"nonce":"abc"}`)
	})
	mux.HandleFunc("PUT /auth", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Signed string `json:"nonce_signed"`
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		sig, _ := base64.StdEncoding.DecodeString(v.Signed)
		sum := sha256.Sum256([]byte("abc"))
		if rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
			refuse(w, 401, "40100")
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.logins++
		f.session = fmt.Sprintf("Credentials=s%d==", f.logins)
		w.Header().Set("Set-Cookie", f.session+"; Path=/; Secure")
		w.WriteHeader(204)
	})
	private := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			ok := f.session != "" && r.Header.Get("Cookie") == f.session
			f.mu.Unlock()
			if !ok {
				refuse(w, 401, "40100")
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /system/status/battery", private(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"level":"92","status":"charging"}`)
	}))
	mux.HandleFunc("GET /system/controls/screen_shot2", private(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(f.screen)
	}))
	mux.HandleFunc("GET /documents2", private(f.list))
	mux.HandleFunc("GET /documents/{id}/attribute", private(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a, ok := f.attrs[r.PathValue("id")]
		if !ok {
			refuse(w, 404, "40401")
			return
		}
		_, _ = w.Write(a)
	}))
	mux.HandleFunc("PUT /documents/{id}/attribute", private(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.attrs[r.PathValue("id")]; !ok {
			refuse(w, 404, "40401")
			return
		}
		var a struct {
			Entries    []json.RawMessage `json:"action_entry"`
			Performers []json.RawMessage `json:"action_performer"`
		}
		b, _ := io.ReadAll(r.Body)
		if json.Unmarshal(b, &a) != nil || a.Entries == nil || a.Performers == nil {
			refuse(w, 400, "40001")
			return
		}
		// The whole attribute is replaced: what isn't sent is gone.
		f.attrs[r.PathValue("id")], _ = json.Marshal(a)
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET /viewer/status/current_viewing", private(func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.viewing == "" {
			fmt.Fprint(w, `{"views":[]}`)
			return
		}
		fmt.Fprintf(w, `{"views":[{"entry_id":%q,"current_page":"1"}]}`, f.viewing)
	}))
	f.serveFiles(mux, private, refuse)
	f.Server = httptest.NewTLSServer(mux)
	t.Cleanup(f.Close)
	return f, &Pairing{ClientID: "me", Key: key, Cert: f.Certificate().Raw}
}

// list pages through the documents as the tablet does.
func (f *fakeTablet) list(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("entry_type") == "all" {
		f.listAll(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	offset, _ := strconv.Atoi(r.FormValue("offset"))
	limit, _ := strconv.Atoi(r.FormValue("limit"))
	var page []map[string]string
	for i := offset; i < len(f.docs) && i < offset+limit; i++ {
		page = append(page, map[string]string{"entry_id": f.docs[i], "reading_date": fmt.Sprintf("2026-12-%02dT10:00:00+1100", 1+i%28)})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"entry_list": page, "count": len(f.docs)})
}

// add puts documents on the fake, without menu entries.
func (f *fakeTablet) add(ids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attrs == nil {
		f.attrs = map[string][]byte{}
	}
	for _, id := range ids {
		f.docs = append(f.docs, id)
		f.attrs[id] = []byte(`{"action_entry":[],"action_performer":[]}`)
	}
}

func (f *fakeTablet) addr() string { return f.Listener.Addr().String() }

func TestSession(t *testing.T) {
	f, p := newFake(t)
	c, err := Dial(t.Context(), f.addr(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if level, err := c.Battery(t.Context()); err != nil || level != 92 {
		t.Errorf("battery: %d, %v", level, err)
	}
	if b, err := c.Screenshot(t.Context()); err != nil || string(b) != string(f.screen) {
		t.Errorf("screenshot: %v, %v", b, err)
	}
	picture := image.NewGray(image.Rect(0, 0, 64, 64))
	encode := func() []byte {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, picture, nil); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	f.screen = encode()
	if _, err := c.Screenshot(t.Context()); !errors.Is(err, ErrAsleep) {
		t.Errorf("black picture: %v", err)
	}
	for x := range 64 {
		picture.SetGray(x, 10, color.Gray{Y: 255})
	}
	f.screen = encode()
	if _, err := c.Screenshot(t.Context()); err != nil {
		t.Errorf("dark picture with a line: %v", err)
	}
	f.screen = []byte("oops")
	if _, err := c.Screenshot(t.Context()); err == nil {
		t.Error("something that isn't a picture was accepted")
	}
}

func TestEndedSessionIsRenewedOnce(t *testing.T) {
	f, p := newFake(t)
	c, err := Dial(t.Context(), f.addr(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	f.mu.Lock()
	f.session = "someone else"
	f.mu.Unlock()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := c.Battery(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if f.logins != 2 {
		t.Errorf("%d logins, want 2: requests must share one renewal", f.logins)
	}
}

func TestCloseEndsRequests(t *testing.T) {
	f, p := newFake(t)
	c, err := Dial(t.Context(), f.addr(), p)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock() // the tablet stops answering, as when the cable is pulled
	done := make(chan error)
	go func() {
		_, err := c.Battery(t.Context())
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	c.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("got an answer from nowhere")
		}
	case <-time.After(5 * time.Second):
		t.Error("the request outlived the session")
	}
	f.mu.Unlock()
}

func TestRefusals(t *testing.T) {
	f, p := newFake(t)
	other, _ := newFake(t)
	wrongCert := *p
	wrongCert.Cert = []byte("another tablet")
	if _, err := Dial(t.Context(), f.addr(), &wrongCert); !errors.Is(err, ErrWrongTablet) {
		t.Errorf("wrong certificate: %v", err)
	}
	if f.logins != 0 {
		t.Error("logged in to a tablet that wasn't checked")
	}
	wrongKey := *p
	wrongKey.Key = other.key
	if _, err := Dial(t.Context(), f.addr(), &wrongKey); !errors.Is(err, ErrNotPaired) {
		t.Errorf("wrong key: %v", err)
	}
	f.unknown = true
	if _, err := Dial(t.Context(), f.addr(), p); !errors.Is(err, ErrNotPaired) {
		t.Errorf("forgotten computer: %v", err)
	}
	f.Server.Close()
	if _, err := Dial(t.Context(), f.addr(), p); err == nil || errors.Is(err, ErrNotPaired) {
		t.Errorf("no tablet: %v", err)
	}
}

func TestLoadTool(t *testing.T) {
	f, p := newFake(t)
	dir := t.TempDir()
	if _, err := loadTool(dir); !errors.Is(err, ErrNotPaired) {
		t.Errorf("empty directory: %v", err)
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("deviceid.dat", []byte("me\n"))
	if _, err := loadTool(dir); !errors.Is(err, ErrNotPaired) {
		t.Errorf("incomplete pairing: %v", err)
	}
	write("privatekey.dat", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(p.Key)}))
	write("devicecert.bin", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.Cert}))
	loaded, err := loadTool(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Dial(t.Context(), f.addr(), loaded)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}
