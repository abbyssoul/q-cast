package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func readPEM(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, fmt.Errorf("%s is not PEM", path)
	}
	return p.Bytes, nil
}

// shot logs in with the pairing made by the Python tool and times screenshots.
func shot([]string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".config/quaderno")
	id, err := os.ReadFile(dir + "/deviceid.dat")
	if err != nil {
		return err
	}
	der, err := readPEM(dir + "/privatekey.dat")
	if err != nil {
		return err
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		return err
	}
	pin, err := readPEM(dir + "/devicecert.bin")
	if err != nil {
		return err
	}
	t, err := findTablet()
	if err != nil {
		return err
	}
	if t.product != "1657" || t.iface == "" {
		return errors.New("tablet is not in network mode: run `quaderno addr` first")
	}
	addr, err := address(t.serial)
	if err != nil {
		return err
	}
	target := net.JoinHostPort(addr+"%"+t.iface, "8443")
	start := time.Now()
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialTLSContext: (&tls.Dialer{Config: &tls.Config{
			InsecureSkipVerify: true, // replaced by the exact comparison below
			VerifyConnection: func(s tls.ConnectionState) error {
				if len(s.PeerCertificates) == 0 || !bytes.Equal(s.PeerCertificates[0].Raw, pin) {
					return errors.New("not the paired tablet's certificate")
				}
				return nil
			}}}).DialContext,
		DisableCompression: true,
	}}
	cookie := ""
	call := func(method, path string, body any) ([]byte, error) {
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, "https://tablet"+path, rd)
		if err != nil {
			return nil, err
		}
		req.URL.Host = target
		req.Host = "digitalpaper.local:8443"
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		// The tablet's cookie isn't parsed reliably by net/http, so copy it as text.
		if c := res.Header.Get("Set-Cookie"); c != "" {
			cookie, _, _ = strings.Cut(c, ";")
		}
		out, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
		if err == nil && res.StatusCode >= 300 {
			err = fmt.Errorf("%s %s: HTTP %d %s", method, strings.Split(path, "/")[1], res.StatusCode, out)
		}
		return out, err
	}
	clientID := strings.TrimSpace(string(id))
	b, err := call("GET", "/auth/nonce/"+clientID, nil)
	if err != nil {
		return err
	}
	var n struct{ Nonce string }
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(n.Nonce))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return err
	}
	if _, err := call("PUT", "/auth", map[string]string{"client_id": clientID,
		"nonce_signed": base64.StdEncoding.EncodeToString(sig)}); err != nil {
		return err
	}
	fmt.Println("login OK in", time.Since(start).Round(time.Millisecond))
	if b, err = call("GET", "/system/status/battery", nil); err != nil {
		return err
	}
	fmt.Printf("battery %s\n", b)
	if b, err = call("GET", "/system/configs/mtp", nil); err == nil {
		fmt.Printf("mtp setting %s\n", b)
	} else {
		fmt.Println("mtp setting:", err)
	}
	var times []time.Duration
	for range 10 {
		s := time.Now()
		if b, err = call("GET", "/system/controls/screen_shot2?format=jpeg", nil); err != nil {
			return err
		}
		times = append(times, time.Since(s))
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return err
	}
	slices.Sort(times)
	fmt.Printf("screenshot OK: %s %dx%d, median %v\n", kind, cfg.Width, cfg.Height, times[5].Round(time.Millisecond))
	return nil
}
