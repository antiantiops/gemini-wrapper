package gemini_impl

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"gemini-wrapper/model"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	ErrTransportRetry       = errors.New("retry with alternate transport")
	ErrTransportUnavailable = errors.New("transport unavailable within budget")
	errFileSetup            = errors.New("prompt file setup failed")
	errUpstream             = errors.New("upstream failed")
	conversationID          = regexp.MustCompile(`^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$`)
)

const argvLimit = 100 * 1024
const plainFileLimit = 128 * 1024
const ingestLimit = 128 * 1024
const readWindow = 46080 // AGY 1.6.1 ByteOffset window, reject gaps on version changes.

// ClientToolPolicy pins routing from initial masked prompt byte size.
func ClientToolPolicy(size int) (route string, budget time.Duration, noEstimate bool) {
	switch {
	case size > 250*1024:
		return "file", 300 * time.Second, true
	case size > 100*1024:
		return "mcp", 55 * time.Second, true
	default:
		return "", 55 * time.Second, false
	}
}

type history struct {
	times                                        []time.Duration
	failures                                     int
	until                                        time.Time
	success, total, timeouts, violations, failed int
}

var health = struct {
	sync.Mutex
	data map[string]*history
}{data: map[string]*history{}}

func keyFor(model, route string, n int) string {
	bucket := 0
	for _, size := range []int{32, 100, 128, 256, 512, 1024} {
		if n <= size*1024 {
			break
		}
		bucket++
	}
	return fmt.Sprintf("%s:%s:%d", model, route, bucket)
}
func (h *history) percentile(p int) time.Duration {
	if len(h.times) == 0 {
		return 0
	}
	v := slices.Clone(h.times)
	slices.Sort(v)
	return v[(len(v)*p+99)/100-1]
}
func allowed(key string, remaining, estimate time.Duration, first bool) bool {
	health.Lock()
	defer health.Unlock()
	h := health.data[key]
	if h != nil {
		if time.Now().Before(h.until) {
			return false
		}
		if len(h.times) >= 5 {
			estimate = h.percentile(95)
		}
	}
	return first || remaining > estimate+time.Second
}
func record(key, route string, elapsed time.Duration, err error) {
	var quota *QuotaError
	if errors.As(err, &quota) {
		return
	}
	health.Lock()
	if len(health.data) >= 512 && health.data[key] == nil {
		for k := range health.data {
			delete(health.data, k)
			break
		}
	}
	h := health.data[key]
	if h == nil {
		h = &history{}
		health.data[key] = h
	}
	h.total++
	switch {
	case err == nil:
		h.success++
		h.failures = 0
		h.times = append(h.times, elapsed)
		if len(h.times) > 40 {
			h.times = h.times[1:]
		}
	case errors.Is(err, context.DeadlineExceeded):
		h.timeouts++
	case errors.Is(err, context.Canceled), errors.Is(err, errUpstream):
	case errors.Is(err, ErrPromptFileViolation):
		h.violations++
	default:
		h.failed++
		h.failures++
		if h.failures >= 3 {
			h.until = time.Now().Add(10 * time.Minute)
			h.failures = 0
		}
	}
	failed := h.failed
	ok, total, to, viol, p50, p95 := h.success, h.total, h.timeouts, h.violations, h.percentile(50), h.percentile(95)
	health.Unlock()
	slog.Info("transport", "mode", route, "ms", elapsed.Milliseconds(), "ok", err == nil, "success", ok, "transport_failures", failed, "requests", total, "timeouts", to, "violations", viol, "p50_ms", p50.Milliseconds(), "p95_ms", p95.Milliseconds())
}

// ToolSession belongs to exactly one buffered HTTP request. Only the validated process may outlive it.
type ToolSession struct {
	RecoveryOnly                 bool // Full replay after a failed cross-request resume.
	KeepWarm                     bool // Eligible for single-use process retention.
	cmd                          *exec.Cmd
	in                           io.WriteCloser
	scan                         *bufio.Scanner
	dir, path, id, next, model   string
	size, attempt                int
	start                        time.Time
	valid, retryViolation, plain bool
	acpNext                      int
	acpStderr                    *boundedWriter
	unbind                       func()
	policyRoute                  string
	policyNoEstimate             bool
}

