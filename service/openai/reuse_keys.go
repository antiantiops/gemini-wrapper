package openai

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	appmiddleware "gemini-wrapper/middleware"
	"gemini-wrapper/model"
	"gemini-wrapper/service/gemini/gemini_impl"
	"log/slog"
	"os"
	"strings"
	"time"
)

// Hash message boundaries, not the flattened prompt. Temp names vary; position
// is hashed here and the saved upload bytes are checked by mediaReady.
func reuseKeys(scope [32]byte, req model.OpenAIChatCompletionRequest) ([][32]byte, bool) {
	msgs := req.Messages
	req.Messages = nil
	req.Stream = false
	h := sha256.New()
	h.Write(scope[:])
	enc := json.NewEncoder(h)
	if enc.Encode(req) != nil || enc.Encode(len(req.PreparedPaths)) != nil {
		return nil, false
	}
	keys := make([][32]byte, len(msgs)+1)
	copy(keys[0][:], h.Sum(nil))
	file := 0
	for i, m := range msgs {
		if m.Role == "assistant" && m.Content == "" {
			m.Content = nil
		}
		m.ToolCalls = append([]model.OpenAIToolCall(nil), m.ToolCalls...)
		for j := range m.ToolCalls {
			c := &m.ToolCalls[j]
			c.Index = nil
			var b bytes.Buffer
			if json.Compact(&b, []byte(c.Function.Arguments)) != nil {
				return nil, false
			}
			c.Function.Arguments = b.String()
		}
		if parts, ok := m.Content.([]any); ok && file < len(req.PreparedPaths) {
			cp := append([]any(nil), parts...)
			for j, v := range cp {
				obj, _ := v.(map[string]any)
				if file < len(req.PreparedPaths) && obj["type"] == "text" && obj["text"] == "@"+req.PreparedPaths[file] {
					enc.Encode([3]int{i, j, file})
					cp[j] = nil
					file++
				}
			}
			m.Content = cp
		}
		if enc.Encode(m) != nil {
			return nil, false
		}
		copy(keys[i+1][:], h.Sum(nil))
	}
	return keys, file == len(req.PreparedPaths)
}

type reusePlan struct {
	continuation
	enabled bool
	scope   [32]byte
	delta   string
}

// Accept only complete tool cycles, never changed instructions or partial results.
func toolTail(msgs []model.OpenAIChatMessage) bool {
	pending := map[string]bool{}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			if len(pending) != 0 || len(m.ToolCalls) == 0 {
				return false
			}
			for _, c := range m.ToolCalls {
				if c.ID == "" || pending[c.ID] {
					return false
				}
				pending[c.ID] = true
			}
		case "tool":
			if !pending[m.ToolCallID] || len(m.ToolCalls) != 0 {
				return false
			}
			delete(pending, m.ToolCallID)
		default:
			return false
		}
	}
	return len(pending) == 0
}
func (a *AntigravityAdapter) planReuse(ctx context.Context, req model.OpenAIChatCompletionRequest, size int) reusePlan {
	p := reusePlan{continuation: continuation{masks: make(map[string]string)}}
	scope, ok := appmiddleware.ReuseScope(ctx)
	if !ok || os.Getenv("ANTIGRAVITY_SESSION_REUSE") == "false" || strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Model) == "antigravity-default" || size <= 128*1024 || len(req.PreparedPaths) == 0 && size <= 250*1024 {
		return p
	}
	keys, ok := reuseKeys(scope, req)
	if !ok {
		return p
	}
	p.enabled = true
	p.scope = scope
	var candidates [][32]byte
	var positions []int
	for i := len(req.Messages) - 2; i >= 0 && len(candidates) < 8; i-- {
		m := req.Messages[i]
		if m.Role == "assistant" && len(m.ToolCalls) > 0 && strings.HasPrefix(m.ToolCalls[0].ID, "call_gw_") {
			if !toolTail(req.Messages[i:]) {
				break
			}
			candidates = append(candidates, keys[i+1])
			positions = append(positions, i)
		}
	}
	c, j := a.reuse.take(candidates)
	if j < 0 {
		slog.Info("reuse_miss")
		return p
	}
	i := positions[j]
	mapping := make([]string, len(req.Messages[i].ToolCalls))
	for k, call := range req.Messages[i].ToolCalls {
		mapping[k] = call.ID
	}
	ids, _ := json.Marshal(mapping)
	p.delta = "Continue the previous request with the same client tool contract. Your previous tool call IDs in order are now " + string(ids) + ". Only the client executes tools. Here are subsequent messages:\n" + buildPromptFromMessages(req.Messages[i+1:])
	p.continuation = c
	return p
}
func (a *AntigravityAdapter) remember(p reusePlan, req model.OpenAIChatCompletionRequest, id string, calls []model.OpenAIToolCall) {
	if id == "" || len(p.masks) > 128 {
		return
	}
	// Random client-visible IDs bind the next history to this particular reply,
	// even when different clients behind the router share the same API key.
	for i := range calls {
		calls[i].ID = "call_gw_" + rand.Text()
	}
	req.Messages = append(req.Messages[:len(req.Messages):len(req.Messages)], model.OpenAIChatMessage{Role: "assistant", ToolCalls: calls})
	keys, ok := reuseKeys(p.scope, req)
	if ok {
		a.reuse.put(keys[len(keys)-1], continuation{id: id, masks: p.masks})
	}
}
func (p reusePlan) resume(ctx context.Context, b *gemini_impl.GeminiService, t *gemini_impl.ToolSession, q, name string, paths []string) (string, *model.GeminiStatus, error) {
	start := time.Now()
	child, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	answer, err := b.ResumeDelta(child, t, p.id, q, name, paths)
	slog.Info("reuse_delta", "bytes", len(q), "media", len(paths) > 0, "elapsed_ms", time.Since(start).Milliseconds(), "ok", err == nil)
	return answer, nil, err
}
