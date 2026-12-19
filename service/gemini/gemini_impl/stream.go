package gemini_impl

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"gemini-wrapper/model"
)

type StreamEvent struct {
	Type     string
	Delta    string
	RawEvent map[string]interface{}
}

const maxStreamRecordSize = 4 * 1024 * 1024

type boundedWriter struct {
	b   strings.Builder
	max int
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if w.b.Len() < w.max {
		remain := w.max - w.b.Len()
		if len(p) > remain {
			w.b.Write(p[:remain])
		} else {
			w.b.Write(p)
		}
	}
	return len(p), nil
}

// Stream runs agy in documented NDJSON mode. It bypasses result caching and
// singleflight because a stream belongs to exactly one HTTP consumer.
func (s *GeminiService) Stream(ctx context.Context, question, modelName string, emit func(StreamEvent) error) (*model.GeminiStatus, error) {
	return s.stream(ctx, question, modelName, emit, false)
}

// StreamClientTools keeps the OpenAI client-tool route sandboxed regardless of
// native-agent permission settings. Native tool events are rejected by the adapter.
func (s *GeminiService) StreamClientTools(ctx context.Context, question, modelName string, emit func(StreamEvent) error) (*model.GeminiStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, parseEnvSeconds("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", 300))
	defer cancel()
	return s.stream(ctx, question, modelName, emit, true)
}

func (s *GeminiService) stream(ctx context.Context, question, modelName string, emit func(StreamEvent) error, clientTools bool) (*model.GeminiStatus, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return nil, fmt.Errorf("question is required")
	}
	const maxArgvPromptBytes = 100 * 1024
	promptArg := question
	var mcpPrompt *promptMCP
	if clientTools && len(question) > maxArgvPromptBytes {
		var err error
		mcpPrompt, err = newPromptMCP(question)
		if err != nil {
			return nil, err
		}
		defer mcpPrompt.Cleanup()
		promptArg = mcpPrompt.Prompt()
	} else if len(question) > maxArgvPromptBytes {
		tmpFile, err := os.CreateTemp("", "agy-prompt-*.txt")
		if err != nil {
			return nil, fmt.Errorf("failed to create temp file for prompt: %w", err)
		}
		promptTmpFile := tmpFile.Name()
		defer os.Remove(promptTmpFile)
		if _, err := tmpFile.WriteString(question); err != nil {
			_ = tmpFile.Close()
			return nil, fmt.Errorf("failed to write prompt to temp file: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return nil, fmt.Errorf("failed to close temp file for prompt: %w", err)
		}
		promptArg = "@" + promptTmpFile
	}
	args := []string{"--print", promptArg, "--output-format", "stream-json"}
	if mcpPrompt != nil {
		settings, err := mcpPrompt.SettingsJSON()
		if err != nil {
			return nil, err
		}
		args = append(args, "--settings", string(settings), "--no-server")
	}
	if resolved, ok := resolveModelName(modelName); ok {
		args = append(args, "--model", resolved)
	}
	if !clientTools && parseEnvBool("ANTIGRAVITY_SKIP_PERMISSIONS", false) {
		args = append(args, "--dangerously-skip-permissions")
	}
	if clientTools || parseEnvBool("ANTIGRAVITY_SANDBOX", true) {
		args = append(args, "--sandbox")
	}
	cli := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if cli == "" {
		cli = "agy"
	}
	cmd := exec.CommandContext(ctx, cli, args...)
	if mcpPrompt != nil {
		cmd.Dir = mcpPrompt.Workspace()
	} else if workDir := strings.TrimSpace(os.Getenv("ANTIGRAVITY_WORKDIR")); workDir != "" {
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			cmd.Dir = workDir
		}
	}
	home := strings.TrimSpace(os.Getenv("ANTIGRAVITY_HOME"))
	if home == "" {
		home = "/app"
	}
	config := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONFIG_DIR"))
	if config == "" {
		config = "/app/.gemini"
	}
	cmd.Env = append(os.Environ(), "HOME="+home, "ANTIGRAVITY_CONFIG_DIR="+config, "XDG_CONFIG_HOME="+home)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var stderrBuf boundedWriter
	stderrBuf.max = 64 * 1024
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stderrBuf, stderr)
	}()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxStreamRecordSize)
	abort := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		wg.Wait()
	}
	hasText := false
	for scanner.Scan() {
		event, err := parseAgyStreamEvent(scanner.Bytes())
		if err != nil {
			abort()
			return nil, err
		}
		// AGY also supplies its complete answer in the terminal result. Use
		// it only if no usable text delta was received, avoiding duplicates.
		if !hasText && event.Type == "result" {
			if result, ok := event.RawEvent["result"].(map[string]interface{}); ok {
				if state, _ := result["status"].(string); strings.EqualFold(state, "SUCCESS") {
					if text, ok := result["response"].(string); ok && strings.TrimSpace(text) != "" {
						event.Delta = text
					}
				}
			}
		}
		if strings.TrimSpace(event.Delta) != "" {
			hasText = true
		}
		if mcpPrompt != nil {
			if err := mcpPrompt.Observe(event); err != nil {
				abort()
				return nil, err
			}
			continue
		}
		if err := emit(event); err != nil {
			abort()
			return nil, err
		}
	}
	if err := scanner.Err(); err != nil {
		abort()
		return nil, err
	}
	err = cmd.Wait()
	wg.Wait()
	if err != nil {
		if out := strings.TrimSpace(stderrBuf.b.String()); out != "" {
			return nil, fmt.Errorf("antigravity stream failed: %w: %s", err, out)
		}
		return nil, fmt.Errorf("antigravity stream failed: %w", err)
	}
	if mcpPrompt != nil {
		event, err := mcpPrompt.Finish()
		if err != nil {
			return nil, err
		}
		if err := emit(event); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func parseAgyStreamEvent(line []byte) (StreamEvent, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal(line, &raw); err != nil {
		return StreamEvent{}, fmt.Errorf("invalid antigravity stream event: %w", err)
	}
	eventType, _ := raw["event"].(string)
	event := StreamEvent{Type: eventType, RawEvent: raw}
	if nested, ok := raw["step_update"].(map[string]interface{}); ok {
		if delta, ok := nested["text_delta"].(string); ok {
			event.Delta = delta
		}
	}
	if result, ok := raw["result"].(map[string]interface{}); ok {
		if state, _ := result["status"].(string); strings.EqualFold(state, "ERROR") || strings.EqualFold(state, "FAILED") {
			return event, fmt.Errorf("antigravity returned %s", state)
		}
	}
	return event, nil
}
