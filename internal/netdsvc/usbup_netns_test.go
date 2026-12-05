//go:build !router

package netdsvc

import (
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
)

// USBUP-6 on a real kernel namespace: a veth end named as a phone's link (enx1), with a fake
// sysfs that gives it the rndis_host driver, is found from the kernel's own link table; the
// cable pulled is no_carrier, the other end (v0, no USB driver in the fake sysfs) is never a
// candidate. Nothing outside the namespace is read or changed.
func TestUSBInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, phone := b.Node("box"), b.Node("phone")
		cable := b.Cable(box, "enx1", phone, "p0")
		b.Cable(box, "v0", phone, "p1")
		var be *rtnl.Backend
		if err := box.Do(func() (err error) { be, err = rtnl.Open(); return err }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = be.Close() }()
		ctx := tier.RealDeadline(t, 20*time.Second)
		m, dir := netBed(t, "")
		writeFile(t, dir+"/network.json", `{"usb_uplink.enabled":"true"}`)
		m.ap.k = snapKernel{Backend: be, ctx: ctx}
		m.WithUSB(fakeSys(t, t.TempDir(), map[string][2]string{"enx1": {"rndis_host", "18d1"}, "v0": {"r8169", ""}}))
		v := waitUSB(t, m, USBReady)
		if v.Link != "enx1" || len(v.Links) != 1 || v.Links[0].Driver != "rndis_host" {
			t.Fatalf("ready: %+v", v)
		}
		b.Pull(cable)
		waitUSB(t, m, USBNoCarrier)
	})
}

// waitUSB reads the namespace's links until the view's state is want (the kernel may report
// the carrier a moment later).
func waitUSB(t *testing.T, m *ModeCtl, want string) *USBView {
	t.Helper()
	var v *USBView
	for range 100 {
		if v = m.usbView(m.ap.k.Current()); v.State == want {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state %+v, want %s", v, want)
	return nil
}
