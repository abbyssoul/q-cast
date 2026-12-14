package tablet

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// PairingPort is where the tablet takes pairing requests, over plain HTTP. The
// exchange protects itself with the PIN.
const PairingPort = "8080"

// ErrWrongPIN means the PIN wasn't the one on the tablet's screen.
var ErrWrongPIN = errors.New("wrong PIN")

// ErrPINGone means the tablet no longer shows the PIN. It closes it after a while.
var ErrPINGone = errors.New("the tablet has closed the PIN")

const (
	cleanupTimeout = 2 * time.Second
	maxPairAnswer  = 1 << 20
)

// prime is the 2048-bit group 14 of RFC 3526, which the tablet uses with generator 2.
var prime, _ = new(big.Int).SetString(""+
	"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74"+
	"020BBEA63B139B22514A08798E3404DDEF9519B3CD3A431B302B0A6DF25F1437"+
	"4FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED"+
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3DC2007CB8A163BF05"+
	"98DA48361C55D39A69163FA8FD24CF5F83655D23DCA3AD961C62F356208552BB"+
	"9ED529077096966D670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B"+
	"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9DE2BCBF695581718"+
	"3995497CEA956AE515D2261898FA051015728E5A8AACAA68FFFFFFFFFFFFFFFF", 16)

// message is one step of the exchange. What each field holds depends on the step.
type message struct {
	A []byte `json:"a,omitempty"`
	B []byte `json:"b,omitempty"`
	C []byte `json:"c,omitempty"`
	D []byte `json:"d,omitempty"`
	E []byte `json:"e,omitempty"`
}

// Pair makes the tablet at addr (its PairingPort) show a PIN, calls askPIN for it,
// and registers a new key. The tablet stops showing the PIN when Pair returns.
//
// Both sides prove that they know the PIN without sending it.
func Pair(ctx context.Context, addr string, askPIN func(context.Context) (string, error)) (*Pairing, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	// The label doesn't fit the format, but it is the one known to work.
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: public})
	id := newID()

	r := &registrar{http: &http.Client{
		Timeout: requestTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, addr)
			},
			DisableKeepAlives:  true,
			DisableCompression: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if err := r.cleanup(ctx); err != nil { // an earlier attempt may have been cut off
		return nil, err
	}
	defer func() {
		// Also when ctx has ended, so that the PIN doesn't stay on the screen.
		if err := r.cleanup(context.WithoutCancel(ctx)); err != nil {
			slog.Debug("ending the pairing", "error", err)
		}
	}()
	cert, err := r.register(ctx, append([]byte(id), publicPEM...), askPIN)
	if err != nil {
		return nil, err
	}
	return &Pairing{ClientID: id, Key: key, Cert: cert}, nil
}

// newID returns a random UUID.
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type registrar struct{ http *http.Client }

func (r *registrar) cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	return r.send(ctx, http.MethodPut, "/register/cleanup", nil, nil)
}

// register runs the exchange. identity is sent to the tablet, encrypted, and the
// tablet's certificate comes back.
func (r *registrar) register(ctx context.Context, identity []byte, askPIN func(context.Context) (string, error)) ([]byte, error) {
	var m1 message
	if err := r.send(ctx, http.MethodPost, "/register/pin", nil, &m1); err != nil {
		return nil, err
	}
	// theirs is used as it came: it may start with an extra zero byte, which counts.
	n1, mac, theirs := m1.A, m1.B, m1.C
	ours, shared, err := exchangeKeys(theirs)
	if err != nil {
		return nil, err
	}
	n2 := make([]byte, 16)
	_, _ = rand.Read(n2)
	keys, err := pbkdf2.Key(sha256.New, string(shared), join(n1, mac, n2), 10000, 48)
	if err != nil {
		return nil, err
	}
	k := sessionKeys{auth: keys[:32], wrap: keys[32:]}

	m2 := message{A: n1, B: n2, C: mac, D: ours, E: k.sum(n1, mac, theirs, n1, n2, mac, ours)}
	var m3 message
	if err := r.send(ctx, http.MethodPost, "/register/hash", &m2, &m3); err != nil {
		return nil, err
	}
	if !hmac.Equal(m3.A, n2) || !hmac.Equal(m3.E, k.sum(n1, n2, mac, ours, m2.E, n2, m3.B)) {
		return nil, errPairing
	}

	pin, err := askPIN(ctx)
	if err != nil {
		return nil, err
	}
	proof := k.sum([]byte(strings.TrimSpace(pin)))

	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	m4 := message{A: n1, B: k.sum(secret, proof, theirs, ours), D: k.seal(secret)}
	m4.E = k.sum(n2, m3.B, m3.E, n1, m4.B, m4.D)
	var m5 message
	if err := r.send(ctx, http.MethodPost, "/register/ca", &m4, &m5); err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusForbidden {
			switch se.Code {
			case "40301":
				return nil, ErrWrongPIN
			case "40305":
				return nil, ErrPINGone
			}
		}
		return nil, err
	}
	if !hmac.Equal(m5.A, n2) || !hmac.Equal(m5.E, k.sum(n1, m4.B, m4.D, m4.E, n2, m5.D)) {
		return nil, errPairing
	}
	plain, err := k.open(m5.D)
	if err != nil || len(plain) < 16 {
		return nil, errPairing
	}
	// The tablet's proof that it knows the PIN too.
	if !hmac.Equal(m3.B, k.sum(plain[:16], proof, theirs, ours)) {
		return nil, errPairing
	}
	cert, err := certificate(plain[16:])
	if err != nil {
		return nil, err
	}

	m6 := message{A: n1, D: k.seal(identity)}
	m6.E = k.sum(n2, m5.D, m5.E, n1, m6.D)
	return cert, r.send(ctx, http.MethodPost, "/register", &m6, nil)
}

