// Command m0 holds throwaway checks of the risky parts of q-cast.
// See docs/implementation-plan.md, milestone M0. Not production code.
package main

import (
	"fmt"
	"os"
)

func main() {
	checks := map[string]func([]string) error{
		"shot": shot, "usbreset": usbReset, "hotplug": hotplug,
		"tray": tray, "notify": notify, "picker": picker,
	}
	if len(os.Args) < 2 || checks[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: m0 shot|usbreset|hotplug|tray|notify|picker")
		os.Exit(2)
	}
	if err := checks[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
