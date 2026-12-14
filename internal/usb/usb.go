// Package usb finds the tablet on USB and brings up its network link.
//
// The tablet starts as a serial port (product 1656). A short command written to
// that port makes it reappear with a network interface (product 1657).
package usb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/bits"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	vendor         = "04c5"
	productSerial  = "1656"
	productNetwork = "1657"

	httpsPort = "8443"
)

var (
	// ErrAbsent means no tablet is plugged in.
	ErrAbsent = errors.New("no tablet on USB")
	// ErrPermission means this user may not open the tablet's serial port.
	ErrPermission = errors.New("no permission to use the tablet's USB port")
	// ErrNoAnswer means the tablet is plugged in but can't be reached.
	ErrNoAnswer = errors.New("the tablet doesn't answer over USB")
)

// switchToNetwork makes the tablet reappear as a CDC-ECM network interface.
var switchToNetwork = []byte{1, 0, 0, 1, 0, 0, 0, 1, 1, 4}

// Device is a tablet as the kernel currently lists it.
type Device struct {
	ID      string // changes every time the tablet is plugged in or changes mode
	Network bool   // in network mode
	serial  string
	iface   string // network interface, once there is one
	tty     string // serial port, once there is one
}

// Bus reads USB devices from sysfs.
type Bus struct {
	Sysfs string // normally /sys
	Dev   string // normally /dev
}

// System is the bus of this computer.
var System = Bus{Sysfs: "/sys", Dev: "/dev"}

func read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// child names the first tty or net entry below any of the device's interfaces.
func child(dir, kind string) string {
	found, _ := filepath.Glob(filepath.Join(dir, "*:*", kind, "*"))
	if len(found) == 0 {
		return ""
	}
	return filepath.Base(found[0])
}

// Find returns the tablet, or ErrAbsent.
func (b Bus) Find() (Device, error) {
	dirs, _ := filepath.Glob(filepath.Join(b.Sysfs, "bus/usb/devices/*"))
	for _, dir := range dirs {
		if read(dir+"/idVendor") != vendor {
			continue
		}
		product := read(dir + "/idProduct")
		if product != productSerial && product != productNetwork {
			continue
		}
		return Device{
			ID:      read(dir+"/busnum") + "/" + read(dir+"/devnum"),
			Network: product == productNetwork,
			serial:  read(dir + "/serial"),
			iface:   child(dir, "net"),
			tty:     child(dir, "tty"),
		}, nil
	}
	return Device{}, ErrAbsent
}

// linkLocal derives the tablet's IPv6 link-local address from its serial number.
func linkLocal(serial string) (string, error) {
	n, err := strconv.ParseUint("1"+serial, 10, 64)
	if err != nil {
		return "", errors.New("the tablet's serial number isn't in the expected form")
	}
	_, v := bits.Mul64(n, 0x9E37FFFFFFFC0001)
	v &= 0xFCFFFFFFFFFFFFFF
	h := fmt.Sprintf("%012x", v>>16)
	h = h[:6] + "fffe" + h[6:]
	return "fe80::" + h[:4] + ":" + h[4:8] + ":" + h[8:12] + ":" + h[12:], nil
}

// trySwitch sends the command, giving up after a while: a write to a tablet in
// standby can block for longer than anyone wants to wait.
func trySwitch(ctx context.Context, path string) error {
	done := make(chan error, 1)
	go func() { done <- sendSwitch(path) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(resendEvery):
		return nil // still being sent; the tablet may act on it later
	}
}

func sendSwitch(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fd := int(f.Fd())
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return err
	}
	t.Iflag, t.Oflag, t.Lflag = 0, 0, 0
	t.Cflag = unix.CS8 | unix.CREAD | unix.CLOCAL | unix.B9600
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, t); err != nil {
		return err
	}
	if _, err := f.Write(switchToNetwork); err != nil {
		return err
	}
	return unix.IoctlSetInt(fd, unix.TCSBRK, 1) // wait until it is sent
}

const (
	connectTimeout = 20 * time.Second
	resendEvery    = time.Second            // the tablet may ignore the first command
	dialTimeout    = 400 * time.Millisecond // an answer over USB takes a few; lost packets are retried sooner this way
	permissionWait = 2 * time.Second        // udev sets permissions just after the port appears
	pollEvery      = 100 * time.Millisecond
)

// Connect switches the tablet to network mode if needed, waits until it answers,
// and returns its address for net.Dial.
func (b Bus) Connect(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, connectTimeout, ErrNoAnswer)
	defer cancel()
	var (
		last                   Device
		lastSent, refusedSince time.Time
	)
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		d, err := b.Find() // absent for a moment while changing mode
		if err == nil && d != last {
			slog.Debug("usb", "id", d.ID, "network", d.Network, "port", d.tty != "", "interface", d.iface)
			if d.ID != last.ID {
				lastSent = time.Time{} // what was sent before went to a port that is gone
			}
			last = d
		}
		switch {
		case err != nil:
		case !d.Network && d.tty != "" && time.Since(lastSent) >= resendEvery:
			err := trySwitch(ctx, filepath.Join(b.Dev, d.tty))
			switch {
			case err == nil:
				slog.Debug("asked the tablet for network mode")
				lastSent = time.Now()
			case errors.Is(err, fs.ErrPermission):
				if refusedSince.IsZero() {
					refusedSince = time.Now()
				}
				if time.Since(refusedSince) > permissionWait {
					return "", ErrPermission
				}
			}
		case d.Network && d.iface != "":
			ip, err := linkLocal(d.serial)
			if err != nil {
				return "", err
			}
			addr := net.JoinHostPort(ip+"%"+d.iface, httpsPort)
			dialer := net.Dialer{Timeout: dialTimeout}
			if c, err := dialer.DialContext(ctx, "tcp", addr); err == nil {
				c.Close()
				slog.Debug("the tablet answers")
				return addr, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", context.Cause(ctx)
		case <-tick.C:
		}
	}
}
