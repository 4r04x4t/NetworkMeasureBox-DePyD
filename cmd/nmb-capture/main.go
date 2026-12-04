//go:build !router

// Command nmb-capture is the box's packet capture helper (package G7b). nmb-capture.path starts
// it when nmbd writes its request file; its unit gives it CAP_NET_RAW and nothing else. It takes
// no argument, reads the request as untrusted input (internal/capture), captures once on one of
// the box's own links within the limits and publishes the status and the .pcap for nmbd.
package main

import (
	"fmt"
	"os"
	"time"

	"nmb/internal/capture"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-capture: takes no argument")
		os.Exit(2)
	}
	h := capture.Helper{F: capture.Folder{Path: capture.Dir}, Links: capture.OwnLinks, Open: capture.OpenPacket, Now: time.Now}
	st, ran := h.Once()
	if !ran {
		fmt.Println("nmb-capture: nothing to do")
		return
	}
	// codes and counts only, never an address of the filter
	fmt.Printf("nmb-capture: state=%s end=%s reason=%s packets=%d bytes=%d\n", st.State, st.End, st.Reason, st.Packets, st.Size)
}
