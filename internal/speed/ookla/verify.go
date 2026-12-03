//go:build !router

package ookla

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// verifyProgram checks the program file before every start (brief 4.2, KF-0079): a regular
// file (no link followed), not writable by group or others, at most programMax bytes, with
// the SHA-256 pinned at install. A mismatch is never a run.
func verifyProgram(in Install) error {
	f, err := os.OpenFile(in.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("ookla: program: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("ookla: program: %w", err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o022 != 0 || st.Size() > programMax {
		return errors.New("ookla: program file form")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, programMax+1))
	if err != nil || n > programMax {
		return errors.New("ookla: program read")
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), in.SHA256[:]) != 1 {
		return errors.New("ookla: program hash mismatch")
	}
	return nil
}
