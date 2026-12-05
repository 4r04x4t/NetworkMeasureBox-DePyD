//go:build !router

package ookla

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// Archive limits (brief 4.2; † values of the brief).
const (
	archiveMax = ArchiveMax
	manualMax  = 256 << 10
	memberMax  = 64
	memberProg = "speedtest"
	memberMan  = "speedtest.md"
)

// Program is what the archive gives: the program file and its manual (for the licences page).
type Program struct {
	Binary []byte
	Manual []byte
}

var errArchive = errors.New("ookla: archive refused")

// Extract reads Ookla's .tgz with limits (brief 4.2, T-M10-05): at most archiveMax compressed
// bytes, only the regular members named exactly "speedtest" (≤ 16 MiB) and "speedtest.md"; any
// link, device, path or repeated member refuses the archive. The pin is checked by the caller
// against the archive bytes before this is called (P-02's verified download).
func Extract(r io.Reader) (Program, error) {
	gz, err := gzip.NewReader(io.LimitReader(r, archiveMax+1))
	if err != nil {
		return Program{}, fmt.Errorf("%w: gzip", errArchive)
	}
	gz.Multistream(false)
	tr := tar.NewReader(gz)
	var p Program
	for n := 0; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || n >= memberMax {
			return Program{}, fmt.Errorf("%w: tar", errArchive)
		}
		if err := member(tr, h, &p); err != nil {
			return Program{}, err
		}
	}
	if p.Binary == nil {
		return Program{}, fmt.Errorf("%w: no program", errArchive)
	}
	return p, nil
}

func member(tr *tar.Reader, h *tar.Header, p *Program) error {
	var dst *[]byte
	var max int64
	switch h.Name {
	case memberProg:
		dst, max = &p.Binary, programMax
	case memberMan:
		dst, max = &p.Manual, manualMax
	default:
		if h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeDir {
			return nil // other plain members are skipped unread
		}
		return fmt.Errorf("%w: member type", errArchive)
	}
	if h.Typeflag != tar.TypeReg || *dst != nil || h.Size < 0 || h.Size > max {
		return fmt.Errorf("%w: member %s", errArchive, h.Name)
	}
	b, err := io.ReadAll(io.LimitReader(tr, max+1))
	if err != nil || int64(len(b)) != h.Size {
		return fmt.Errorf("%w: member read", errArchive)
	}
	*dst = b
	return nil
}

// ArchiveMax is the largest archive accepted (brief 4.2: 8 MiB; the archive is about 1.1 MB).
const ArchiveMax = 8 << 20