var errPairing = errors.New("the tablet's pairing answer failed a check")

// certificate accepts both forms that tablets are known to send, and returns DER.
func certificate(b []byte) ([]byte, error) {
	if block, _ := pem.Decode(b); block != nil {
		b = block.Bytes
	}
	if _, err := x509.ParseCertificate(b); err != nil {
		return nil, fmt.Errorf("reading the tablet's certificate: %w", err)
	}
	return b, nil
}

// exchangeKeys answers the tablet's public value with ours and returns the secret
// both can now compute.
func exchangeKeys(theirs []byte) (ours, shared []byte, err error) {
	one := big.NewInt(1)
	peer := new(big.Int).SetBytes(theirs)
	if len(theirs) > 257 || peer.Cmp(one) <= 0 || peer.Cmp(new(big.Int).Sub(prime, one)) >= 0 {
		return nil, nil, errPairing
	}
	for {
		x, err := rand.Int(rand.Reader, prime)
		if err != nil {
			return nil, nil, err
		}
		y := new(big.Int).Exp(big.NewInt(2), x, prime)
		z := new(big.Int).Exp(peer, x, prime)
		// Shorter numbers could be written with or without leading zeros. Avoid them
		// rather than guess what the tablet does.
		if y.BitLen() > 2040 && z.BitLen() > 2040 {
			return append([]byte{0}, y.Bytes()...), z.Bytes(), nil
		}
	}
}

type sessionKeys struct{ auth, wrap []byte }

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func (k sessionKeys) sum(parts ...[]byte) []byte {
	h := hmac.New(sha256.New, k.auth)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// seal encrypts data with a check value. The random start value goes at the end.
func (k sessionKeys) seal(data []byte) []byte {
	plain := join(data, k.sum(data)[:8])
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(pad)}, pad)...)
	iv := make([]byte, aes.BlockSize)
	_, _ = rand.Read(iv)
	block, err := aes.NewCipher(k.wrap)
	if err != nil {
		panic(err) // the key always has 16 bytes
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(plain, plain)
	return append(plain, iv...)
}

// open reverses seal.
func (k sessionKeys) open(data []byte) ([]byte, error) {
	if len(data) < 2*aes.BlockSize || len(data)%aes.BlockSize != 0 {
		return nil, errPairing
	}
	end := len(data) - aes.BlockSize
	block, err := aes.NewCipher(k.wrap)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, end)
	cipher.NewCBCDecrypter(block, data[end:]).CryptBlocks(plain, data[:end])
	pad := int(plain[end-1])
	if pad < 1 || pad > aes.BlockSize || end-pad < 8 {
		return nil, errPairing
	}
	body, check := plain[:end-pad-8], plain[end-pad-8:end-pad]
	if !hmac.Equal(check, k.sum(body)[:8]) {
		return nil, errPairing
	}
	return body, nil
}

func (r *registrar) send(ctx context.Context, method, path string, body, answer *message) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://digitalpaper.local:"+PairingPort+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	res, err := r.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		slog.Debug("pairing", "step", path, "took", time.Since(start), "error", err)
		return err
	}
	defer res.Body.Close()
	slog.Debug("pairing", "step", path, "took", time.Since(start), "status", res.StatusCode)
	b, err := io.ReadAll(io.LimitReader(res.Body, maxPairAnswer))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return statusError(res.StatusCode, b)
	}
	if answer != nil && json.Unmarshal(b, answer) != nil {
		return errors.New("the tablet's pairing answer isn't understood")
	}
	return nil
}
