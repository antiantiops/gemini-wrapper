package gemini_impl

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const promptMCPChunkBytes = 8192

// promptMCP owns request-scoped prompt chunks and MCP server configuration.
type promptMCP struct {
	workspace  string
	serverName string
	chunks     int
	values     []string
	seen       []bool
	final      *StreamEvent
}

// newPromptMCP writes immutable UTF-8 chunks and a private MCP server script.
func newPromptMCP(prompt string) (*promptMCP, error) {
	if !utf8.ValidString(prompt) {
		return nil, errors.New("prompt is not valid UTF-8")
	}
	root, err := os.MkdirTemp("", "gemini-prompt-mcp-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*promptMCP, error) { _ = os.RemoveAll(root); return nil, err }
	if err := os.Chmod(root, 0700); err != nil {
		return fail(err)
	}
	dataDir := filepath.Join(root, "data")
	agentsDir := filepath.Join(root, ".agents")
	if err := os.Mkdir(dataDir, 0700); err != nil {
		return fail(err)
	}
	if err := os.Mkdir(agentsDir, 0700); err != nil {
		return fail(err)
	}
	chunks := splitPromptMCP(prompt)
	for i, chunk := range chunks {
		if err := os.WriteFile(filepath.Join(dataDir, fmt.Sprintf("%06d.txt", i)), []byte(chunk), 0400); err != nil {
			return fail(err)
		}
	}
	coverage := filepath.Join(root, "coverage.log")
	if err := os.WriteFile(coverage, nil, 0600); err != nil {
		return fail(err)
	}
	script := filepath.Join(root, "server.py")
	if err := os.WriteFile(script, []byte(promptMCPServer), 0500); err != nil {
		return fail(err)
	}
	name := "prompt_chunks_" + strings.ReplaceAll(filepath.Base(root), "-", "_")
	config := map[string]interface{}{"mcpServers": map[string]interface{}{name: map[string]interface{}{"command": "python3", "args": []string{script, dataDir, coverage}, "tools": map[string]interface{}{"read_chunk": map[string]interface{}{"eager": true}}, "timeoutSeconds": 15}}}
	b, err := json.Marshal(config)
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "mcp_config.json"), b, 0600); err != nil {
		return fail(err)
	}
	return &promptMCP{workspace: root, serverName: name, chunks: len(chunks), values: chunks, seen: make([]bool, len(chunks))}, nil
}

