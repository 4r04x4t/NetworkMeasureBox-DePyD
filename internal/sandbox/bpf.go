package sandbox

import (
	"errors"
	"fmt"
)

// Classic BPF opcodes (linux/filter.h, linux/bpf_common.h).
const (
	bpfLdWAbs = 0x20 // BPF_LD (0x00) | BPF_W (0x00) | BPF_ABS (0x20)
	bpfJeqK   = 0x15 // BPF_JMP (0x05) | BPF_JEQ (0x10) | BPF_K (0x00)
	bpfRetK   = 0x06 // BPF_RET (0x06) | BPF_K (0x00)
	// bpfMaxInsns is BPF_MAXINSNS, the kernel's limit for one program.
	bpfMaxInsns = 4096
)

// build writes the program:
//
//	ld arch; jeq arch ? next : kill; ret KILL_PROCESS
//	ld nr; for each n: jeq n ? next : skip; ret ALLOW
//	ret def
//
// Each allowed number has its own ret, so no jump is longer than one instruction and the
// 8-bit jump offsets never overflow. No argument is inspected (brief 5.1 on the argument offsets).
func build(arch uint32, allow []uint32, def uint32) ([]sockFilter, error) {
	if len(allow) == 0 {
		return nil, errors.New("empty allow list")
	}
	n := 4 + 2*len(allow) + 1
	if n > bpfMaxInsns {
		return nil, fmt.Errorf("program of %d instructions is over the limit %d", n, bpfMaxInsns)
	}
	prog := make([]sockFilter, 0, n)
	prog = append(prog,
		sockFilter{Code: bpfLdWAbs, K: offsetArch},
		sockFilter{Code: bpfJeqK, Jt: 1, Jf: 0, K: arch},
		sockFilter{Code: bpfRetK, K: seccompRetKillProcess},
		sockFilter{Code: bpfLdWAbs, K: offsetNr},
	)
	for _, nr := range allow {
		prog = append(prog,
			sockFilter{Code: bpfJeqK, Jt: 0, Jf: 1, K: nr},
			sockFilter{Code: bpfRetK, K: seccompRetAllow})
	}
	return append(prog, sockFilter{Code: bpfRetK, K: def}), nil
}
