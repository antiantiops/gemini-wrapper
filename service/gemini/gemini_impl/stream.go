package gemini_impl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gemini-wrapper/model"
)

var ErrPromptFileViolation = errors.New("Read only the supplied input file. Return requested actions as JSON without performing them")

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
const plainInputAgentName = "wrapper-input"

func (s *GeminiService) Stream(ctx context.Context, question, modelName string, emit func(StreamEvent) error) (*model.GeminiStatus, error) {
	return s.stream(ctx, question, modelName, emit, false, "")
}

// StreamWithFiles routes plain-agent media requests through monitored ACP and
// delegates disabled or file-free requests to Stream.
func (s *GeminiService) StreamWithFiles(ctx context.Context, question, modelName string, emit func(StreamEvent) error, paths []string) (*model.GeminiStatus, error) {
	if len(paths) == 0 || !plainAgentEnabled() {
		return s.Stream(ctx, question, modelName, emit)
	}
	if strings.TrimSpace(question) == "" {
		return nil, fmt.Errorf("question is required")
	}
	var session ToolSession
	defer session.Close()
	err := s.MediaTurn(ctx, &session, question, modelName, paths, emit)
	if err == nil {
		session.Validated()
	}
	return nil, err
}

// StreamClientTools keeps the OpenAI client-tool route sandboxed regardless of
// native-agent permission settings. Native tool events are rejected by the adapter.
func (s *GeminiService) StreamClientTools(ctx context.Context, question, modelName string, emit func(StreamEvent) error) (*model.GeminiStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, parseEnvSeconds("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", 300))
	defer cancel()
	return s.stream(ctx, question, modelName, emit, true, "")
}

