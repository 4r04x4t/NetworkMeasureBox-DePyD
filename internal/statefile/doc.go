// Package statefile is the state-file library every component uses (F-04c 3.9.1 at 11f8cd9;
// brief C-03 3.11.4 and 3.11.7): a checked folder descriptor, the atomic replacement of a file,
// append, the strict read with its "absent" lines, the start-up sweep of stale temporary files,
// the row check of the file register, and the folder thread through which a socket in a checked
// folder is made or reached by a single name.
//
// The primitive (O-F04-340, request B20): a folder is opened once with
// O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC and checked with fstat (a folder, the expected
// owner, the expected mode, never writable by others); every file operation is an *at system
// call on that descriptor with one name component of the register's grammar (no "/", never "."
// or ".."), never a path. The final open of a file adds O_NOFOLLOW|O_NONBLOCK and is followed by
// fstat: a regular file, one link, the expected owner, at most the register row's max_bytes.
// Go's os.Root is not used: it follows symbolic links that stay inside the root, os.OpenRoot
// follows links in its own path, and it cannot be built from an already checked descriptor.
//
// Nothing here builds a path: the root's path comes from the path table (F-04d 4.9.6), every
// other name is one component below a checked descriptor. There is no fallback folder
// (KF-0290): a root that cannot be opened or checked is an error and nothing is written
// elsewhere.
package statefile
