// Package mode is N-03's mode switch: it holds the running mode, switches it with a checkpoint
// and rollback, and keeps a person's switch only when it is confirmed in time (brief 3.10, 5.4,
// 5.5). An automatic candidate never enters router or bridge mode: on these boxes only an
// explicit owner action does, and that action is timed; network.mode = auto is such an action
// (package MODE-AUTO), and its decisions come through Enter.
package mode