func (t *ToolSession) Attempts() int { return t.attempt }
func (t *ToolSession) Validated()    { t.valid = true }
func (t *ToolSession) PinClientToolPolicy(route string, noEstimate bool) {
	t.policyRoute = route
	t.policyNoEstimate = noEstimate
}
func (t *ToolSession) bind(ctx context.Context) {
	cmd := t.cmd
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = cmd.Cancel()
		close(done)
	})
	t.unbind = func() {
		if !stop() {
			<-done
		}
	}
}
func (t *ToolSession) detach() {
	if t.unbind != nil {
		t.unbind()
		t.unbind = nil
	}
}
func (t *ToolSession) stop() {
	t.detach()
	t.acpNext = 0
	t.acpStderr = nil
	if t.cmd == nil {
		return
	}
	if t.in != nil {
		t.in.Close()
		t.in = nil
	}
	_ = t.cmd.Cancel()
	_ = t.cmd.Wait()
	t.cmd = nil
	t.scan = nil
}
func (t *ToolSession) reset() {
	t.stop()
	if t.dir != "" {
		if err := os.RemoveAll(t.dir); err != nil {
			slog.Error("workspace cleanup failed")
		}
	}
	t.dir = ""
	t.path = ""
	t.id = ""
}
func (t *ToolSession) Close() {
	t.reset()
	if t.attempt > 0 {
		slog.Info("client_request", "attempts", t.attempt, "bytes", t.size, "validated", t.valid, "recovery_success", t.attempt == 2 && t.valid, "elapsed_ms", time.Since(t.start).Milliseconds())
	}
}
func privateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
}
func (s *GeminiService) clientTurnRaw(ctx context.Context, t *ToolSession, q, name string) (answer string, status *model.GeminiStatus, err error) {
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if t.attempt >= 2 {
		return "", nil, ErrTransportUnavailable
	}
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	start := time.Now()
	route := t.next
	if t.attempt == 0 {
		t.plain = plainAgentEnabled()
		t.size = len(q)
		t.model = name
		t.start = start
		route = t.policyRoute
		if route == "file" && !t.plain {
			return "", nil, errors.New("large client-tool prompt requires ANTIGRAVITY_PLAIN_AGENT=1")
		}
		if route == "" {
			route = "argv"
		}
		if route == "argv" && (t.size > argvLimit || !allowed(keyFor(name, route, t.size), remaining, 0, true)) {
			route = "file"
		}
		if route == "file" && (t.policyRoute != "file" && t.plain && t.size > plainFileLimit || !t.policyNoEstimate && !allowed(keyFor(name, route, t.size), remaining, 0, true)) {
			route = "mcp"
		}
	}
	t.attempt++
	t.next = ""
	if route == "argv" && len(q) > argvLimit {
		route = "file"
	}
	if t.attempt > 0 && t.policyRoute != "" && route != "resume" && route != "stdin" {
		route = t.policyRoute
	}
	if route == "" {
		route = "argv"
		if len(q) > argvLimit {
			route = "file"
		}
	}
	if t.plain && route == "file" && len(q) > plainFileLimit && t.policyRoute != "file" {
		route = "mcp"
	}
	estimate := map[string]time.Duration{"argv": 5, "file": 38, "stdin": 10, "resume": 21}[route] * time.Second
	if t.attempt == 2 && (route == "stdin" || route == "file" && t.retryViolation) {
		estimate = min(estimate, max(3*time.Second, 2*time.Since(t.start)))
	}
	if route == "mcp" {
		estimate = (5 + 3500*time.Duration((len(q)+8191)/8192)/1000) * time.Second
		if t.plain {
			// 15 chunks took 30-31s in cold probes; keep headroom until P95 takes over.
			estimate = 5*time.Second + 2500*time.Millisecond*time.Duration(len(splitPromptMCP(q)))
		}
	}
	key := keyFor(name, route, t.size)
	slog.Info("budget", "mode", route, "attempt", t.attempt, "remaining_ms", remaining.Milliseconds(), "estimate_ms", estimate.Milliseconds())
	if !t.policyNoEstimate && !allowed(key, remaining, estimate, t.attempt == 1 && route != "mcp") {
		return "", nil, ErrTransportUnavailable
	}
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
			answer = ""
		}
		record(key, route, time.Since(start), err)
		if err == nil {
			return
		}
		t.reset()
		if t.attempt != 1 || ctx.Err() != nil {
			return
		}
		switch {
		case route == "argv" && errors.Is(err, syscall.E2BIG):
			t.next = "file"
			err = ErrTransportRetry
		case route == "file" && errors.Is(err, errFileSetup) && t.policyRoute != "file":
			t.next = "mcp"
			err = ErrTransportRetry
		case errors.Is(err, ErrPromptFileViolation):
			t.retryViolation = true
			t.next = route
		}
	}()
	if route == "argv" || route == "mcp" {
		var b strings.Builder
		status, err = s.streamRaw(ctx, q, name, func(ev StreamEvent) error {
			if step, _ := ev.RawEvent["step_update"].(map[string]any); step["step_type"] == "tool" || step["tool_info"] != nil {
				return ErrPromptFileViolation
			}
			if ev.Type == "result" {
				r, _ := ev.RawEvent["result"].(map[string]any)
				id, _ := r["conversation_id"].(string)
				if conversationID.MatchString(id) {
					t.id = id
				}
			}
			b.WriteString(ev.Delta)
			return nil
		}, true, route)
		t.next = route
		if err == nil && t.id != "" {
			t.next = "resume"
		}
		return b.String(), status, err
	}
	if route == "file" {
		clientStage(ctx, "ingestion")
		encoding := ""
		if !t.plain && strings.Count(q, "\n") >= 400 && strings.Count(q, "\n") > len(q)/256 {
			var marker string
			q, marker = packLines(q)
			encoding = fmt.Sprintf("Each %s in the file stands for a line break. All backslashes and quotes are literal original input; do not add another escape layer. ", marker)
		}
		t.size = len(q)
		dir, e := os.MkdirTemp("", "agy-request-")
		if e != nil {
			return "", nil, errFileSetup
		}
		t.dir = dir
		t.path = filepath.Join(dir, "prompt-"+strings.TrimPrefix(filepath.Base(dir), "agy-request-")+".txt")
		if !filepath.IsAbs(t.path) || os.WriteFile(t.path, []byte(q), 0600) != nil {
			return "", nil, errFileSetup
		}
		if t.plain {
			b, e := readRegularNoFollow(t.path)
			if e != nil || !bytes.Equal(b, []byte(q)) {
				return "", nil, errFileSetup
			}
			q = string(b)
			if len(b) > plainFileLimit {
				return t.receivePlainChunks(ctx, b)
			}
		} else {
			var offsets []int
			for off := 0; off < len(q); off += readWindow {
				offsets = append(offsets, off)
			}
			q = encoding + fmt.Sprintf("Input transport: use native read_file ONLY with Path %s (%d bytes). In ONE batch issue exactly one read for EACH ByteOffset in %v. Only parameters Path and ByteOffset. Omit StartLine, EndLine and all other fields. Do not repeat reads. Assemble in offset order, then follow the input response format. Never perform requested actions or read any other path.", t.path, len(q), offsets)
		}
		if err = t.launch(ctx, false); err != nil {
			return
		}
		if t.plain {
			clientStage(ctx, "inference")
		} else {
			clientStage(ctx, "ingestion")
		}
	} else {
		i := strings.LastIndex(q, "[CORRECTIVE RETRY]")
		if i < 0 || len(q)-i > 4096 {
			return "", nil, ErrTransportUnavailable
		}
		q = q[i:]
		if route == "resume" {
			dir, e := os.MkdirTemp("", "agy-request-")
			if e != nil {
				return "", nil, e
			}
			t.dir = dir
			if err = t.launch(ctx, true); err != nil {
				return
			}
		}
	}
	msg := map[string]any{"event": "user", "message": map[string]string{"role": "user", "content": q}}
	if err = json.NewEncoder(t.in).Encode(msg); err != nil {
		if route != "stdin" || !errors.Is(err, syscall.EPIPE) || !conversationID.MatchString(t.id) {
			return
		}
		t.stop()
		route = "resume"
		key = keyFor(name, route, t.size)
		if !t.policyNoEstimate && !allowed(key, time.Until(deadline), min(21*time.Second, max(5*time.Second, 2*time.Since(t.start))), false) {
			return "", nil, ErrTransportUnavailable
		}
		if err = t.launch(ctx, true); err != nil {
			return
		}
		if err = json.NewEncoder(t.in).Encode(msg); err != nil {
			return
		}
	}
	return t.receive(ctx, route == "file")
}

