//go:build !router

package capture

import (
	"encoding/binary"
	"errors"
	"io"
	"time"
)

// The classic pcap format (the tcpdump/libpcap file, version 2.4), written little-endian with
// its magic so every reader knows the order; link type LINUX_SLL (113): a 16-byte header the
// capture makes from the socket's address, then the network-layer packet.
const (
	pcapMagic    = 0xa1b2c3d4
	pcapSnap     = 65535
	linkSLL      = 113
	pcapHeadLen  = 24
	recordLen    = 16
	sllLen       = 16
	sllAddrBytes = 8
)

// ErrFull means the next packet would pass MaxBytes; the capture ends.
var ErrFull = errors.New("capture: size limit")

// Meta is the link-layer part of a packet as the socket gives it.
type Meta struct {
	PktType uint8  // PACKET_HOST, PACKET_OUTGOING, …
	HAType  uint16 // ARPHRD_*
	Ether   uint16 // the protocol, host value
	Addr    []byte // the link address (at most 8 bytes are kept)
	Orig    int    // the packet's length on the wire
}

// PcapWriter writes the file and keeps its size at most limit bytes.
type PcapWriter struct {
	w     io.Writer
	size  int64
	limit int64
}

// NewPcapWriter writes the file header.
func NewPcapWriter(w io.Writer, limit int64) (*PcapWriter, error) {
	h := make([]byte, pcapHeadLen)
	le := binary.LittleEndian
	le.PutUint32(h[0:], pcapMagic)
	le.PutUint16(h[4:], 2)
	le.PutUint16(h[6:], 4)
	le.PutUint32(h[16:], pcapSnap)
	le.PutUint32(h[20:], linkSLL)
	if _, err := w.Write(h); err != nil {
		return nil, err
	}
	return &PcapWriter{w: w, size: pcapHeadLen, limit: limit}, nil
}

// Size is the bytes written so far.
func (p *PcapWriter) Size() int64 { return p.size }

// Write adds one record; ErrFull (nothing written) when it would pass the limit.
func (p *PcapWriter) Write(ts time.Time, m Meta, data []byte) error {
	if len(data) > pcapSnap-sllLen {
		data = data[:pcapSnap-sllLen]
	}
	incl := sllLen + len(data)
	if p.size+int64(recordLen+incl) > p.limit {
		return ErrFull
	}
	orig := sllLen + max(m.Orig, len(data))
	b := make([]byte, recordLen+sllLen, recordLen+incl)
	le, be := binary.LittleEndian, binary.BigEndian
	le.PutUint32(b[0:], uint32(ts.Unix()))
	le.PutUint32(b[4:], uint32(ts.Nanosecond()/1000))
	le.PutUint32(b[8:], uint32(incl))
	le.PutUint32(b[12:], uint32(orig))
	s := b[recordLen:]
	be.PutUint16(s[0:], uint16(m.PktType))
	be.PutUint16(s[2:], m.HAType)
	n := min(len(m.Addr), sllAddrBytes)
	be.PutUint16(s[4:], uint16(len(m.Addr)))
	copy(s[6:6+n], m.Addr[:n])
	be.PutUint16(s[14:], m.Ether)
	b = append(b, data...)
	if _, err := p.w.Write(b); err != nil {
		return err
	}
	p.size += int64(len(b))
	return nil
}