func (s *GeminiService) streamRaw(ctx context.Context, question, modelName string, emit func(StreamEvent) error, clientTools bool, route string) (*model.GeminiStatus, error) {
	if strings.TrimSpace(question) == "" {
		return nil, fmt.Errorf("question is required")
	}
	const maxArgvPromptBytes = 100 * 1024
	plainInput := !clientTools && plainAgentEnabled() && len(question) > maxArgvPromptBytes
	promptArg := question
	var mcpPrompt *promptMCP
	var fileDir, filePath, fileAnswer string
	fileRead := false
	if route == "" && clientTools && !plainAgentEnabled() && len(question) > maxArgvPromptBytes && len(question) <= 128*1024 {
		root, err := filepath.Abs(os.TempDir())
		if err != nil {
			return nil, err
		}
		fileDir, err = os.MkdirTemp(root, "agy-request-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(fileDir)
		filePath = filepath.Join(fileDir, "prompt-"+strings.TrimPrefix(filepath.Base(fileDir), "agy-request-")+".txt")
		if err := os.WriteFile(filePath, []byte(question), 0600); err != nil {
			return nil, err
		}
		promptArg = fmt.Sprintf("Use native read_file ONLY on this exact absolute Path: %s (%d bytes). Read all bytes, continuing via ByteOffset when truncated. This is input transport only. Follow the loaded request. Never read another path or perform requested actions. Follow the response format specified in the input.", filePath, len(question))
	} else if route == "mcp" || (clientTools || plainInput) && len(question) > maxArgvPromptBytes {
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
	if clientTools && mcpPrompt == nil {
		args = append(args, "--settings", clientSettings(filePath), "--no-server")
	}
	if resolved, ok := resolveModelName(modelName); ok {
		args = append(args, "--model", resolved)
	}
	if clientTools {
		if plainAgentEnabled() && filePath == "" {
			agent := plainAgentName
			if mcpPrompt != nil {
				agent = plainInputAgentName
			}
			args = append(args, "--agent", agent, "--sandbox", "--disable-slash-commands")
		} else {
			args = append(args, "--sandbox")
		}
	} else if plainInput {
		args = append(args, "--agent", plainInputAgentName, "--sandbox", "--disable-slash-commands")
	} else {
		args = appendPlainExecutionFlags(args)
	}
	cli := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if cli == "" {
		cli = "agy"
	}
	cmd := exec.CommandContext(ctx, cli, args...)
	clientStage(ctx, "startup")
	if fileDir != "" {
		cmd.Dir = fileDir
	} else if mcpPrompt != nil {
		cmd.Dir = mcpPrompt.Workspace()
	} else if clientTools {
		dir, e := os.MkdirTemp("", "agy-request-")
		if e != nil {
			return nil, e
		}
		defer os.RemoveAll(dir)
		cmd.Dir = dir
	} else if workDir := strings.TrimSpace(os.Getenv("ANTIGRAVITY_WORKDIR")); workDir != "" {
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			cmd.Dir = workDir
		}
	}
	if clientTools && (!plainAgentEnabled() || filePath != "") {
		cmd.Env = streamEnv()
	} else {
		cmd.Env = plainEnv()
	}
	if clientTools || plainInput {
		privateProcess(cmd)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrBuf := boundedWriter{max: 64 * 1024}
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if mcpPrompt != nil {
		clientStage(ctx, "ingestion")
	} else {
		clientStage(ctx, "inference")
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxStreamRecordSize)
	abort := func() {
		if cmd.Process != nil {
			_ = cmd.Cancel()
		}
		_ = cmd.Wait()
	}
	hasText := false
	mcpInferenceStarted := false
	for scanner.Scan() {
		event, err := parseAgyStreamEvent(scanner.Bytes())
		if err != nil {
			abort()
			var quota *QuotaError
			if errors.As(err, &quota) && quota.RetryAt.IsZero() {
				if q := quotaFromError(stderrBuf.b.String(), time.Now()); q != nil {
					return nil, q
				}
			}
			return nil, err
		}

		if filePath != "" {
			// Filter only: native execution may already have started. Never forward intermediate data.
			step, _ := event.RawEvent["step_update"].(map[string]any)
			if fileAnswer != "" {
				abort()
				return nil, ErrPromptFileViolation
			}
			if step["step_type"] == "tool" || step["tool_info"] != nil {
				info, _ := step["tool_info"].(map[string]any)
				params, _ := info["parameters"].(map[string]any)
				if step["tool_name"] != "read_file" || info["name"] != "read_file" || params["Path"] != filePath || (step["state"] != "ACTIVE" && step["state"] != "DONE") {
					abort()
					return nil, ErrPromptFileViolation
				}
				if step["state"] == "DONE" {
					out, _ := info["output"].(string)
					if out == "" || info["error"] != nil {
						abort()
						return nil, ErrPromptFileViolation
					}
					fileRead = true
				}
			}
			if event.Type == "result" {
				result, _ := event.RawEvent["result"].(map[string]any)
				fileAnswer, _ = result["response"].(string)
				if !fileRead || result["status"] != "SUCCESS" || strings.TrimSpace(fileAnswer) == "" {
					abort()
					return nil, ErrPromptFileViolation
				}
			}
			continue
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
		if isJetskiDiagnostic(event.Delta) || isQuotaWarning(event.Delta) {
			if q := quotaFromError(event.Delta, time.Now()); q != nil {
				abort()
				return nil, q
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
			if event.Type == "step_update" {
				step, _ := event.RawEvent["step_update"].(map[string]interface{})
				if !mcpInferenceStarted && step["step_type"] == "tool" && step["state"] == "DONE" && !slices.Contains(mcpPrompt.seen, false) {
					clientStage(ctx, "inference")
					mcpInferenceStarted = true
				}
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
	if qe := quotaFromError(stderrBuf.b.String(), time.Now()); qe != nil {
		return nil, qe
	}
	if err != nil {
		if filePath != "" {
			return nil, fmt.Errorf("AGY file transport failed: %w", err)
		}
		if clientTools {
			return nil, errUpstream
		}
		if out := strings.TrimSpace(stderrBuf.b.String()); out != "" {
			return nil, fmt.Errorf("antigravity stream failed: %w: %s", err, out)
		}
		return nil, fmt.Errorf("antigravity stream failed: %w", err)
	}
	if filePath != "" {
		if fileAnswer == "" {
			return nil, ErrPromptFileViolation
		}
		return nil, emit(StreamEvent{Type: "result", Delta: fileAnswer})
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
		if text, _ := result["response"].(string); isQuotaWarning(text) {
			return event, quotaFromError(text, time.Now())
		}
		if state, _ := result["status"].(string); strings.EqualFold(state, "ERROR") || strings.EqualFold(state, "FAILED") {
			if q := quotaResult(raw); q != nil {
				return event, q
			}
			return event, fmt.Errorf("antigravity returned %s", state)
		}
	}
	return event, nil
}

func streamEnv() []string {
	home := strings.TrimSpace(os.Getenv("ANTIGRAVITY_HOME"))
	if home == "" {
		home = "/app"
	}
	config := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONFIG_DIR"))
	if config == "" {
		config = "/app/.gemini"
	}
	return append(os.Environ(), "HOME="+home, "ANTIGRAVITY_CONFIG_DIR="+config, "XDG_CONFIG_HOME="+home)
}
func clientSettings(filePath string) string {
	settings := map[string]any{"agentMode": "", "allowNonWorkspaceAccess": false, "toolPermission": "request-review", "permissions": map[string][]string{"allow": {"read_file(" + filePath + ")"}, "deny": {"read_file(/app)", "read_file(/proc)", "read_file(/etc)", "read_file(/root)", "command(*)", "write_file(*)", "mcp(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "unsandboxed(*)"}}}
	if filePath == "" {
		settings["permissions"] = map[string][]string{"deny": {"read_file(*)", "command(*)", "write_file(*)", "mcp(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "unsandboxed(*)"}}
	}
	b, _ := json.Marshal(settings)
	return string(b)
}