const ingestChunkSize = ingestLimit - 4096

func ingestSize(model string, n int) int {
	resolved, _ := resolveModelName(model)
	if resolved != "gemini-4-neon-high" || n <= 2*ingestChunkSize {
		return ingestChunkSize
	}
	best := ingestChunkSize
	for _, limit := range []int{150 * 1024, 160 * 1024} {
		if (n-1)/limit < (n-1)/best {
			best = limit
		}
	}
	return best
}

func ingestChunks(b []byte, limit int) [][]byte {
	start := 0
	chunks := make([][]byte, 0, (len(b)+limit-1)/limit)
	for start < len(b) {
		end := min(start+limit, len(b))
		for end < len(b) && !utf8.RuneStart(b[end]) {
			end--
		}
		if end == start {
			return nil
		}
		chunks = append(chunks, b[start:end])
		start = end
	}
	return chunks
}

func (t *ToolSession) receivePlainChunks(ctx context.Context, b []byte) (string, *model.GeminiStatus, error) {
	var err error
	if !utf8.Valid(b) {
		return "", nil, errFileSetup
	}
	if err = t.launch(ctx, false); err != nil {
		return "", nil, err
	}
	clientStage(ctx, "ingestion")
	limit := ingestSize(t.model, len(b))
	if t.RecoveryOnly || t.attempt > 1 {
		limit = ingestChunkSize
	}
	chunks := ingestChunks(b, limit)
	slog.Info("ingest_plan", "transport", "cli", "limit", limit, "segments", len(chunks))
	for part, chunk := range chunks {
		content := fmt.Sprintf("Data segment %d/%d of the assembled prompt follows. Preserve it in order; do not answer until final segment. Reply exactly ACK %d/%d.\n%s", part+1, len(chunks), part+1, len(chunks), string(chunk))
		if err = t.sendPlainTurn(content); err != nil {
			return "", nil, err
		}
		ack, _, e := t.receive(ctx, part == 0)
		if e != nil {
			if errors.Is(e, ErrPromptFileViolation) {
				return "", nil, errUpstream
			}
			return "", nil, e
		}
		if !conversationID.MatchString(t.id) || strings.TrimSpace(ack) != fmt.Sprintf("ACK %d/%d", part+1, len(chunks)) {
			if e != nil {
				return "", nil, e
			}
			return "", nil, errUpstream
		}
	}
	clientStage(ctx, "inference")
	if err = t.sendPlainTurn("Reconstruct the original prompt by concatenating preceding data segments exactly in order. Now follow its last user instruction and client-tool response contract. Return only the final answer."); err != nil {
		return "", nil, err
	}
	answer, status, err := t.receive(ctx, false)
	if errors.Is(err, ErrPromptFileViolation) || err == nil && strings.Contains(answer, "<truncated ") {
		return "", nil, errUpstream
	}
	return answer, status, err
}

