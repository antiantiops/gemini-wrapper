package gemini_impl

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var plainHome string

var plainAgentPaths = []string{
	"agents/wrapper-inference/agent.md",
	"agents/wrapper-input/agent.md",
}

func SetupPlainHome(files embed.FS) (func(), error) {
	if !plainAgentEnabled() {
		return func() {}, nil
	}

	root, err := os.MkdirTemp("", "agy-plain-home-*")
	if err != nil {
		return nil, fmt.Errorf("create plain home temp dir: %w", err)
	}
	cleanup := func() {
		_ = os.RemoveAll(root)
	}

	geminiDir := filepath.Join(root, ".gemini")
	for _, rel := range plainAgentPaths {
		data, err := files.ReadFile(rel)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("read embedded agent %s: %w", rel, err)
		}
		dst := filepath.Join(geminiDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			cleanup()
			return nil, fmt.Errorf("create agent dir for %s: %w", rel, err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			cleanup()
			return nil, fmt.Errorf("write embedded agent %s: %w", rel, err)
		}
	}

	configDir := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONFIG_DIR"))
	if configDir == "" {
		configDir = "/app/.gemini"
	}
	configDir, err = filepath.Abs(configDir)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("resolve ANTIGRAVITY_CONFIG_DIR: %w", err)
	}
	if err := os.Symlink(filepath.Join(configDir, "antigravity-cli"), filepath.Join(geminiDir, "antigravity-cli")); err != nil {
		cleanup()
		return nil, fmt.Errorf("symlink antigravity-cli: %w", err)
	}

	plainHome = root
	return func() {
		plainHome = ""
		cleanup()
	}, nil
}

func plainEnv() []string {
	env := streamEnv()
	if plainHome == "" {
		return env
	}
	return append(env, "HOME="+plainHome, "XDG_CONFIG_HOME="+plainHome)
}
