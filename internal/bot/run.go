package bot

import (
	"context"
	"os"
)

// Exit codes of Run.
const (
	ExitOK    = 0
	ExitPanic = 70
)

// Run is the daemon loop (brief 5.3): a tick every second until a stop signal. SIGTERM and
// SIGINT cut the open request, the queue is forgotten, and Run returns ExitOK. A panic in the
// loop is one bot_panic line without the panic's text and ExitPanic.
func Run(cfg Config, stop <-chan os.Signal) (code int) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		select {
		case <-stop:
			close(stopped)
			cancel()           // ends the open status call and request
			cfg.Sender.Close() // and wakes a blocked read at once
		case <-ctx.Done():
		}
	}()
	defer func() {
		if recover() != nil {
			cfg.Sender.Close()
			cfg.Log.Emit(LevelErr, EventPanic)
			code = ExitPanic
		}
	}()
	e := NewEngine(cfg)
	cfg.Log.Emit(LevelInfo, EventStart, Count("chats", int64(len(cfg.Chats))))
	ticker := cfg.Clock.NewTicker(TickPeriod)
	defer ticker.Stop()
	for {
		e.Tick(ctx)
		select {
		case <-stopped:
			cfg.Sender.Close()
			cfg.Log.Emit(LevelInfo, EventStop, Count("sent", e.Sent()), Count("waiting", int64(e.Waiting())))
			return ExitOK
		case <-ticker.C():
		}
	}
}
