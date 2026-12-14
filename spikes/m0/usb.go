package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type usbTablet struct{ dir, product, serial, iface, node string }

func readTrim(p string) string { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) }

func findTablet() (usbTablet, error) {
	dirs, _ := filepath.Glob("/sys/bus/usb/devices/*")
	for _, d := range dirs {
		if readTrim(d+"/idVendor") != "04c5" {
			continue
		}
		p := readTrim(d + "/idProduct")
		if p != "1656" && p != "1657" {
			continue
		}
		t := usbTablet{dir: d, product: p, serial: readTrim(d + "/serial")}
		if n, _ := filepath.Glob(d + "/*:*/net/*"); len(n) > 0 {
			t.iface = filepath.Base(n[0])
		}
		bus, _ := strconv.Atoi(readTrim(d + "/busnum"))
		dev, _ := strconv.Atoi(readTrim(d + "/devnum"))
		t.node = fmt.Sprintf("/dev/bus/usb/%03d/%03d", bus, dev)
		return t, nil
	}
	return usbTablet{}, errors.New("no tablet on USB")
}

// address derives the tablet's IPv6 link-local address from its serial number.
func address(serial string) (string, error) {
	n, err := strconv.ParseUint("1"+serial, 10, 64)
	if err != nil {
		return "", err
	}
	_, v := bits.Mul64(n, 0x9E37FFFFFFFC0001)
	v &= 0xFCFFFFFFFFFFFFFF
	h := fmt.Sprintf("%012x", v>>16)
	h = h[:6] + "fffe" + h[6:]
	return "fe80::" + h[:4] + ":" + h[4:8] + ":" + h[8:12] + ":" + h[12:], nil
}

// usbReset checks whether a software reset returns the tablet to file transfer mode.
func usbReset([]string) error {
	t, err := findTablet()
	if err != nil {
		return err
	}
	fmt.Println("before: product", t.product)
	f, err := os.OpenFile(t.node, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	const usbdevfsReset = 0x5514 // _IO('U', 20)
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), usbdevfsReset, 0)
	f.Close()
	if e != 0 {
		fmt.Println("reset ioctl:", e)
	}
	last := ""
	for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(100 * time.Millisecond) {
		now := "absent"
		if t, err := findTablet(); err == nil {
			now = t.product
		}
		if now != last {
			fmt.Printf("%5.1fs product %s\n", time.Since(start).Seconds(), now)
			last = now
		}
	}
	return nil
}

// hotplug prints udev's USB events for the tablet, without special permissions.
func hotplug(args []string) error {
	limit := 60 * time.Second
	if len(args) > 0 {
		d, err := time.ParseDuration(args[0])
		if err != nil {
			return err
		}
		limit = d
	}
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, 15)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	// Group 2 carries udev's events, sent after its rules (permissions, names) ran.
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: 2}); err != nil {
		return err
	}
	fmt.Println("listening for", limit)
	end, buf, start := time.Now().Add(limit), make([]byte, 65536), time.Now()
	for time.Now().Before(end) {
		tv := syscall.NsecToTimeval(int64(500 * time.Millisecond))
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
			return err
		}
		n, from, err := syscall.Recvfrom(fd, buf, 0)
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		_ = from
		p := parseUdev(buf[:n])
		id := p["PRODUCT"] // vendor/product/revision; the only ID left on "remove"
		if p["SUBSYSTEM"] == "usb" && p["DEVTYPE"] == "usb_device" && strings.HasPrefix(id, "4c5/") {
			fmt.Printf("%s +%.1fs %-6s %s\n", time.Now().Format("15:04:05.000"), time.Since(start).Seconds(), p["ACTION"], id)
		}
	}
	return nil
}

// parseUdev reads a libudev monitor message: a fixed header, then KEY=value strings.
func parseUdev(m []byte) map[string]string {
	out := map[string]string{}
	if len(m) < 24 || !bytes.HasPrefix(m, []byte("libudev\x00")) {
		return out
	}
	off, size := int(binary.NativeEndian.Uint32(m[16:])), int(binary.NativeEndian.Uint32(m[20:]))
	if off < 0 || size < 0 || off+size > len(m) {
		return out
	}
	for _, kv := range bytes.Split(m[off:off+size], []byte{0}) {
		if k, v, ok := strings.Cut(string(kv), "="); ok {
			out[k] = v
		}
	}
	return out
}
