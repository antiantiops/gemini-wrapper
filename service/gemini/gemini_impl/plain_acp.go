package gemini_impl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const (
	acpAttachmentDirPrefix = "openai-chat-attachments-"
	acpIDInitialize        = 1
	acpIDSessionNew        = 2
	acpIDSessionSetModel   = 3
	acpIDSessionPrompt     = 4
)

var (
	acpImageNameRe = regexp.MustCompile(`^image-[0-9]+\.(jpg|png|gif|webp)$`)
	acpAudioNameRe = regexp.MustCompile(`^audio-[0-9]+\.(wav|mp3|mp4)$`)
)

type acpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type acpEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type acpContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

type acpSessionNewResult struct {
	SessionID string `json:"sessionId"`
}

type acpPromptResult struct {
	StopReason string `json:"stopReason"`
}

type acpUpdateParams struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		SessionUpdate string `json:"sessionUpdate"`
		Content       struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"update"`
}

func plainACP(ctx context.Context, question, modelName string, paths []string, emit func(StreamEvent) error) error {
	promptText, mediaBlocks, err := prepareACPAttachments(question, paths)
	if err != nil {
		return err
	}

	timeout := parseEnvSeconds("ANTIGRAVITY_CLI_TIMEOUT_SECONDS", 300)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "plain-acp-*")
	if err != nil {
		return errors.New("acp: failed to create temp directory")
	}
	defer os.RemoveAll(dir)

	cli := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if cli == "" {
		cli = "agy"
	}

	cmd := exec.CommandContext(runCtx, cli, "acp", "--agent", plainAgentName, "--sandbox", "--stdio")
	cmd.Dir = dir
	cmd.Env = plainEnv()
	privateProcess(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("acp: failed to open stdin pipe")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return errors.New("acp: failed to open stdout pipe")
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return errors.New("acp: failed to start process")
	}

	// Ensure child process is terminated and reaped on every exit path.
	closed := false
	closeProcess := func(kill bool) error {
		if closed {
			return nil
		}
		closed = true
		_ = stdin.Close()
		if kill && cmd.Process != nil {
			_ = cmd.Cancel()
		}
		return cmd.Wait()
	}
	defer func() {
		if !closed {
			cancel()
			_ = closeProcess(true)
		}
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamRecordSize)

	send := func(id int, method string, params any) error {
		b, err := json.Marshal(acpRequest{
			JSONRPC: "2.0",
			ID:      id,
			Method:  method,
			Params:  params,
		})
		if err != nil {
			return errors.New("acp: failed to encode request")
		}
		b = append(b, '\n')
		if _, err := stdin.Write(b); err != nil {
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			return errors.New("acp: failed to write request")
		}
		return nil
	}

	var emitted bool
	waitResp := func(expectedID int, sessionID string, allowStream bool) (json.RawMessage, error) {
		for scanner.Scan() {
			if runCtx.Err() != nil {
				return nil, runCtx.Err()
			}
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var env acpEnvelope
			if err := json.Unmarshal(line, &env); err != nil {
				return nil, errors.New("acp: malformed json line")
			}
			hasID := len(bytes.TrimSpace(env.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(env.ID), []byte("null"))

			// Reject any server-initiated RPC request (id + method).
			if hasID && env.Method != "" {
				return nil, errors.New("acp: server request rejected")
			}
			// Reject any JSON-RPC error payload.
			if len(bytes.TrimSpace(env.Error)) > 0 && !bytes.Equal(bytes.TrimSpace(env.Error), []byte("null")) {
				return nil, errors.New("acp: rpc error response")
			}

			// Handle notifications.
			if env.Method != "" {
				if env.Method == "session/update" {
					var upd acpUpdateParams
					if err := json.Unmarshal(env.Params, &upd); err != nil {
						return nil, errors.New("acp: malformed session update")
					}
					switch upd.Update.SessionUpdate {
					case "tool_call", "tool_call_update":
						return nil, errors.New("acp: tool call rejected")
					case "agent_message_chunk":
						if !allowStream || sessionID == "" || upd.SessionID != sessionID {
							continue
						}
						if upd.Update.Content.Type == "text" && upd.Update.Content.Text != "" {
							emitted = true
							if emit != nil {
								if err := emit(StreamEvent{Type: "delta", Delta: upd.Update.Content.Text}); err != nil {
									return nil, err
								}
							}
						}
					default:
						if strings.Contains(upd.Update.SessionUpdate, "tool_call") {
							return nil, errors.New("acp: tool call rejected")
						}
						// Ignore thoughts and other benign updates.
					}
					continue
				}
				if strings.Contains(env.Method, "tool_call") {
					return nil, errors.New("acp: tool call rejected")
				}
				continue
			}

			if !hasID {
				return nil, errors.New("acp: missing response id")
			}
			var gotID int
			if err := json.Unmarshal(env.ID, &gotID); err != nil || gotID != expectedID {
				return nil, errors.New("acp: unexpected response id")
			}
			return env.Result, nil
		}
		if runCtx.Err() != nil {
			return nil, runCtx.Err()
		}
		if err := scanner.Err(); err != nil {
			return nil, errors.New("acp: stream read error")
		}
		return nil, errors.New("acp: unexpected eof")
	}

	if err := send(acpIDInitialize, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	}); err != nil {
		return err
	}
	if _, err := waitResp(acpIDInitialize, "", false); err != nil {
		return err
	}

	if err := send(acpIDSessionNew, "session/new", map[string]any{
		"cwd":        dir,
		"mcpServers": []any{},
	}); err != nil {
		return err
	}
	newResRaw, err := waitResp(acpIDSessionNew, "", false)
	if err != nil {
		return err
	}
	var newRes acpSessionNewResult
	if err := json.Unmarshal(newResRaw, &newRes); err != nil || strings.TrimSpace(newRes.SessionID) == "" {
		return errors.New("acp: missing session id")
	}
	sessionID := newRes.SessionID

	if resolvedModel, ok := resolveModelName(modelName); ok {
		if err := send(acpIDSessionSetModel, "session/set_model", map[string]any{
			"sessionId": sessionID,
			"modelId":   resolvedModel,
		}); err != nil {
			return err
		}
		if _, err := waitResp(acpIDSessionSetModel, sessionID, false); err != nil {
			return err
		}
	}

	prompt := make([]acpContentBlock, 0, 1+len(mediaBlocks))
	prompt = append(prompt, acpContentBlock{Type: "text", Text: promptText})
	prompt = append(prompt, mediaBlocks...)

	if err := send(acpIDSessionPrompt, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    prompt,
	}); err != nil {
		return err
	}
	promptResRaw, err := waitResp(acpIDSessionPrompt, sessionID, true)
	if err != nil {
		return err
	}
	var promptRes acpPromptResult
	if err := json.Unmarshal(promptResRaw, &promptRes); err != nil {
		return errors.New("acp: malformed prompt result")
	}
	if promptRes.StopReason != "end_turn" {
		return errors.New("acp: unexpected stop reason")
	}
	if !emitted {
		return errors.New("acp: empty response")
	}

	if err := closeProcess(false); err != nil {
		if runCtx.Err() != nil {
			return runCtx.Err()
		}
		return errors.New("acp: process exited with error")
	}
	return nil
}

func prepareACPAttachments(question string, paths []string) (string, []acpContentBlock, error) {
	text := question
	if len(paths) == 0 {
		return text, nil, nil
	}

	tempRoot := filepath.Clean(os.TempDir())
	resolvedTempRoot, err := filepath.EvalSymlinks(tempRoot)
	if err != nil {
		resolvedTempRoot = tempRoot
	}

	blocks := make([]acpContentBlock, 0, len(paths))
	for i, rawPath := range paths {
		kind, mimeType, cleanPath, err := validateACPAttachmentPath(rawPath, tempRoot, resolvedTempRoot)
		if err != nil {
			return "", nil, err
		}
		data, err := readRegularNoFollow(cleanPath)
		if err != nil {
			return "", nil, errors.New("acp: failed to read attachment")
		}
		label := fmt.Sprintf("[attachment %d: %s]", i+1, filepath.Base(cleanPath))
		text = strings.ReplaceAll(text, "@"+rawPath, label)
		blocks = append(blocks, acpContentBlock{
			Type:     kind,
			MimeType: mimeType,
			Data:     base64.StdEncoding.EncodeToString(data),
		})
	}
	return text, blocks, nil
}

func validateACPAttachmentPath(rawPath, tempRoot, resolvedTempRoot string) (string, string, string, error) {
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		return "", "", "", errors.New("acp: invalid attachment path")
	}
	if !filepath.IsAbs(rawPath) {
		return "", "", "", errors.New("acp: attachment path must be absolute")
	}
	clean := filepath.Clean(rawPath)
	if clean != rawPath {
		return "", "", "", errors.New("acp: attachment path not canonical")
	}

	rel, err := filepath.Rel(tempRoot, clean)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", "", "", errors.New("acp: attachment outside temp root")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 {
		return "", "", "", errors.New("acp: invalid attachment depth")
	}
	dirName, fileName := parts[0], parts[1]
	if !strings.HasPrefix(dirName, acpAttachmentDirPrefix) || len(dirName) <= len(acpAttachmentDirPrefix) {
		return "", "", "", errors.New("acp: invalid attachment directory")
	}

	kind, mimeType, ok := classifyACPAttachment(fileName)
	if !ok {
		return "", "", "", errors.New("acp: unsupported attachment filename")
	}

	parentPath := filepath.Join(tempRoot, dirName)
	pinfo, err := os.Lstat(parentPath)
	if err != nil || pinfo.Mode()&os.ModeSymlink != 0 || !pinfo.IsDir() {
		return "", "", "", errors.New("acp: invalid attachment directory")
	}
	resolvedParent, err := filepath.EvalSymlinks(parentPath)
	if err != nil || resolvedParent != filepath.Join(resolvedTempRoot, dirName) {
		return "", "", "", errors.New("acp: attachment directory resolves outside temp root")
	}

	finfo, err := os.Lstat(clean)
	if err != nil || finfo.Mode()&os.ModeSymlink != 0 || !finfo.Mode().IsRegular() {
		return "", "", "", errors.New("acp: attachment must be regular non-symlink file")
	}
	return kind, mimeType, clean, nil
}

func classifyACPAttachment(name string) (string, string, bool) {
	switch {
	case acpImageNameRe.MatchString(name):
		switch filepath.Ext(name) {
		case ".jpg":
			return "image", "image/jpeg", true
		case ".png":
			return "image", "image/png", true
		case ".gif":
			return "image", "image/gif", true
		case ".webp":
			return "image", "image/webp", true
		}
	case acpAudioNameRe.MatchString(name):
		switch filepath.Ext(name) {
		case ".wav":
			return "audio", "audio/wav", true
		case ".mp3":
			return "audio", "audio/mpeg", true
		case ".mp4":
			return "audio", "audio/mp4", true
		}
	}
	return "", "", false
}

func readRegularNoFollow(path string) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, errors.New("file changed during open")
	}
	return io.ReadAll(f)
}