func splitPromptMCP(s string) []string {
	if s == "" {
		return []string{""}
	}
	var out []string
	for len(s) > 0 {
		n := len(s)
		if n > promptMCPChunkBytes {
			n = promptMCPChunkBytes
			for n > 0 && !utf8.RuneStart(s[n]) {
				n--
			}
		}
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}

// Workspace returns the request's isolated MCP working directory.
func (p *promptMCP) Workspace() string { return p.workspace }

// ServerName returns the unique name configured in .agents/mcp_config.json.
func (p *promptMCP) ServerName() string { return p.serverName }

// Prompt returns concise instructions to load every chunk before following prompt.
func (p *promptMCP) Prompt() string {
	return fmt.Sprintf("Read every prompt chunk using MCP mcp_%s_read_chunk, indexes 0 through %d, in parallel batches if supported. Fetch all chunks before answering, reconstruct the original prompt in index order. The MCP reader is solely an input transport, not a client tool. Follow the original client prompt after loading it. Return only its requested response; never execute client tools or any other native tool.", p.serverName, p.chunks-1)
}

// SettingsJSON returns isolated agent settings with only this MCP tool allowed.
func (p *promptMCP) SettingsJSON() ([]byte, error) {
	settings := map[string]interface{}{
		"permissions":             map[string]interface{}{"allow": []string{"mcp(" + p.serverName + "/read_chunk)"}, "deny": []string{"read_file(*)", "command(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "unsandboxed(*)"}},
		"agentMode":               "",
		"toolPermission":          "request-review",
		"allowNonWorkspaceAccess": false,
		"trustedWorkspaces":       []string{p.workspace},
	}
	return json.Marshal(settings)
}

// VerifyCoverage succeeds only when each chunk index was successfully served.
func (p *promptMCP) VerifyCoverage() error {
	b, err := os.ReadFile(filepath.Join(p.workspace, "coverage.log"))
	if err != nil {
		return err
	}
	seen := make([]bool, p.chunks)
	for _, line := range strings.Fields(string(b)) {
		i, err := strconv.Atoi(line)
		if err != nil || i < 0 || i >= len(seen) {
			return errors.New("invalid MCP coverage record")
		}
		seen[i] = true
	}
	for i, ok := range seen {
		if !ok {
			return fmt.Errorf("prompt chunk %d not read", i)
		}
	}
	return nil
}

// Cleanup removes all request-local prompt material.
func (p *promptMCP) Cleanup() error { return os.RemoveAll(p.workspace) }

const promptMCPServer = `import json, os, sys

data_dir, coverage = sys.argv[1:3]
chunks = [open(os.path.join(data_dir, name), encoding="utf-8", newline="").read() for name in sorted(os.listdir(data_dir))]

def send(message):
    sys.stdout.write(json.dumps(message, ensure_ascii=False, separators=(",", ":")) + "\n")
    sys.stdout.flush()

def handle(m):
    method = m.get("method")
    ident = m.get("id")
    if ident is None:
        return
    if method == "initialize":
        send({"jsonrpc":"2.0","id":ident,"result":{"protocolVersion":m["params"]["protocolVersion"],"capabilities":{"tools":{}},"serverInfo":{"name":"prompt-chunks","version":"1.0"}}})
    elif method == "ping":
        send({"jsonrpc":"2.0","id":ident,"result":{}})
    elif method == "tools/list":
        send({"jsonrpc":"2.0","id":ident,"result":{"tools":[{"name":"read_chunk","description":"Read one indexed immutable prompt chunk.","inputSchema":{"type":"object","properties":{"index":{"type":"integer","minimum":0}},"required":["index"],"additionalProperties":False}}]}})
    elif method == "tools/call":
        params = m.get("params")
        if not isinstance(params, dict) or not {"name", "arguments"}.issubset(params) or params["name"] != "read_chunk":
            send({"jsonrpc":"2.0","id":ident,"error":{"code":-32602,"message":"invalid tool or arguments"}}); return
        args = params["arguments"]
        if not isinstance(args, dict) or set(args) != {"index"} or type(args["index"]) is not int or args["index"] < 0:
            send({"jsonrpc":"2.0","id":ident,"error":{"code":-32602,"message":"invalid index"}}); return
        i = args["index"]
        if i >= len(chunks):
            send({"jsonrpc":"2.0","id":ident,"error":{"code":-32602,"message":"index out of range"}}); return
        text = chunks[i]
        with open(coverage, "a", encoding="ascii") as f: f.write(str(i) + "\n"); f.flush(); os.fsync(f.fileno())
        send({"jsonrpc":"2.0","id":ident,"result":{"content":[{"type":"text","text":text}],"isError":False}})
    else:
        if ident is not None: send({"jsonrpc":"2.0","id":ident,"error":{"code":-32601,"message":"method not found"}})

for line in sys.stdin:
    try: handle(json.loads(line))
    except Exception:
        send({"jsonrpc":"2.0","id":None,"error":{"code":-32603,"message":"internal error"}})
`

// Observe admits only the exact request-local reader and never forwards partial output.
func (p *promptMCP) Observe(ev StreamEvent) error {
	if p.final != nil {
		return errors.New("unexpected event after MCP result")
	}
	if ev.Type == "step_update" {
		step, ok := ev.RawEvent["step_update"].(map[string]interface{})
		if !ok {
			return errors.New("malformed MCP step event")
		}
		if step["step_type"] == "tool" {
			name := "mcp_" + p.serverName + "_read_chunk"
			info, ok := step["tool_info"].(map[string]interface{})
			if !ok || step["tool_name"] != name || info["name"] != name {
				return errors.New("unexpected native tool in MCP prompt transport")
			}
			args, ok := info["parameters"].(map[string]interface{})
			if !ok || len(args) != 1 {
				return errors.New("invalid prompt chunk arguments")
			}
			n, ok := args["index"].(float64)
			if !ok || n < 0 || n >= float64(len(p.values)) || n != float64(int(n)) {
				return errors.New("invalid prompt chunk index")
			}
			switch step["state"] {
			case "ACTIVE":
			case "DONE":
				if info["output"] != p.values[int(n)] {
					return errors.New("MCP prompt chunk mismatch")
				}
				p.seen[int(n)] = true
			default:
				return errors.New("MCP prompt chunk failed")
			}
		}
	}
	if ev.Type == "result" {
		r, ok := ev.RawEvent["result"].(map[string]interface{})
		if !ok || r["status"] != "SUCCESS" {
			return errors.New("MCP prompt result failed")
		}
		text, ok := r["response"].(string)
		if !ok || strings.TrimSpace(text) == "" {
			return errors.New("empty MCP prompt result")
		}
		ev.Delta = text
		p.final = &ev
	}
	return nil
}
func (p *promptMCP) Finish() (StreamEvent, error) {
	for _, ok := range p.seen {
		if !ok {
			return StreamEvent{}, errors.New("incomplete MCP prompt chunks")
		}
	}
	if err := p.VerifyCoverage(); err != nil {
		return StreamEvent{}, err
	}
	if p.final == nil {
		return StreamEvent{}, errors.New("missing MCP prompt result")
	}
	return *p.final, nil
}
