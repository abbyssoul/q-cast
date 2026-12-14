package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
)

// icon draws a tablet outline; filled when connected.
func icon(filled bool) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, 44, 44))
	for y := 3; y < 41; y++ {
		for x := 9; x < 35; x++ {
			edge := y < 7 || y > 36 || x < 13 || x > 30
			if edge || (filled && y > 10 && y < 33 && x > 15 && x < 28) {
				m.Set(x, y, color.NRGBA{235, 235, 235, 255})
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// tray shows an icon whose menu and shape change when its items are used.
func tray(args []string) error {
	life := 120 * time.Second
	if len(args) > 0 {
		d, err := time.ParseDuration(args[0])
		if err != nil {
			return err
		}
		life = d
	}
	systray.Run(func() {
		systray.SetIcon(icon(false))
		systray.SetTitle("q-cast")
		systray.SetTooltip("q-cast test")
		status := systray.AddMenuItem("Tablet: plugged in", "")
		status.Disable()
		cast := systray.AddMenuItem("Start casting", "")
		quit := systray.AddMenuItem("Quit test", "")
		fmt.Println("icon registered")
		go func() {
			on := false
			end := time.After(life)
			for {
				select {
				case <-cast.ClickedCh:
					on = !on
					systray.SetIcon(icon(on))
					if on {
						cast.SetTitle("Stop casting")
						status.SetTitle("Tablet: casting")
					} else {
						cast.SetTitle("Start casting")
						status.SetTitle("Tablet: plugged in")
					}
					fmt.Println("clicked: casting =", on)
				case <-quit.ClickedCh:
					fmt.Println("clicked: quit")
					systray.Quit()
					return
				case <-end:
					fmt.Println("time is up")
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
	return nil
}

// notify sends a notification with buttons and reports which one was used.
func notify([]string) error {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer bus.Close()
	if err := bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.Notifications")); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 10)
	bus.Signal(signals)
	var id uint32
	err = bus.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0, "q-cast", uint32(0), "input-tablet",
		"Tablet plugged in", "This is a q-cast test. Please click a button.",
		[]string{"cast", "Start casting", "files", "Open files"},
		map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(2))}, int32(0)).Store(&id)
	if err != nil {
		return err
	}
	fmt.Println("notification shown, id", id)
	timeout := time.After(270 * time.Second)
	for {
		select {
		case s := <-signals:
			if len(s.Body) < 2 || s.Body[0] != id {
				continue
			}
			fmt.Println(s.Name[len("org.freedesktop.Notifications."):], s.Body[1])
			if s.Name == "org.freedesktop.Notifications.ActionInvoked" {
				return nil
			}
			if s.Name == "org.freedesktop.Notifications.NotificationClosed" {
				return errors.New("closed without a button")
			}
		case <-timeout:
			return errors.New("no click in time")
		}
	}
}

// picker opens the desktop's file picker for PDFs through the portal.
func picker([]string) error {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer bus.Close()
	if err := bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.portal.Request")); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 10)
	bus.Signal(signals)
	type rule struct {
		Kind    uint32
		Pattern string
	}
	type filter struct {
		Name  string
		Rules []rule
	}
	var handle dbus.ObjectPath
	err = bus.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop").Call(
		"org.freedesktop.portal.FileChooser.OpenFile", 0, "", "Send to tablet (q-cast test)",
		map[string]dbus.Variant{
			"handle_token": dbus.MakeVariant("qcast" + strconv.FormatInt(time.Now().UnixNano(), 36)),
			"multiple":     dbus.MakeVariant(true),
			"filters":      dbus.MakeVariant([]filter{{"PDF documents", []rule{{1, "application/pdf"}}}}),
		}).Store(&handle)
	if err != nil {
		return err
	}
	fmt.Println("picker opened")
	timeout := time.After(270 * time.Second)
	for {
		select {
		case s := <-signals:
			if s.Path != handle || len(s.Body) < 2 {
				continue
			}
			code, _ := s.Body[0].(uint32)
			if code != 0 {
				fmt.Println("picker closed without a choice; code", code)
				return nil
			}
			res, _ := s.Body[1].(map[string]dbus.Variant)
			uris, _ := res["uris"].Value().([]string)
			fmt.Println("files chosen:", len(uris))
			return nil
		case <-timeout:
			return errors.New("no answer in time")
		}
	}
}
