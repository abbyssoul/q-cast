package tablet

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrAsleep means the tablet is in standby and has no picture to give.
var ErrAsleep = errors.New("the tablet is asleep")

// ErrWrongTablet means the device that answered isn't the one that was paired.
var ErrWrongTablet = errors.New("this isn't the tablet that was paired, or its pairing has changed")

const (
	requestTimeout = 30 * time.Second
	maxAnswer      = 32 << 20
)

// StatusError is an error answer from the tablet.
type StatusError struct {
	Status  int
	Code    string `json:"error_code"`
	Message string `json:"message"`
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("the tablet refused the request (%d %s %s)", e.Status, e.Code, e.Message)
}

func statusError(status int, body []byte) error {
	se := &StatusError{}
	_ = json.Unmarshal(body, se) // without details the status alone has to do
	se.Status = status
	return se
}

// Client is a logged-in session.
//
// The tablet accepts one login at a time: a new one ends the one before. So the
// whole app shares a single Client. It is safe for concurrent use.
type Client struct {
	pairing *Pairing
	http    *http.Client
	files   *http.Client    // the same without a time limit, for transfers
	stall   time.Duration   // a download that receives nothing this long ends
	life    context.Context // ends on Close
	end     context.CancelFunc

	mu     sync.Mutex // held while logging in
	cookie string
	logins int
}

// dialer connects only to the paired tablet.
func dialer(p *Pairing) *tls.Dialer {
	return &tls.Dialer{Config: &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The certificate is self-signed. It must be exactly the one from pairing.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || !bytes.Equal(s.PeerCertificates[0].Raw, p.Cert) {
				return ErrWrongTablet
			}
			return nil
		},
	}}
}

// Check finds out whether the paired tablet answers at addr. Another device gives
// ErrWrongTablet. It doesn't log in, so it doesn't end anyone's session.
func Check(ctx context.Context, addr string, p *Pairing) error {
	c, err := dialer(p).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// Dial logs in to the tablet at addr.
func Dial(ctx context.Context, addr string, p *Pairing) (*Client, error) {
	dialer := dialer(p)
	life, end := context.WithCancel(context.Background())
	transport := &http.Transport{
		DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		DisableCompression: true,
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &Client{pairing: p, life: life, end: end, stall: stallTimeout,
		http:  &http.Client{Timeout: requestTimeout, Transport: transport, CheckRedirect: noRedirect},
		files: &http.Client{Transport: transport, CheckRedirect: noRedirect},
	}
	if err := c.login(ctx, 0); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Close ends the session, including requests under way. Without a cable they would
// otherwise wait for an answer until they time out.
func (c *Client) Close() {
	c.end()
	c.http.CloseIdleConnections()
}

// login starts a new session, unless another request has done so since the
// caller last looked (seen is the number of logins at that time).
func (c *Client) login(ctx context.Context, seen int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logins != seen {
		return nil
	}
	b, _, err := c.send(ctx, http.MethodGet, "/auth/nonce/"+url.PathEscape(c.pairing.ClientID), nil, "")
	if err != nil {
		return loginError(err)
	}
	var challenge struct{ Nonce string }
	if err := json.Unmarshal(b, &challenge); err != nil || challenge.Nonce == "" {
		return errors.New("the tablet's login answer isn't understood")
	}
	sum := sha256.Sum256([]byte(challenge.Nonce))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.pairing.Key, crypto.SHA256, sum[:])
	if err != nil {
		return err
	}
	_, header, err := c.send(ctx, http.MethodPut, "/auth", map[string]string{
		"client_id":    c.pairing.ClientID,
		"nonce_signed": base64.StdEncoding.EncodeToString(sig),
	}, "")
	if err != nil {
		return loginError(err)
	}
	// Copied as text: the cookie doesn't follow the format net/http expects.
	cookie, _, _ := strings.Cut(header.Get("Set-Cookie"), ";")
	if cookie == "" {
		return errors.New("the tablet accepted the login but sent no session")
	}
	c.cookie = cookie
	c.logins++
	return nil
}

// loginError turns a refusal into ErrNotPaired: the tablet forgot this computer.
func loginError(err error) error {
	var se *StatusError
	if errors.As(err, &se) && se.Status >= 400 && se.Status < 500 {
		return fmt.Errorf("%w (%v)", ErrNotPaired, err)
	}
	return err
}

func (c *Client) session() (cookie string, logins int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cookie, c.logins
}

// get reads path, logging in again once if the session has ended.
func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	return c.call(ctx, http.MethodGet, path, nil)
}

// call sends a request, logging in again once if the session has ended.
func (c *Client) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	cookie, logins := c.session()
	b, _, err := c.send(ctx, method, path, body, cookie)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		return b, err
	}
	if err := c.login(ctx, logins); err != nil {
		return nil, err
	}
	cookie, _ = c.session()
	b, _, err = c.send(ctx, method, path, body, cookie)
	return b, err
}

