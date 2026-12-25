package gemini_impl

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"
)

func newWarmTestSession(t *testing.T) (*ToolSession, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "cat")
	privateProcess(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	return &ToolSession{
		cmd: cmd, in: in, KeepWarm: true, valid: true, plain: true,
		attempt: 1, id: "123e4567-e89b-12d3-a456-426614174000", dir: t.TempDir(),
	}, cancel
}

func TestWarmParkTakeOnceConcurrent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s, childCancel := newWarmTestSession(t)
	defer childCancel()
	s.bind(ctx)
	h := s.park(time.Minute)
	if h == nil {
		cancel()
		t.Fatal("park returned nil")
	}
	if s.cmd != nil || s.in != nil || s.dir != "" {
		cancel()
		t.Fatal("park did not detach process fields")
	}
	cancel()
	const workers = 16
	var wg sync.WaitGroup
	got := make(chan *ToolSession, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got <- h.take()
		}()
	}
	wg.Wait()
	close(got)
	var taken *ToolSession
	count := 0
	for s := range got {
		if s != nil {
			count++
			taken = s
		}
	}
	if count != 1 {
		t.Fatalf("take succeeded %d times, want 1", count)
	}
	if err := taken.cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("parked process not alive: %v", err)
	}
	taken.reset()
	if taken.cmd != nil || taken.dir != "" {
		t.Fatal("reset did not clear process and directory")
	}
}

func TestWarmSlotCap(t *testing.T) {
	handles := make([]*WarmHandle, 0, 4)
	for i := 0; i < 4; i++ {
		s, cancel := newWarmTestSession(t)
		defer cancel()
		h := s.park(time.Minute)
		if h == nil {
			t.Fatalf("park %d returned nil before cap", i+1)
		}
		handles = append(handles, h)
	}
	s, cancel := newWarmTestSession(t)
	defer cancel()
	if h := s.park(time.Minute); h != nil {
		h.Discard()
		t.Fatal("fifth park succeeded; want nil at cap")
	}
	for _, h := range handles {
		h.Discard()
	}
}

func TestWarmTTLDiscardsAndRemovesDirectory(t *testing.T) {
	s, cancel := newWarmTestSession(t)
	defer cancel()
	dir := s.dir
	h := s.park(10 * time.Millisecond)
	if h == nil {
		t.Fatal("park returned nil")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("TTL did not remove session directory within 2s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.take() != nil {
		t.Fatal("expired handle still contained session")
	}
}
