package agy_session

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"gemini-wrapper/service/gemini/gemini_impl"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

var ErrNotFound = errors.New("session not found")

type Event map[string]any

type CommandFactory func() (*exec.Cmd, error)

type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
	newCmd   CommandFactory
	quota    *gemini_impl.GeminiService
}

type session struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
	agyID   string
}

func NewManager() *Manager { return NewManagerWithFactory(defaultCommand) }

func NewManagerWithQuota(quota *gemini_impl.GeminiService) *Manager {
	m := NewManager()
	m.quota = quota
	return m
}

func NewManagerWithFactory(factory CommandFactory) *Manager {
	return &Manager{sessions: map[string]*session{}, newCmd: factory}
}

func defaultCommand() (*exec.Cmd, error) {
	binary := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if binary == "" {
		binary = "agy"
	}
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--print="}
	if os.Getenv("ANTIGRAVITY_SANDBOX") != "false" {
		args = append(args, "--sandbox")
	}
	cmd := exec.Command(binary, args...)
	home := envOr("ANTIGRAVITY_HOME", "/app")
	cmd.Env = append(os.Environ(), "HOME="+home, "ANTIGRAVITY_CONFIG_DIR="+envOr("ANTIGRAVITY_CONFIG_DIR", "/app/.gemini"), "XDG_CONFIG_HOME="+home)
	return cmd, nil
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func (m *Manager) Start() (string, Event, error) {
	cmd, err := m.newCmd()
	if err != nil {
		return "", nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	s := &session{cmd: cmd, stdin: stdin, scanner: newScanner(stdout)}
	init, err := s.next()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "", nil, fmt.Errorf("read agy init event: %w", err)
	}
	if init["event"] != "init" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "", nil, fmt.Errorf("expected agy init event, got %v", init["event"])
	}
	if conversation, ok := init["conversation_id"].(string); ok {
		s.agyID = conversation
	}
	id, err := newID()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "", nil, err
	}
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	return id, init, nil
}

func (m *Manager) Turn(ctx context.Context, id, content string, emit func(Event) error) error {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil {
		return ErrNotFound
	}
	s.mu.Lock()
	run := func() error { return s.turn(ctx, content, emit) }
	var err error
	if ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	if m.quota == nil {
		err = run()
	} else {
		err = m.quota.RunQuotaTurn("", run)
	}
	s.mu.Unlock()
	var quota *gemini_impl.QuotaError
	if errors.As(err, &quota) {
		return err
	}
	if err != nil {
		// If turn aborted, client disconnected, context canceled, or read failed,
		// the scanner stream is desynchronized or process died. Purge session.
		_ = m.Close(id)
	}
	return err
}

func (m *Manager) Exists(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[id]
	return ok
}

func (m *Manager) Close(id string) error {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s == nil {
		return ErrNotFound
	}
	return s.terminate()
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*session, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, s := range all {
		_ = s.terminate()
	}
}

func (s *session) terminate() error {
	_ = s.stdin.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	if err := s.cmd.Wait(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return err
		}
	}
	return nil
}

type nextResult struct {
	event Event
	err   error
}

func (s *session) turn(ctx context.Context, content string, emit func(Event) error) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("content is required")
	}
	request := map[string]any{"event": "user", "message": map[string]string{"role": "user", "content": content}}
	encoded, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if _, err = s.stdin.Write(append(encoded, '\n')); err != nil {
		return err
	}

	readCh := make(chan nextResult, 1)
	for {
		go func() {
			ev, err := s.next()
			readCh <- nextResult{event: ev, err: err}
		}()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-readCh:
			if res.err != nil {
				return res.err
			}
			if err := gemini_impl.SessionQuotaError(res.event); err != nil {
				return err
			}
			if err := emit(res.event); err != nil {
				return err
			}
			if res.event["event"] == "result" {
				return nil
			}
		}
	}
}

func (s *session) next() (Event, error) {
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			return nil, err
		}
		return nil, io.EOF
	}
	var event Event
	if err := json.Unmarshal(s.scanner.Bytes(), &event); err != nil {
		return nil, fmt.Errorf("decode agy event: %w", err)
	}
	return event, nil
}

func newScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	return scanner
}

func newID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}
