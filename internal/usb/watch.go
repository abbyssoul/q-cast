package usb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"

	"golang.org/x/sys/unix"
)

// udevGroup carries udev's own events, sent after its rules have set names and
// permissions. Any user may listen.
const udevGroup = 2

// Watch sends on the returned channel whenever a tablet appears or disappears.
// Events say only "look again": the state itself is always read from sysfs.
func Watch(ctx context.Context) (<-chan struct{}, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_KOBJECT_UEVENT)
	if err != nil {
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: udevGroup}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	// Wake up once a second to notice that ctx has ended.
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	events := make(chan struct{}, 1)
	go func() {
		defer unix.Close(fd)
		buf := make([]byte, 64<<10)
		for ctx.Err() == nil {
			n, _, err := unix.Recvfrom(fd, buf, 0)
			switch {
			case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EINTR):
				continue
			case errors.Is(err, unix.ENOBUFS): // events were lost, so look again
			case err != nil:
				return
			case !isTablet(parseEvent(buf[:n])):
				continue
			}
			select {
			case events <- struct{}{}:
			default: // one is already waiting
			}
		}
	}()
	return events, nil
}

func isTablet(ev map[string]string) bool {
	// PRODUCT is vendor/product/revision in hex without leading zeros, and is the
	// only identification left when the tablet is removed.
	return ev["SUBSYSTEM"] == "usb" && strings.HasPrefix(ev["PRODUCT"], strings.TrimLeft(vendor, "0")+"/")
}

// parseEvent reads a libudev message: a fixed header, then KEY=value strings.
func parseEvent(m []byte) map[string]string {
	if len(m) < 24 || !bytes.HasPrefix(m, []byte("libudev\x00")) {
		return nil
	}
	off := uint64(binary.NativeEndian.Uint32(m[16:]))
	size := uint64(binary.NativeEndian.Uint32(m[20:]))
	if off+size > uint64(len(m)) {
		return nil
	}
	out := map[string]string{}
	for _, kv := range strings.Split(string(m[off:off+size]), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}
