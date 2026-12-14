package desktop

import (
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestNotificationButtons(t *testing.T) {
	var did []string
	b := &Bus{actions: map[string]func(){
		"cast": func() { did = append(did, "cast") },
		"pair": func() { did = append(did, "pair") },
	}}
	send := func(name string, body ...any) {
		b.handle(&dbus.Signal{Name: notifyName + "." + name, Body: body})
	}
	expect := func(what string, want ...string) {
		t.Helper()
		if !slices.Equal(did, want) {
			t.Errorf("%s: did %v, want %v", what, did, want)
		}
		did = nil
	}

	b.current, b.action = 7, "cast"
	send("ActionInvoked", uint32(7), "cast")
	send("NotificationClosed", uint32(7), uint32(2))
	expect("click", "cast")

	// What GNOME sends for an installed app.
	b.current, b.action = 8, "pair"
	send("ActivationToken", uint32(8), "token")
	send("ActionInvoked", uint32(8), "pair")
	expect("click in an installed app", "pair")

	b.current, b.action = 10, "cast"
	send("ActionInvoked", uint32(10), "default")
	expect("click next to the button", "cast")

	b.current, b.action = 11, ""
	send("ActionInvoked", uint32(11), "default")
	expect("click on a plain message")

	b.current, b.action = 9, "cast"
	send("ActionInvoked", uint32(8), "cast")
	expect("another app's notification")
	send("NotificationClosed", uint32(9), uint32(1))
	send("ActionInvoked", uint32(9), "cast")
	expect("after it was closed")
}
