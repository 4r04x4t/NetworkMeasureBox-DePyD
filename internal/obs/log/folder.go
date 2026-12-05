package log

import "nmb/internal/statefile"

// AppendFile is an open file the sinks append whole lines to (statefile.Appender).
type AppendFile interface {
	WriteLines(p []byte) error
	Size() int64
	Sync() error
	Close() error
}

// Folder is a checked folder as the sinks use it: LOG/<comp>/, PERSIST/log/<comp>/ and
// RUN/<comp>/, each a statefile.Dir opened by P-10's wiring through the checked root
// (brief 3.11.4). DirFolder adapts a *statefile.Dir; tests wrap it to inject failures.
type Folder interface {
	Label() string
	TryLock() error
	OpenAppend(name string, r statefile.FileRule) (AppendFile, error)
	Read(name string, r statefile.FileRule) ([]byte, error)
	ReadJSON(name string, r statefile.FileRule, v any) error
	WriteAtomic(name string, data []byte, r statefile.FileRule) error
	Remove(name string) error
	Lstat(name string) (statefile.Entry, error)
	// Rename moves from over to inside the folder (rotation). r is the rule of the file moved.
	Rename(from, to string, r statefile.FileRule) error
}

// renamer is the rename of a checked folder (renameat on single names inside the descriptor),
// asked from C-03a in request R1 of the notes; DirFolder uses it as soon as statefile.Dir has it.
type renamer interface {
	Rename(from, to string) error
}

// DirFolder adapts a checked folder of statefile.
func DirFolder(d *statefile.Dir) Folder { return dirFolder{d: d} }

type dirFolder struct{ d *statefile.Dir }

func (f dirFolder) Label() string  { return f.d.Label() }
func (f dirFolder) TryLock() error { return f.d.TryLock() }
func (f dirFolder) Read(name string, r statefile.FileRule) ([]byte, error) {
	return f.d.Read(name, r)
}

func (f dirFolder) ReadJSON(name string, r statefile.FileRule, v any) error {
	return f.d.ReadJSON(name, r, v)
}

func (f dirFolder) WriteAtomic(name string, data []byte, r statefile.FileRule) error {
	return f.d.WriteAtomic(name, data, r)
}

func (f dirFolder) Remove(name string) error { return f.d.Remove(name) }

func (f dirFolder) Lstat(name string) (statefile.Entry, error) { return f.d.Lstat(name) }

func (f dirFolder) OpenAppend(name string, r statefile.FileRule) (AppendFile, error) {
	a, err := f.d.OpenAppend(name, r)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// Rename uses the folder's own rename once statefile has it (request R1). Until then the file is
// moved by a strict read, an atomic write of the copy and the removal of the original, all through
// the checked descriptor: the copy is whole or absent, never partial, and its size is bounded by
// the rule's max_bytes (the file's own limit), which is the memory this interim costs.
func (f dirFolder) Rename(from, to string, r statefile.FileRule) error {
	if rn, ok := any(f.d).(renamer); ok {
		return rn.Rename(from, to)
	}
	data, err := f.d.Read(from, r)
	if err != nil {
		return err
	}
	if err := f.d.WriteAtomic(to, data, r); err != nil {
		return err
	}
	return f.d.Remove(from)
}

// missing reports whether err is a missing file of statefile.
func missing(err error) bool { return statefile.ReasonOf(err) == statefile.ReasonMissing }
