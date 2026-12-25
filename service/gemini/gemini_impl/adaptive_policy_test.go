package gemini_impl

import (
	"strings"
	"testing"
	"time"
)

func TestClientToolPolicyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		size       int
		route      string
		budget     time.Duration
		noEstimate bool
	}{{100 * 1024, "", 55 * time.Second, false}, {100*1024 + 1, "mcp", 55 * time.Second, true}, {250 * 1024, "mcp", 55 * time.Second, true}, {250*1024 + 1, "file", 300 * time.Second, true}} {
		route, budget, noEstimate := ClientToolPolicy(tc.size)
		if route != tc.route || budget != tc.budget || noEstimate != tc.noEstimate {
			t.Errorf("size %d: got %q, %v, %v; want %q, %v, %v", tc.size, route, budget, noEstimate, tc.route, tc.budget, tc.noEstimate)
		}
	}
	if route, budget, _ := ClientToolPolicy(len(strings.Repeat("界", 100*1024/3+1))); route != "mcp" || budget != 55*time.Second {
		t.Fatalf("Unicode byte count routed as %q, %v", route, budget)
	}
}
