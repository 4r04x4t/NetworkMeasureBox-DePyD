package lite

import (
	"io"
	"sync"
)

// The system routes of the page (package RTUI2): the firmware update and the factory reset.
// The server parses and streams only; what is done is the daemon's (Actions, Uploader), and
// every route needs a session and its own Origin like the other actions. The image is the one
// body the server does not read into memory: the upload route hands the daemon the connection's
// reader, bounded to the request's Content-Length, and the daemon copies it on as it comes.

// MaxUpload is the largest body of the upload route: the router's firmware partition.
const MaxUpload = 8126464

// The fixed fields of the system forms besides the password.
var (
	fwPrepareFields = []string{"size", "sig"}
	factoryFields   = []string{"word"}
)

// UploadRequest is one upload as the daemon gets it: Body gives exactly Size bytes or fails;
// Tick must be called after each piece read (it re-arms the connection's idle timer).
type UploadRequest struct {
	Session uint64
	Size    int64
	Body    io.Reader
	Tick    func()
}

// Uploader is an Actions that takes the firmware image; an Actions without it answers 404.
type Uploader interface {
	Upload(r UploadRequest) ActionAnswer
}

// upload serves the streamed image: the form's type, a length, then the daemon. The write timer
// of the answer is stopped while the body comes; the idle timer is re-armed at every piece, so
// a client that stops sending ends the connection after idleTimeout.
func (s *Server) upload(x exchange) bool {
	up, ok := s.cfg.Actions.(Uploader)
	switch {
	case s.cfg.Actions == nil || !ok:
		refuse(x.w, &x.req, &errNotFound, false, 0)
		return false
	case !x.req.octets || x.req.length < 1:
		refuse(x.w, &x.req, &errBadReq, false, 0)
		return false
	}
	x.stopWrite()
	idle := &idleTimer{arm: func() func() bool { return s.cfg.Clock.AfterFunc(idleTimeout, func() { _ = x.c.Close() }) }}
	idle.tick()
	ans := up.Upload(UploadRequest{Session: sessionKey(x.req.token), Size: int64(x.req.length),
		Body: io.LimitReader(x.br, int64(x.req.length)), Tick: idle.tick})
	idle.stop()
	stop := s.cfg.Clock.AfterFunc(writeTimeout, func() { _ = x.c.Close() })
	writeAction(x.w, &x.req, &ans)
	_ = x.w.Flush() // the connection ends after this answer (request.go): an error ends nothing more
	stop()
	return false
}

// idleTimer is the upload's idle timer: tick stops the running one and arms a new one.
type idleTimer struct {
	mu      sync.Mutex
	arm     func() func() bool
	running func() bool
}

func (t *idleTimer) tick() {
	t.mu.Lock()
	if t.running != nil {
		t.running()
	}
	t.running = t.arm()
	t.mu.Unlock()
}

func (t *idleTimer) stop() {
	t.mu.Lock()
	if t.running != nil {
		t.running()
	}
	t.running = nil
	t.mu.Unlock()
}
