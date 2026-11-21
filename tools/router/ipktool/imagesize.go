package main

// ipktool imagesize -in IMAGE [-overlay-min BYTES] (brief RT-1043a3 6.4, A3-R20, router:image-size):
// the TP-Link v1 header of an NMB image states where the squashfs ends; rounded up to the erase
// block, what is left up to the header's fw_length is the room for the JFFS2 overlay. The limit is
// fw_length (0x7C0000), not the larger firmware partition.

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	tplinkHeaderLen  = 0x200
	tplinkVersionV1  = 0x01000000
	offHeaderVersion = 0x00
	offFwLength      = 0x7c
	offRootfsOfs     = 0x88
	offRootfsLen     = 0x8c
	eraseBlock       = 64 << 10
	defaultOverlay   = 1 << 20 // owner decision 2026-11-19 (Q-A3-7)
)

// ImageRoom is what the header says about the free flash behind the squashfs.
type ImageRoom struct {
	FileLen, FwLength, RootfsEnd, RoundedEnd, Overlay int64
}

// FreeBlocks is the overlay in erase blocks.
func (r ImageRoom) FreeBlocks() int64 { return r.Overlay / eraseBlock }

// ParseImageRoom reads the header fields (big-endian) and computes the overlay room.
func ParseImageRoom(head []byte, fileLen int64) (ImageRoom, error) {
	if len(head) < tplinkHeaderLen {
		return ImageRoom{}, errors.New("shorter than a TP-Link v1 header")
	}
	if binary.BigEndian.Uint32(head[offHeaderVersion:]) != tplinkVersionV1 {
		return ImageRoom{}, errors.New("not a TP-Link v1 header")
	}
	r := ImageRoom{FileLen: fileLen, FwLength: int64(binary.BigEndian.Uint32(head[offFwLength:]))}
	end := int64(binary.BigEndian.Uint32(head[offRootfsOfs:])) + int64(binary.BigEndian.Uint32(head[offRootfsLen:]))
	r.RootfsEnd = end
	r.RoundedEnd = (end + eraseBlock - 1) / eraseBlock * eraseBlock
	r.Overlay = r.FwLength - r.RoundedEnd
	return r, nil
}

// Check applies the rule: the file and the rounded squashfs end fit in fw_length with at least
// overlayMin left.
func (r ImageRoom) Check(overlayMin int64) error {
	switch {
	case r.FileLen > r.FwLength:
		return fmt.Errorf("image is %d bytes, longer than fw_length %d", r.FileLen, r.FwLength)
	case r.Overlay < overlayMin:
		return fmt.Errorf("overlay room %d bytes is below the minimum %d", r.Overlay, overlayMin)
	}
	return nil
}

func cmdImageSize(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("imagesize", flag.ContinueOnError)
	in := fset.String("in", "", "")
	min := fset.Int64("overlay-min", defaultOverlay, "")
	if err := parse(fset, args, in); err != nil || *min < 0 {
		return fmt.Errorf("%w: imagesize needs -in IMAGE [-overlay-min BYTES]", errUsage)
	}
	f, err := os.Open(filepath.Clean(*in))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	head := make([]byte, tplinkHeaderLen)
	if _, err := io.ReadFull(f, head); err != nil {
		return errors.New("shorter than a TP-Link v1 header")
	}
	r, err := ParseImageRoom(head, st.Size())
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "file %d fw_length %d rootfs_end %d rounded_end %d overlay %d free_blocks %d\n",
		r.FileLen, r.FwLength, r.RootfsEnd, r.RoundedEnd, r.Overlay, r.FreeBlocks())
	return r.Check(*min)
}
