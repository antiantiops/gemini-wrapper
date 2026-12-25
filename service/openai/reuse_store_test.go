package openai

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestReuseStore(t *testing.T) {
	var store reuseStore
	var first, second [32]byte
	first[0] = 1
	second[0] = 2

	store.put(first, continuation{id: "a"})
	store.put(second, continuation{id: "a"})

	got, index := store.take([][32]byte{second, first})
	if index != 0 {
		t.Fatalf("take index = %d, want 0 (first matching candidate)", index)
	}
	if got.id != "a" {
		t.Fatalf("take continuation id = %q, want %q", got.id, "a")
	}
	if _, index := store.take([][32]byte{second, first}); index != 1 {
		t.Fatalf("second take index = %d, want 1 (single use)", index)
	}

	var concurrent reuseStore
	concurrent.put(first, continuation{id: "a"})
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, index := concurrent.take([][32]byte{first}); index >= 0 {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := winners.Load(); got != 1 {
		t.Fatalf("concurrent winners = %d, want 1", got)
	}
}
