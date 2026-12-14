package cache

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"
)

var ErrClosed = errors.New("Cache store is closed")

// Store defines a backend-agnostic binary key-value cache so memory, file,
// and Redis implementations can share the same upper metadata tree logic.
type Store interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Close() error
}

type memEntry struct {
	value     []byte
	expiresAt time.Time
}

type MemoryStore struct {
	mu     sync.RWMutex
	items  map[string]memEntry
	writes uint64
	closed bool
	now    func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithClock(time.Now)
}

func NewMemoryStoreWithClock(now func() time.Time) *MemoryStore {
	if now == nil {
		now = time.Now
	}
	return &MemoryStore{
		items: make(map[string]memEntry),
		now:   now,
	}
}

func (s *MemoryStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	now := s.now()
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, false, ErrClosed
	}
	entry, ok := s.items[key]
	if !ok {
		s.mu.RUnlock()
		return nil, false, nil
	}
	if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
		s.mu.RUnlock()
		s.deleteExpired(key, now)
		return nil, false, nil
	}
	copied := bytes.Clone(entry.value)
	s.mu.RUnlock()
	return copied, true, nil
}

func (s *MemoryStore) deleteExpired(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if entry, ok := s.items[key]; ok && !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
		delete(s.items, key)
	}
}

func (s *MemoryStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := s.now()
	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}
	copied := bytes.Clone(value)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.items[key] = memEntry{value: copied, expiresAt: expiresAt}
	s.writes++
	if s.writes%256 == 0 {
		s.sweepLocked(now)
	}
	return nil
}

func (s *MemoryStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	delete(s.items, key)
	return nil
}

func (s *MemoryStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	clear(s.items)
	return nil
}

func (s *MemoryStore) sweepLocked(now time.Time) {
	for key, entry := range s.items {
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			delete(s.items, key)
		}
	}
}
