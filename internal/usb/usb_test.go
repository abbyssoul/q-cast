package usb

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The expected value comes from the Python implementation, for a made-up serial number.
func TestLinkLocal(t *testing.T) {
	got, err := linkLocal("123456789012345")
	if want := "fe80::985f:52ff:fe75:acf0"; err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
	if _, err := linkLocal("not a number"); err == nil {
		t.Error("a malformed serial number was accepted")
	}
}

func fakeBus(t *testing.T, files map[string]string) Bus {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, "bus/usb/devices", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Bus{Sysfs: root, Dev: root}
}

func TestFind(t *testing.T) {
	b := fakeBus(t, map[string]string{
		"1-1/idVendor": "8087", "1-1/idProduct": "0033",
		"3-9/idVendor": "04c5", "3-9/idProduct": "1657", "3-9/serial": "123",
		"3-9/busnum": "3", "3-9/devnum": "31",
		"3-9/3-9:1.0/net/usb0/flags": "x",
	})
	d, err := b.Find()
	if err != nil || d != (Device{ID: "3/31", Network: true, serial: "123", iface: "usb0"}) {
		t.Errorf("got %+v, %v", d, err)
	}
	other := fakeBus(t, map[string]string{"1-1/idVendor": "04c5", "1-1/idProduct": "ffff"})
	if _, err := other.Find(); !errors.Is(err, ErrAbsent) {
		t.Errorf("another Fujitsu device was taken for a tablet: %v", err)
	}
}

func TestConnectStopsWhenAsked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := fakeBus(t, nil).Connect(ctx); err == nil {
		t.Error("connected to nothing")
	}
}

func event(props string) []byte {
	b := make([]byte, 40)
	copy(b, "libudev\x00")
	binary.NativeEndian.PutUint32(b[16:], 40)
	binary.NativeEndian.PutUint32(b[20:], uint32(len(props)))
	return append(b, props...)
}

func TestEvents(t *testing.T) {
	for _, c := range []struct {
		name string
		msg  []byte
		want bool
	}{
		{"tablet", event("ACTION=remove\x00SUBSYSTEM=usb\x00PRODUCT=4c5/1657/100\x00"), true},
		{"other device", event("SUBSYSTEM=usb\x00PRODUCT=8087/33/0\x00"), false},
		{"longer vendor", event("SUBSYSTEM=usb\x00PRODUCT=4c51/1657/100\x00"), false},
		{"other subsystem", event("SUBSYSTEM=net\x00PRODUCT=4c5/1657/100\x00"), false},
		{"cut short", event("SUBSYSTEM=usb\x00PRODUCT=4c5/1657/100\x00")[:50], false},
		{"garbage", []byte("libudev"), false},
		{"empty", nil, false},
	} {
		if got := isTablet(parseEvent(c.msg)); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