// stream sends a request and returns the answer unread, for transfers. It logs in
// again once if the session has ended. The caller closes the body, and ends ctx
// to give up.
func (c *Client) stream(ctx context.Context, method, path string, body []byte, kind string) (*http.Response, error) {
	for retried := false; ; retried = true {
		cookie, logins := c.session()
		res, err := c.open(ctx, method, path, body, kind, cookie)
		if err != nil {
			return nil, err
		}
		if res.StatusCode >= 200 && res.StatusCode <= 299 {
			return res, nil
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized || retried {
			return nil, statusError(res.StatusCode, b)
		}
		if err := c.login(ctx, logins); err != nil {
			return nil, err
		}
	}
}

// open sends a request without a time limit. It ends with ctx or Close.
func (c *Client) open(ctx context.Context, method, path string, body []byte, kind, cookie string) (*http.Response, error) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.life, cancel)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://digitalpaper.local:8443"+path, reader)
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := c.files.Do(req)
	if err != nil {
		stop()
		cancel()
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL can hold the client ID
		}
		return nil, err
	}
	res.Body = &closer{ReadCloser: res.Body, done: func() { stop(); cancel() }}
	return res, nil
}

// closer ends the request's context once the body is closed.
type closer struct {
	io.ReadCloser
	done func()
}

func (c *closer) Close() error {
	err := c.ReadCloser.Close()
	c.done()
	return err
}

func (c *Client) send(ctx context.Context, method, path string, body any, cookie string) ([]byte, http.Header, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.life, cancel)()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://digitalpaper.local:8443"+path, reader)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := c.http.Do(req)
	if err != nil {
		// Leave out the URL: it can hold the client ID, and errors get logged.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > maxAnswer {
		return nil, nil, errors.New("the tablet's answer is too large")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, nil, statusError(res.StatusCode, b)
	}
	return b, res.Header, nil
}

// Battery returns the charge in percent.
func (c *Client) Battery(ctx context.Context) (int, error) {
	b, err := c.get(ctx, "/system/status/battery")
	if err != nil {
		return 0, err
	}
	var v struct{ Level string }
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, errors.New("the tablet's battery answer isn't understood")
	}
	return strconv.Atoi(v.Level)
}

// Screenshot returns the tablet's screen as a JPEG, or ErrAsleep.
func (c *Client) Screenshot(ctx context.Context) ([]byte, error) {
	b, err := c.get(ctx, "/system/controls/screen_shot2?format=jpeg")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}) {
		return nil, errors.New("the tablet's screenshot isn't a JPEG image")
	}
	if black(b) {
		return nil, ErrAsleep
	}
	return b, nil
}

// black recognises what a tablet in standby sends: a picture that is black all over.
func black(picture []byte) bool {
	// Measured: 16 kB when asleep, about 300 kB for a page. Looking only at small
	// pictures avoids decoding every one while casting.
	if len(picture) > 64<<10 {
		return false
	}
	img, err := jpeg.Decode(bytes.NewReader(picture))
	if err != nil {
		return false
	}
	r := img.Bounds()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if red, green, blue, _ := img.At(x, y).RGBA(); red|green|blue > 0x0fff {
				return false
			}
		}
	}
	return true
}
