package main

import "embed"

//go:embed agents/wrapper-inference/agent.md agents/wrapper-input/agent.md
var plainAgents embed.FS
