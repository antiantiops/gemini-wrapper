package gemini_impl

import (
	"golang.org/x/sys/unix"
	"os"
	"sync"
	"time"
)

var warmSlots = make(chan struct{}, 4)

type WarmHandle struct {
	mu    sync.Mutex
	timer *time.Timer
	saved *ToolSession
}

func (t *ToolSession) Park() *WarmHandle {
	return t.park(time.Minute)
}

func (t *ToolSession) park(ttl time.Duration) *WarmHandle {
	if t == nil || !t.KeepWarm || !t.valid || !t.plain || t.attempt != 1 || t.RecoveryOnly || !conversationID.MatchString(t.id) || t.cmd == nil {
		return nil
	}
	select {
	case warmSlots <- struct{}{}:
	default:
		return nil
	}

	t.detach()
	if t.path != "" && os.Remove(t.path) != nil {
		<-warmSlots
		return nil
	}
	saved := &ToolSession{
		cmd:  t.cmd,
		in:   t.in,
		scan: t.scan,
		dir:  t.dir,

		id:        t.id,
		model:     t.model,
		acpNext:   t.acpNext,
		acpStderr: t.acpStderr,
	}
	t.cmd = nil
	t.in = nil
	t.scan = nil
	t.dir = ""
	t.path = ""

	h := &WarmHandle{saved: saved}
	h.mu.Lock()
	h.timer = time.AfterFunc(ttl, h.Discard)
	h.mu.Unlock()
	return h
}

func (h *WarmHandle) take() *ToolSession {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.saved == nil {
		return nil
	}
	saved := h.saved
	h.saved = nil
	if h.timer != nil {
		h.timer.Stop()
	}
	<-warmSlots
	// A disconnected stdin pipe means the process exited while idle. Reap
	// before reopening the conversation, never after sending the delta.
	if f, ok := saved.in.(*os.File); ok {
		fd := []unix.PollFd{{Fd: int32(f.Fd())}}
		if n, err := unix.Poll(fd, 0); err != nil || n != 0 {
			saved.reset()
			return nil
		}
	}
	return saved
}

func (h *WarmHandle) Discard() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.saved != nil {
		h.timer.Stop()
		h.saved.reset()
		h.saved = nil
		<-warmSlots
	}
}
