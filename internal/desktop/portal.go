package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	portalName = "org.freedesktop.portal.Desktop"
	portalPath = "/org/freedesktop/portal/desktop"
	chooser    = "org.freedesktop.portal.FileChooser"
)

// PickFiles opens the desktop's file picker for PDFs. It returns nothing if the
// user cancels.
func (b *Bus) PickFiles(ctx context.Context) ([]string, error) {
	type rule struct {
		Kind    uint32
		Pattern string
	}
	type filter struct {
		Name  string
		Rules []rule
	}
	pdf := filter{"PDF documents", []rule{{1, "application/pdf"}, {0, "*.pdf"}, {0, "*.PDF"}}}
	all := filter{"All files", []rule{{0, "*"}}}
	return b.choose(ctx, "OpenFile", "Send to the tablet", map[string]dbus.Variant{
		"multiple":       dbus.MakeVariant(true),
		"accept_label":   dbus.MakeVariant("Send"),
		"filters":        dbus.MakeVariant([]filter{pdf, all}),
		"current_filter": dbus.MakeVariant(pdf),
	})
}

// SaveAs opens the desktop's save dialog, suggesting name in dir (or the
// dialog's own choice if dir is empty). It returns "" if the user cancels. A file
// that exists is to be replaced: GNOME's dialog asks first (tried 2026-12-15).
func (b *Bus) SaveAs(ctx context.Context, name, dir string) (string, error) {
	opts := map[string]dbus.Variant{"current_name": dbus.MakeVariant(name)}
	if dir != "" {
		opts["current_folder"] = dbus.MakeVariant(append([]byte(dir), 0))
	}
	paths, err := b.choose(ctx, "SaveFile", "Save from the tablet", opts)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// choose runs a file chooser dialog and returns the local paths chosen.
func (b *Bus) choose(ctx context.Context, method, title string, opts map[string]dbus.Variant) ([]string, error) {
	token := "qcast" + strings.ToLower(rand.Text()[:12])
	opts["handle_token"] = dbus.MakeVariant(token)
	// The answer comes as a signal on a path known in advance. Listen first, so
	// that a quick answer isn't missed.
	names := b.conn.Names()
	if len(names) == 0 {
		return nil, errors.New("no name on the session bus")
	}
	sender := strings.ReplaceAll(strings.TrimPrefix(names[0], ":"), ".", "_")
	handle := dbus.ObjectPath(portalPath + "/request/" + sender + "/" + token)
	match := []dbus.MatchOption{dbus.WithMatchObjectPath(handle), dbus.WithMatchInterface("org.freedesktop.portal.Request"),
		dbus.WithMatchMember("Response")}
	if err := b.conn.AddMatchSignal(match...); err != nil {
		return nil, err
	}
	defer b.conn.RemoveMatchSignal(match...)
	signals := make(chan *dbus.Signal, 4)
	b.conn.Signal(signals)
	defer b.conn.RemoveSignal(signals)

	var got dbus.ObjectPath
	err := b.conn.Object(portalName, portalPath).CallWithContext(ctx, chooser+"."+method, 0, "", title, opts).Store(&got)
	if err != nil {
		return nil, fmt.Errorf("the desktop has no file dialog: %w", err)
	}
	if got != handle {
		// The portal chose another path. Listen there.
		handle = got
		_ = b.conn.AddMatchSignal(dbus.WithMatchObjectPath(got), dbus.WithMatchInterface("org.freedesktop.portal.Request"))
	}
	for {
		select {
		case <-ctx.Done():
			b.conn.Object(portalName, handle).Go("org.freedesktop.portal.Request.Close", dbus.FlagNoReplyExpected, nil)
			return nil, ctx.Err()
		case s := <-signals:
			if s.Path != handle || s.Name != "org.freedesktop.portal.Request.Response" || len(s.Body) < 2 {
				continue
			}
			if code, _ := s.Body[0].(uint32); code != 0 {
				return nil, nil // cancelled
			}
			results, _ := s.Body[1].(map[string]dbus.Variant)
			uris, _ := results["uris"].Value().([]string)
			var paths []string
			for _, u := range uris {
				p, err := localPath(u)
				if err != nil {
					return nil, err
				}
				paths = append(paths, p)
			}
			return paths, nil
		}
	}
}

// localPath turns a file:// URI into a path.
func localPath(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", errors.New("the dialog chose something that isn't a local file")
	}
	return u.Path, nil
}
