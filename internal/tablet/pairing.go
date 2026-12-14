// Package tablet talks to the tablet's Web API.
//
// The protocol was learned from github.com/sarraga/quaderno (GPL-3.0-or-later)
// and github.com/janten/dpt-rp1-py (MIT).
package tablet

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotPaired means there is no usable pairing with this tablet.
var ErrNotPaired = errors.New("the tablet isn't paired with this computer")

// Pairing is what the computer and the tablet agreed on when they were paired.
type Pairing struct {
	ClientID string
	Key      *rsa.PrivateKey
	Cert     []byte // the tablet's certificate, DER
}

// PairingDir is where the quaderno command-line tool keeps its pairing.
func PairingDir() (string, error) {
	if dir := os.Getenv("QUADERNO_CONFIG"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "quaderno"), err
}

// LoadPairing reads a pairing made by the quaderno command-line tool.
func LoadPairing(dir string) (*Pairing, error) {
	id, err := os.ReadFile(filepath.Join(dir, "deviceid.dat"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotPaired
	}
	if err != nil {
		return nil, err
	}
	keyDER, err := readPEM(filepath.Join(dir, "privatekey.dat"))
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS1PrivateKey(keyDER)
	if err != nil {
		return nil, fmt.Errorf("reading the pairing key: %w", err)
	}
	cert, err := readPEM(filepath.Join(dir, "devicecert.bin"))
	if err != nil {
		return nil, err
	}
	return &Pairing{ClientID: strings.TrimSpace(string(id)), Key: key, Cert: cert}, nil
}

func readPEM(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotPaired // an incomplete pairing can't be used either
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("%s isn't in PEM format", filepath.Base(path))
	}
	return block.Bytes, nil
}
