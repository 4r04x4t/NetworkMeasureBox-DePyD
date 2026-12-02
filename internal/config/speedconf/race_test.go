//go:build race

package speedconf

// raceEnabled: under the race detector sync.Pool drops items on purpose (the ipc server's frame
// readers, RT-1043b6), so the bytes a status call allocates are not those of a normal build.
const raceEnabled = true
