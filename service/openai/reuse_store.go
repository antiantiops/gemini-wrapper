package openai

import (
	"sync"
	"time"
)

type continuation struct {
	id      string
	masks   map[string]string
	expires time.Time
}

type reuseStore struct {
	mu    sync.Mutex
	items map[[32]byte]continuation
}

func (s *reuseStore) put(key [32]byte, c continuation) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if s.items == nil {
		s.items = make(map[[32]byte]continuation)
	}
	for k, item := range s.items {
		if !item.expires.After(now) {
			delete(s.items, k)
		}
	}

	c.expires = now.Add(10 * time.Minute)
	if _, exists := s.items[key]; !exists && len(s.items) >= 256 {
		var oldestKey [32]byte
		var oldest time.Time
		first := true
		for k, item := range s.items {
			if first || item.expires.Before(oldest) {
				oldestKey, oldest, first = k, item.expires, false
			}
		}
		delete(s.items, oldestKey)
	}
	s.items[key] = c
}

func (s *reuseStore) take(keys [][32]byte) (continuation, int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for i, key := range keys {
		c, ok := s.items[key]
		if !ok {
			continue
		}
		if !c.expires.After(now) {
			delete(s.items, key)
			continue
		}
		delete(s.items, key)
		return c, i
	}
	return continuation{}, -1
}
