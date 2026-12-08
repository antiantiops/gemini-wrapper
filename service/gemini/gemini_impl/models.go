package gemini_impl

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	modelsCommandTimeout   = 5 * time.Second
	modelsCommandWaitDelay = 250 * time.Millisecond
	maxModelsOutputSize    = 64 * 1024
)

// ListModels runs `agy models` and returns discovered model IDs in order.
// Returns nil on timeout, command failure, or truncated output.
func ListModels(ctx context.Context) []string {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, modelsCommandTimeout)
	defer cancel()

	cli := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CLI_COMMAND"))
	if cli == "" {
		cli = "agy"
	}
	cmd := exec.CommandContext(ctx, cli, "models")
	cmd.WaitDelay = modelsCommandWaitDelay
	if workDir := strings.TrimSpace(os.Getenv("ANTIGRAVITY_WORKDIR")); workDir != "" {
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

	// Allow one extra byte so output exceeding the 64 KiB cap is detected and rejected.
	stdout := &boundedWriter{max: maxModelsOutputSize + 1}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		return nil
	}
	if stdout.b.Len() > maxModelsOutputSize {
		return nil
	}
	return parseModelsOutput(stdout.b.String())
}

func parseModelsOutput(raw string) []string {
	lines := strings.Split(raw, "\n")
	seen := make(map[string]struct{})
	var models []string
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		idPart, displayPart, ok := strings.Cut(line, "\t")
		if !ok || strings.TrimSpace(displayPart) == "" {
			continue
		}
		id := strings.TrimSpace(idPart)
		if id == "antigravity-default" || !isValidModelID(id) {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	return models
}

func isValidModelID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 {
			if !isAlnum {
				return false
			}
			continue
		}
		if !isAlnum && c != '.' && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
