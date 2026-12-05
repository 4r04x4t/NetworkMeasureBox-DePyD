//go:build !router

package logstore

import (
	"slices"
	"strings"
)

// index is the size of every stored day file, per box, with each box's sum (package AUDIT-2):
// built from one listing at Open and moved by the store's own writes and deletes.
type index struct {
	files map[string]map[string]int64 // box -> day file -> bytes
	boxes map[string]int64            // box -> bytes of all its day files
}

func newIndex(all []dayFile) index {
	x := index{files: map[string]map[string]int64{}, boxes: map[string]int64{}}
	for _, f := range all {
		x.add(f.box, f.name, f.size)
	}
	return x
}

func (x index) add(box, name string, n int64) {
	if x.files[box] == nil {
		x.files[box] = map[string]int64{}
	}
	x.files[box][name] += n
	x.boxes[box] += n
}

func (x index) file(box, name string) int64 { return x.files[box][name] }

// size is the sum of the boxes in.
func (x index) size(in func(box string) bool) int64 {
	var n int64
	for b, sz := range x.boxes {
		if in(b) {
			n += sz
		}
	}
	return n
}

// oldest is the oldest day file other than today of the largest box among in (by its bytes
// without today's file; ties to the smaller id).
func (x index) oldest(in func(box string) bool, today string) (string, string, bool) {
	box, most := "", int64(-1)
	for b, sz := range x.boxes {
		if !in(b) {
			continue
		}
		older := len(x.files[b])
		if _, ok := x.files[b][today]; ok {
			older--
		}
		if sz -= x.files[b][today]; older > 0 && (sz > most || sz == most && b < box) {
			box, most = b, sz
		}
	}
	name := ""
	for n := range x.files[box] {
		if n != today && (name == "" || n < name) {
			name = n
		}
	}
	return box, name, name != ""
}

func (x index) drop(box, name string) {
	x.boxes[box] -= x.files[box][name]
	delete(x.files[box], name)
	if len(x.files[box]) == 0 {
		delete(x.files, box)
		delete(x.boxes, box)
	}
}

func (x index) dropBox(box string) {
	delete(x.files, box)
	delete(x.boxes, box)
}

// before lists the day files whose name sorts before cut (oldest first).
func (x index) before(cut string) []dayFile {
	var out []dayFile
	for b, days := range x.files {
		for n, sz := range days {
			if n < cut {
				out = append(out, dayFile{box: b, name: n, size: sz})
			}
		}
	}
	slices.SortFunc(out, func(a, b dayFile) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.box, b.box)
	})
	return out
}
