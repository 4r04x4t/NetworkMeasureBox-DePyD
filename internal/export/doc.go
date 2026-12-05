// Package export writes what the box measured as CSV files for an ISP or a regulator (brief R-02,
// part R-02a: the format core). It holds the range parser, the cell writer, the number and time
// formatters, the frozen column lists and the row encoders of the ping, speed and event exports
// over typed rows read through a Pager.
//
// It is pure format code: no file, no socket, no clock, no goroutine, no database. The caller
// (a route of S-09/S-02 or a command of S-10) gives the output, the range, the settings and the
// source of rows. A value that was not measured is an empty cell, never 0 (REQ-RM-1153,
// REQ-RE-0298); a measured 0 is written as 0. Every time is UTC and says so (REQ-RM-1154).
//
// Not here yet (declared in docs/briefs/R-02.md, implementation notes): the detailed speed CSV
// and the outage CSV (R-02c), the database pagers and the setup history reader (R-02b).
package export
