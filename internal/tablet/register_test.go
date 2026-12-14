package tablet

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakePairing is the tablet's side of pairing. Steps, statuses and the code for a
// wrong PIN are as measured on a real tablet.
type fakePairing struct {
	*httptest.Server
	cert []byte

	mu      sync.Mutex
	steps   []string
	showing bool   // a PIN is on the screen
	pin     string // the right one
	closed  bool   // the PIN has left the screen, after a while or because of the user
	liar    bool   // doesn't know the PIN, but pretends to
	id      string // what was registered
	public  []byte
}

func newFakePairing(t *testing.T, cert []byte) *fakePairing {
	t.Helper()
	f := &fakePairing{pin: "123456", cert: cert}
	var (
		k                          sessionKeys
		n1, mac, yb, es, proof     []byte
		n2, ya, eHash, sum3, seal5 []byte
		sum5                       []byte
		x                          *big.Int
	)
	random := func() []byte { b := make([]byte, 16); _, _ = rand.Read(b); return b }
	mux := http.NewServeMux()
	on := func(pattern string, h func(m message) (message, bool)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			_, path, _ := strings.Cut(pattern, " ")
			f.steps = append(f.steps, path)
			var m message
			_ = json.NewDecoder(r.Body).Decode(&m)
			answer, ok := h(m)
			switch {
			case f.closed && path == "/register/ca":
				w.WriteHeader(403)
				fmt.Fprint(w, `{"error_code":"40305","message":"Application is closed."}`)
			case !ok:
				w.WriteHeader(403)
				fmt.Fprint(w, `{"error_code":"40301","message":"Bad parameters for registration process."}`)
			case answer.A == nil:
				w.WriteHeader(204)
			default:
				_ = json.NewEncoder(w).Encode(answer)
			}
		})
	}
	on("PUT /register/cleanup", func(message) (message, bool) {
		f.showing = false
		return message{}, true
	})
	on("POST /register/pin", func(message) (message, bool) {
		f.showing = true
		n1, mac, es = random(), random()[:6], random()
		x, _ = rand.Int(rand.Reader, prime)
		// As Java writes it: with a zero in front if the first bit is set.
		y := new(big.Int).Exp(big.NewInt(2), x, prime)
		yb = y.Bytes()
		if y.BitLen()%8 == 0 {
			yb = append([]byte{0}, yb...)
		}
		return message{A: n1, B: mac, C: yb}, true
	})
	on("POST /register/hash", func(m message) (message, bool) {
		n2, ya = m.B, m.D
		shared := new(big.Int).Exp(new(big.Int).SetBytes(ya), x, prime)
		keys, _ := pbkdf2.Key(sha256.New, string(shared.Bytes()), join(n1, mac, n2), 10000, 48)
		k = sessionKeys{auth: keys[:32], wrap: keys[32:]}
		if !bytes.Equal(m.E, k.sum(n1, mac, yb, n1, n2, mac, ya)) {
			return message{}, false
		}
		proof = k.sum([]byte(f.pin))
		if f.liar {
			proof = k.sum([]byte("no idea"))
		}
		eHash = k.sum(es, proof, yb, ya)
		sum3 = k.sum(n1, n2, mac, ya, m.E, n2, eHash)
		return message{A: n2, B: eHash, E: sum3}, true
	})
	on("POST /register/ca", func(m message) (message, bool) {
		rs, err := k.open(m.D)
		if err != nil || !bytes.Equal(m.E, k.sum(n2, eHash, sum3, n1, m.B, m.D)) {
			return message{}, false
		}
		if !f.liar && !bytes.Equal(m.B, k.sum(rs, proof, yb, ya)) {
			return message{}, false
		}
		seal5 = k.seal(join(es, f.cert))
		sum5 = k.sum(n1, m.B, m.D, m.E, n2, seal5)
		return message{A: n2, D: seal5, E: sum5}, true
	})
	on("POST /register", func(m message) (message, bool) {
		b, err := k.open(m.D)
		if err != nil || len(b) < 36 || !bytes.Equal(m.E, k.sum(n2, seal5, sum5, n1, m.D)) {
			return message{}, false
		}
		f.id, f.public = string(b[:36]), b[36:]
		return message{}, true
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *fakePairing) addr() string { return f.Listener.Addr().String() }

func typed(pin string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return pin, nil }
}