func (t *ToolSession) sendPlainTurn(content string) error {
	msg := map[string]any{"event": "user", "message": map[string]string{"role": "user", "content": content}}
	return json.NewEncoder(t.in).Encode(msg)
}

func (t *ToolSession) launch(ctx context.Context, resume bool) error {
	clientStage(ctx, "startup")
	defer clientStage(ctx, "")
	cli := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if cli == "" {
		cli = "agy"
	}
	settings := clientSettings(t.path)
	if resume || t.plain {
		settings = clientSettings("")
	}
	args := []string{"--print", "", "--input-format", "stream-json", "--output-format", "stream-json", "--no-server", "--sandbox", "--settings", settings}
	if t.plain {
		args = append(args, "--agent", plainAgentName, "--disable-slash-commands")
	}
	if resume {
		args = append(args, "--conversation", t.id)
	}
	if m, ok := resolveModelName(t.model); ok {
		args = append(args, "--model", m)
	}
	processCtx := ctx
	if t.KeepWarm && t.plain {
		processCtx = context.Background()
	}
	cmd := exec.CommandContext(processCtx, cli, args...)
	cmd.Dir = t.dir
	if t.plain {
		cmd.Env = plainEnv()
	} else {
		cmd.Env = streamEnv()
	}
	privateProcess(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	t.cmd = cmd
	if t.KeepWarm && t.plain {
		t.bind(ctx)
	}
	t.in = in
	t.scan = bufio.NewScanner(out)
	t.scan.Buffer(make([]byte, 65536), maxStreamRecordSize)
	return nil
}
func (t *ToolSession) receive(ctx context.Context, first bool) (string, *model.GeminiStatus, error) {
	seen := make(map[int]bool)
	reads := 0
	for t.scan.Scan() {
		ev, err := parseAgyStreamEvent(t.scan.Bytes())
		if err != nil {
			var quota *QuotaError
			if errors.As(err, &quota) {
				return "", nil, quota
			}
			return "", nil, errUpstream
		}
		step, _ := ev.RawEvent["step_update"].(map[string]any)
		if step["step_type"] == "tool" || step["tool_info"] != nil {
			info, _ := step["tool_info"].(map[string]any)
			params, _ := info["parameters"].(map[string]any)
			offset, ok := params["ByteOffset"].(float64)
			out, _ := info["output"].(string)
			for field := range params {
				if field != "Path" && field != "ByteOffset" {
					return "", nil, ErrPromptFileViolation
				}
			}
			if !first || t.plain || step["tool_name"] != "read_file" || info["name"] != "read_file" || params["Path"] != t.path || (!ok && params["ByteOffset"] != nil) || offset < 0 || offset >= float64(t.size) || offset != float64(int(offset)) || int(offset)%readWindow != 0 || seen[int(offset)] || info["error"] != nil {
				return "", nil, ErrPromptFileViolation
			}
			switch step["state"] {
			case "ACTIVE":
			case "DONE":
				if !strings.Contains(out, fmt.Sprintf(", %d bytes", t.size)) || strings.Contains(strings.ToLower(out), "truncated") && int(offset)+readWindow >= t.size {
					return "", nil, ErrPromptFileViolation
				}
				seen[int(offset)] = true
				reads++
				if reads == (t.size+readWindow-1)/readWindow {
					clientStage(ctx, "inference")
				}
			default:
				return "", nil, ErrPromptFileViolation
			}
			continue
		}
		if ev.Type != "result" {
			continue
		}
		r, _ := ev.RawEvent["result"].(map[string]any)
		if r["status"] != "SUCCESS" {
			return "", nil, errUpstream
		}
		if first && !t.plain && reads != (t.size+readWindow-1)/readWindow {
			return "", nil, ErrPromptFileViolation
		}
		id, _ := r["conversation_id"].(string)
		if !first && id != t.id {
			return "", nil, ErrPromptFileViolation
		}
		t.id = id
		t.next = "stdin"
		answer, _ := r["response"].(string)
		usage, _ := r["usage"].(map[string]any)
		input, _ := usage["input_tokens"].(float64)
		output, _ := usage["output_tokens"].(float64)
		slog.Info("turn", "reads", reads, "input_tokens", input, "output_tokens", output)
		return answer, nil, nil
	}
	if err := t.scan.Err(); err != nil {
		return "", nil, err
	}
	return "", nil, io.ErrUnexpectedEOF
}

// AGY 1.6.1 may end a dense line range before its requested byte window.
func packLines(q string) (string, string) {
	marker := "␤"
	for strings.Contains(q, marker) {
		marker = "[NL_" + rand.Text() + "]"
	}
	var b strings.Builder
	last := 0
	for i, c := range q {
		if c == '\n' {
			if i-last >= 2048 {
				last = i
				b.WriteByte('\n')
			} else {
				b.WriteString(marker)
			}
		} else {
			b.WriteRune(c)
		}
	}
	return b.String(), marker
}
