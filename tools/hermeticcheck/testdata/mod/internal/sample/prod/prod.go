// Package prod is analysis test data: product code with one case per rule.
package prod

import (
	"context"
	"embed"
	"fmt"
	"net"
	"os"
	"os/exec" // want:exec
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/sample/other"
	"nmb/internal/testbed/reserved" // want:testbedimport
)

//go:embed prod.go
var files embed.FS

var re = regexp.MustCompile(`^a+$`)

var host = reserved.Host("box")

var pid = os.Getpid() // want:init

var viaLocal = helper()

var marked = other.Marked()

var unmarked = other.Unmarked() // want:init

var markedBad = other.MarkedBad()

var local = time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local) // want:init,init

var utc = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var text = fmt.Sprintf("%d", 1)

var cmd = exec.Command("ip") // want:init

// Calls the checker must follow without types (the verifier's escapes of round 2): a function
// value in a variable, a closure run by the standard library, a generic function, a method value.
var readFile = os.ReadFile // want:init

var conf, _ = readFile("/etc/nmb/nmb.conf")

var dial = net.Dial // want:init

var once = sync.OnceValue(func() string {
	h, _ := os.Hostname() // want:init
	return h
})()

var onceNamed = sync.OnceValue(named)()

func named() string {
	d, _ := os.Getwd() // want:init
	return d
}

var sortedNames = sortNames()

func sortNames() []string {
	s := []string{"b", "a"}
	slices.SortFunc(s, func(a, b string) int {
		_ = os.Remove(a) // want:init
		return strings.Compare(a, b)
	})
	return s
}

var gen = generic[int]()

func generic[T any]() T {
	var zero T
	_, _ = net.Interfaces() // want:init
	return zero
}

type loader struct{ name string }

func (loader) Load() string {
	h, _ := os.Hostname() // want:init
	return h
}

var load = loader{name: "x"}.Load

var loaded = load()

var durations = []time.Duration{5 * time.Second, time.Minute}

var flags = os.O_RDONLY | os.O_CLOEXEC

var perm = os.ModePerm // want:init

func helper() int {
	ifs, _ := net.Interfaces() // want:init
	return len(ifs)
}

func init() {
	fmt.Println("hello") // want:init
	go helper()          // want:init
}

// Use touches every rule of product code.
func Use() {
	_ = time.Now()                                        // want:realclock
	ctx, cancel := context.WithTimeout(context.TODO(), 1) // want:realclock
	defer cancel()
	_ = ctx
	_ = os.Getenv("NMB_X") // want:getenv
	_ = exec.Command("ip")
	_ = "/proc/net/dev"
	_ = clock.NewManualSource()      // want:manualsource
	_ = time.AfterFunc(1, func() {}) // want:realclock
	_ = time.NewTicker(1)            // want:realclock
	_ = time.Until(time.Time{})      // want:realclock
	_, _ = files, re
}

// devNull is a constant: a const declaration refers to constants only, so its names run no code.
const devNull = os.DevNull

// typed refers to os only in its type: a composite literal's type is no reference to code.
var typed = []os.FileMode{0o600}

// opener refers to os only in its parameter type; its body has no call.
var opener = func(m os.FileMode) bool { return m != 0 }

// openerIO is a closure whose body does I/O: still refused, as if it ran.
var openerIO = func(m os.FileMode) error { return os.Chmod(devNull, m) } // want:init
