// Package tablet talks to the tablet's Web API.
//
// The protocol was learned from github.com/sarraga/quaderno (GPL-3.0-or-later)
// and github.com/janten/dpt-rp1-py (MIT).
package tablet

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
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

// savedPairing is the form of q-cast's own pairing file.
type savedPairing struct {
	ClientID    string `json:"client_id"`
	Key         string `json:"key"`
	Certificate string `json:"certificate"`
}

// Store is where pairings are kept.
type Store struct {
	File    string // q-cast's own pairing
	ToolDir string // the pairing of the quaderno command-line tool, which is only read
}

// UserStore is the store of this user.
func UserStore() (Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return Store{}, err
	}
	s := Store{File: filepath.Join(base, "q-cast", "pairing.json"), ToolDir: os.Getenv("QUADERNO_CONFIG")}
	if s.ToolDir == "" {
		s.ToolDir = filepath.Join(base, "quaderno")
	}
	return s, nil
}

// Load returns the pairings to try, the app's own first. With none it returns
// ErrNotPaired.
func (s Store) Load() ([]*Pairing, error) {
	own, err := loadFile(s.File)
	tool, toolErr := loadTool(s.ToolDir)
	var found []*Pairing
	if err == nil {
		found = append(found, own)
	}
	if toolErr == nil {
		found = append(found, tool)
	}
	if found != nil {
		return found, nil
	}
	// A damaged pairing can't be repaired, so it counts as none.
	return nil, fmt.Errorf("%w (%v; %v)", ErrNotPaired, err, toolErr)
}

// Save replaces the app's own pairing in one step. Only this user can read it.
func (s Store) Save(p *Pairing) error {
	encode := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	b, err := json.MarshalIndent(savedPairing{
		ClientID:    p.ClientID,
		Key:         encode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(p.Key)),
		Certificate: encode("CERTIFICATE", p.Cert),
	}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.File)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pairing-*") // readable by this user only
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once it has been renamed
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.File)
}

func loadFile(path string) (*Pairing, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotPaired
	}
	if err != nil {
		return nil, err
	}
	var v savedPairing
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("%s isn't in JSON format", filepath.Base(path))
	}
	key, _ := pem.Decode([]byte(v.Key))
	cert, _ := pem.Decode([]byte(v.Certificate))
	if v.ClientID == "" || key == nil || cert == nil {
		return nil, fmt.Errorf("%s is incomplete", filepath.Base(path))
	}
	private, err := x509.ParsePKCS1PrivateKey(key.Bytes)
	if err != nil {
		return nil, fmt.Errorf("reading the pairing key: %w", err)
	}
	return &Pairing{ClientID: v.ClientID, Key: private, Cert: cert.Bytes}, nil
}

// loadTool reads a pairing made by the quaderno command-line tool.
func loadTool(dir string) (*Pairing, error) {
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