func TestPair(t *testing.T) {
	tab, _ := newFake(t)
	der := tab.Certificate().Raw
	for name, cert := range map[string][]byte{
		"DER": der, "PEM": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	} {
		f := newFakePairing(t, cert)
		p, err := Pair(t.Context(), f.addr(), func(context.Context) (string, error) {
			if !f.showing {
				t.Error("asked for a PIN that isn't shown")
			}
			return " 123456\n", nil
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		block, _ := pem.Decode(f.public)
		if block == nil || block.Type != "RSA PUBLIC KEY" {
			t.Fatalf("%s: the key was sent as %q", name, f.public)
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil || !p.Key.PublicKey.Equal(key) || f.id != p.ClientID || !bytes.Equal(p.Cert, der) {
			t.Errorf("%s: the two sides remember different things (%v)", name, err)
		}
		want := []string{"/register/cleanup", "/register/pin", "/register/hash", "/register/ca", "/register", "/register/cleanup"}
		if !slices.Equal(f.steps, want) {
			t.Errorf("%s: steps %v", name, f.steps)
		}
	}
}

func TestPairFailures(t *testing.T) {
	tab, _ := newFake(t)
	f := newFakePairing(t, tab.Certificate().Raw)
	check := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
		if f.id != "" {
			t.Errorf("%s: paired all the same", what)
		}
		if f.showing {
			t.Errorf("%s: the PIN stays on the screen", what)
		}
	}
	_, err := Pair(t.Context(), f.addr(), typed("654321"))
	check("wrong PIN", err, ErrWrongPIN)

	f.closed = true
	_, err = Pair(t.Context(), f.addr(), typed("123456"))
	check("PIN typed too late", err, ErrPINGone)
	f.closed = false

	ctx, cancel := context.WithCancel(t.Context())
	_, err = Pair(ctx, f.addr(), func(ctx context.Context) (string, error) {
		cancel() // the user gives up
		return "", ctx.Err()
	})
	check("given up", err, context.Canceled)

	f.liar = true
	_, err = Pair(t.Context(), f.addr(), typed("123456"))
	check("a tablet that doesn't know the PIN", err, errPairing)
	f.liar = false

	f.cert = []byte("not a certificate")
	if _, err = Pair(t.Context(), f.addr(), typed("123456")); err == nil || f.id != "" {
		t.Errorf("unreadable certificate: %v", err)
	}
}

func TestSealedDataIsChecked(t *testing.T) {
	k := sessionKeys{auth: make([]byte, 32), wrap: make([]byte, 16)}
	for n := range 40 {
		data := bytes.Repeat([]byte{7}, n)
		sealed := k.seal(data)
		if got, err := k.open(sealed); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%d bytes: %v, %v", n, got, err)
		}
		sealed[0] ^= 1
		if _, err := k.open(sealed); err == nil {
			t.Errorf("%d bytes: a change went unnoticed", n)
		}
		if _, err := k.open(sealed[:n]); err == nil {
			t.Errorf("%d bytes: a cut message was accepted", n)
		}
	}
}

func TestStore(t *testing.T) {
	_, p := newFake(t)
	dir := t.TempDir()
	s := Store{File: filepath.Join(dir, "q-cast", "pairing.json"), ToolDir: filepath.Join(dir, "quaderno")}
	if _, err := s.Load(); !errors.Is(err, ErrNotPaired) {
		t.Errorf("nothing saved: %v", err)
	}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(s.File); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the key: %v %v", info.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "q-cast", ".*")); left != nil {
		t.Errorf("left behind: %v", left)
	}
	got, err := s.Load()
	if err != nil || len(got) != 1 || got[0].ClientID != p.ClientID || !got[0].Key.Equal(p.Key) || !bytes.Equal(got[0].Cert, p.Cert) {
		t.Fatalf("loaded %v, %v", got, err)
	}

	// The tool's pairing comes second, and is used alone if ours is damaged.
	if err := os.Mkdir(s.ToolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"deviceid.dat":   []byte("tool\n"),
		"privatekey.dat": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(p.Key)}),
		"devicecert.bin": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.Cert}),
	} {
		if err := os.WriteFile(filepath.Join(s.ToolDir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Load(); err != nil || len(got) != 2 || got[1].ClientID != "tool" {
		t.Errorf("both: %v, %v", got, err)
	}
	for _, damaged := range []string{"", "{}", "not JSON"} {
		if err := os.WriteFile(s.File, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Load(); err != nil || len(got) != 1 || got[0].ClientID != "tool" {
			t.Errorf("damaged %q: %v, %v", damaged, got, err)
		}
	}
}
