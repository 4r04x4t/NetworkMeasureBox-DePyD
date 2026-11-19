package clock_test

import (
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/conformance"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// contractShape is the exported API of nmb/internal/clock exactly as F-04d 4.9.5 and 4.16 at
// 11f8cd9 give it, with the Timer and Ticker shape F-06a proposed for O-F04-432. A change here is
// a contract change: F-04's, never C-05's alone (T-CLK-1, O-F04-431, O-F04-454).
func contractShape() []string {
	return []string{
		"func (*ManualSource) Mono(time.Duration) Mono",
		"func (Mono) Add(time.Duration) Mono",
		"func (Mono) After(Mono) bool",
		"func (Mono) Before(Mono) bool",
		"func (Mono) IsZero() bool",
		"func (Mono) Sub(Mono) time.Duration",
		"func Age(BootStamp, BootStamp) (time.Duration, bool)",
		"func New(BootSource, ZoneSource) Clock", // C-05a, the constructor of F-04d 4.16 (brief C-05 Q9)
		"func NewManualSource() *ManualSource",
		"type BootSource interface{Boottime() (time.Duration, bool); BootID() (string, bool)}",
		"type BootStamp struct{Boot string; Ms int64}",
		"type Clock interface{Mono() Mono; Wall() time.Time; Location() (*time.Location, bool); " +
			"ZoneInfo() ZoneFacts; Boot() (BootStamp, bool); NewTimer(time.Duration) Timer; " +
			"NewTicker(time.Duration) Ticker; Sleep(context.Context, time.Duration) error; " +
			"AfterFunc(time.Duration, func()) func() bool; " +
			"WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc); " +
			"WithDeadline(context.Context, Mono) (context.Context, context.CancelFunc)}",
		"type ManualSource struct{(unexported)}",
		"type Mono struct{(unexported)}",
		"type Ticker interface{C() <-chan time.Time; Stop(); Reset(time.Duration)}",
		"type Timer interface{C() <-chan time.Time; Stop() bool; Reset(time.Duration) bool}",
		"type ZoneDB struct{Present bool; Path string; Version string; Kind string}",
		"type ZoneFacts struct{Database ZoneDB; Zone string; ZoneKnown bool}",
		"type ZoneSource interface{ZoneDatabase() ZoneDB; Zone() (string, bool)}",
	}
}

// T-CLK-1, API shape: the package declares exactly the contract's names and signatures, and the
// only exported ways to get a Mono are Clock.Mono, ManualSource.Mono and Mono.Add.
func TestAPIShape(t *testing.T) {
	got, err := conformance.APIShape(".")
	if err != nil {
		t.Fatal(err)
	}
	want := contractShape()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the exported API drifted from F-04d 4.16:\n got:\n  %s\nwant:\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	for _, line := range got {
		if !strings.HasPrefix(line, "func ") || !strings.HasSuffix(line, " Mono") {
			continue
		}
		switch line {
		case "func (*ManualSource) Mono(time.Duration) Mono", "func (Mono) Add(time.Duration) Mono":
		default:
			t.Errorf("another constructor of Mono: %s", line)
		}
	}
}

// T-CLK-1: Mono{}.Add(d) is zero, and Sub with a zero operand is 0.
func TestZeroMonoStaysZero(t *testing.T) {
	var z clock.Mono
	if !z.Add(time.Hour).IsZero() {
		t.Fatal("Mono{}.Add(1h) is not zero")
	}
	m := clock.NewManualSource().Mono(time.Minute)
	if m.IsZero() {
		t.Fatal("a source's Mono is zero")
	}
	if m.Sub(z) != 0 || z.Sub(m) != 0 || m.Before(z) || m.After(z) || z.Before(m) {
		t.Fatal("a zero operand gave a duration or an order")
	}
}

// T-CLK-1: two Monos of different sources give Sub 0 and Before/After false.
func TestForeignMonosHaveNoOrder(t *testing.T) {
	a := clock.NewManualSource().Mono(time.Second)
	b := clock.NewManualSource().Mono(time.Hour)
	if a.Sub(b) != 0 || b.Sub(a) != 0 || a.Before(b) || a.After(b) || b.Before(a) || b.After(a) {
		t.Fatal("Monos of two sources were compared")
	}
}

// Within one source, Mono behaves as an instant: Sub, Add, Before, After.
func TestManualSourceArithmetic(t *testing.T) {
	src := clock.NewManualSource()
	a, b := src.Mono(2*time.Second), src.Mono(5*time.Second)
	if b.Sub(a) != 3*time.Second || a.Sub(b) != -3*time.Second {
		t.Fatalf("Sub gave %v and %v", b.Sub(a), a.Sub(b))
	}
	if !a.Before(b) || !b.After(a) || a.After(b) || a.Before(a) {
		t.Fatal("order within one source is wrong")
	}
	if a.Add(3*time.Second) != b {
		t.Fatal("Add does not move along the source")
	}
	if src.Mono(0).IsZero() {
		t.Fatal("the origin of a source is the zero Mono")
	}
}

// Add saturates instead of wrapping around, so a far deadline never becomes a past one.
func TestMonoAddSaturates(t *testing.T) {
	src := clock.NewManualSource()
	far := src.Mono(time.Hour).Add(time.Duration(1<<63 - 1))
	if !far.After(src.Mono(time.Hour)) {
		t.Fatal("Add wrapped around")
	}
}

// F-04d 4.9.5: elapsed < 0 is refused with a panic.
func TestManualSourceRefusesNegative(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a negative elapsed time was accepted")
		}
	}()
	clock.NewManualSource().Mono(-time.Nanosecond)
}

// F-04d 4.16: Age is known only within one boot and forwards.
func TestAge(t *testing.T) {
	a := clock.BootStamp{Boot: "00000001", Ms: 1000}
	if d, ok := clock.Age(a, clock.BootStamp{Boot: "00000001", Ms: 3500}); !ok || d != 2500*time.Millisecond {
		t.Fatalf("age %v %v", d, ok)
	}
	for _, now := range []clock.BootStamp{{Boot: "00000002", Ms: 3500}, {Boot: "00000001", Ms: 999}} {
		if _, ok := clock.Age(a, now); ok {
			t.Fatalf("an age from %v to %v is known", a, now)
		}
	}
	if _, ok := clock.Age(clock.BootStamp{Ms: 1}, clock.BootStamp{Ms: 2}); ok {
		t.Fatal("an age of stamps without a boot id is known")
	}
}
