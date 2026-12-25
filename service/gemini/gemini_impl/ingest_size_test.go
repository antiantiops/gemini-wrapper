package gemini_impl

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIngestSize(t *testing.T) {
	const kiB = 1024

	tests := []struct {
		name  string
		model string
		n     int
		want  int
	}{
		{"non-Neon caps large input", "gemini-4-high", 410 * kiB, 124 * kiB},
		{"keep two segments", "gemini-4-neon-high", 146 * kiB, 124 * kiB},
		{"no gain", "gemini-4-neon-high", 360 * kiB, 124 * kiB},
		{"two exact", "gemini-4-neon-high", 248 * kiB, 124 * kiB},
		{"one byte over", "gemini-4-neon-high", 248*kiB + 1, 150 * kiB},
		{"smallest sufficient", "gemini-4-neon-high", 410 * kiB, 150 * kiB},
		{"larger helps", "gemini-4-neon-high", 451 * kiB, 160 * kiB},
		{"one MiB", "gemini-4-neon-high", 1024 * kiB, 150 * kiB},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ingestSize(tt.model, tt.n); got != tt.want {
				t.Fatalf("ingestSize(%q, %d) = %d, want %d", tt.model, tt.n, got, tt.want)
			}
		})
	}
}

func TestIngestChunksPreservesUTF8AndBytes(t *testing.T) {
	const limit = 150 * 1024
	input := []byte(strings.Repeat("x", limit-1) + "🙂" + strings.Repeat("y", 180*1024))

	chunks := ingestChunks(input, limit)
	if len(chunks) != 3 {
		t.Fatalf("ingestChunks returned %d chunks, want 3", len(chunks))
	}

	for i, chunk := range chunks {
		if len(chunk) == 0 {
			t.Errorf("chunk %d is empty", i)
		}
		if len(chunk) > limit {
			t.Errorf("chunk %d has %d bytes, exceeds limit %d", i, len(chunk), limit)
		}
		if !utf8.Valid(chunk) {
			t.Errorf("chunk %d contains invalid UTF-8", i)
		}
	}

	if got := bytes.Join(chunks, nil); !bytes.Equal(got, input) {
		t.Fatal("joined chunks do not match input bytes")
	}
}
