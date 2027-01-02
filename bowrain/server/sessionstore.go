package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
)

// ErrSessionNotFound is returned when a session state key does not exist or has expired.
var ErrSessionNotFound = errors.New("session state not found")

// SessionStateStore abstracts ephemeral auth state storage (device codes,
// OIDC states, desktop auth states). Implementations must handle key expiry.
//
// Keys are opaque strings. Values are JSON-encoded structs. All operations
// are safe for concurrent use.
type SessionStateStore interface {
	// Set stores a value with the given TTL. If the key already exists, it is overwritten.
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error

	// Get retrieves a value by key. Returns ErrSessionNotFound if the key
	// does not exist or has expired.
	Get(ctx context.Context, key string) ([]byte, error)

	// Delete removes a key. Returns nil if the key does not exist.
	Delete(ctx context.Context, key string) error

	// Take retrieves a value and removes it in one atomic step, so of two
	// concurrent takes of one key at most one gets the value. Returns
	// ErrSessionNotFound if the key does not exist or has expired.
	Take(ctx context.Context, key string) ([]byte, error)

	// Count adds one to a counter and returns its new value, in one atomic step,
	// with the time until it starts again. The window begins at the first count.
	// Delete ends a counter early.
	Count(ctx context.Context, key string, window time.Duration) (n int64, resets time.Duration, err error)
}

// memoryEntry is a value with an expiry time in the in-memory store.
type memoryEntry struct {
	Value     []byte
	ExpiresAt time.Time
}

// MemorySessionStore is an in-memory SessionStateStore with lazy expiry
// and periodic background cleanup. Suitable for single-instance deployments.
type MemorySessionStore struct {
	mu        sync.Mutex
	entries   map[string]*memoryEntry
	done      chan struct{}
	closeOnce sync.Once
}

// NewMemorySessionStore creates an in-memory session store with a background
// cleanup goroutine that removes expired entries every minute.
func NewMemorySessionStore() *MemorySessionStore {
	s := &MemorySessionStore{
		entries: make(map[string]*memoryEntry),
		done:    make(chan struct{}),
	}
	go s.cleanupLoop()
	return s
}

func (s *MemorySessionStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	s.entries[key] = &memoryEntry{
		Value:     value,
		ExpiresAt: time.Now().Add(ttl),
	}
	s.mu.Unlock()
	return nil
}

func (s *MemorySessionStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	e, ok := s.entries[key]
	if !ok {
		s.mu.Unlock()
		return nil, ErrSessionNotFound
	}
	if time.Now().After(e.ExpiresAt) {
		delete(s.entries, key)
		s.mu.Unlock()
		return nil, ErrSessionNotFound
	}
	val := e.Value
	s.mu.Unlock()
	return val, nil
}

func (s *MemorySessionStore) Take(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		return nil, ErrSessionNotFound
	}
	delete(s.entries, key)
	if time.Now().After(e.ExpiresAt) {
		return nil, ErrSessionNotFound
	}
	return e.Value, nil
}

func (s *MemorySessionStore) Count(_ context.Context, key string, window time.Duration) (int64, time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	e, ok := s.entries[key]
	if !ok || now.After(e.ExpiresAt) {
		e = &memoryEntry{Value: []byte("0"), ExpiresAt: now.Add(window)}
		s.entries[key] = e
	}
	n, err := strconv.ParseInt(string(e.Value), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("the key holds no counter: %w", err)
	}
	n++
	e.Value = strconv.AppendInt(nil, n, 10)
	return n, e.ExpiresAt.Sub(now), nil
}

func (s *MemorySessionStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.entries, key)
	s.mu.Unlock()
	return nil
}

// Close stops the background cleanup goroutine. It is safe to call more than
// once, and the error return makes the store satisfy io.Closer so that
// Server.Shutdown's session-store close actually reaches it.
func (s *MemorySessionStore) Close() error {
	s.closeOnce.Do(func() { close(s.done) })
	return nil
}

func (s *MemorySessionStore) cleanupLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = observe.Contain(context.Background(), "session cleanup", func() error {
				s.cleanup()
				return nil
			})
		case <-s.done:
			return
		}
	}
}

func (s *MemorySessionStore) cleanup() {
	now := time.Now()
	s.mu.Lock()
	for k, v := range s.entries {
		if now.After(v.ExpiresAt) {
			delete(s.entries, k)
		}
	}
	s.mu.Unlock()
}

// Key prefixes of the auth states.
const (
	prefixDeviceCode    = "device:"
	prefixWebAuth       = "webauth:"
	prefixDesktopAuth   = "desktop:"
	prefixDesktopCode   = "desktopcode:" // one-time sign-in code (keyed by the code), single use
	prefixDeviceVerify  = "deviceverify:"
	prefixUserCode      = "usercode:" // secondary index: userCode → deviceCode
	prefixIDToken       = "idtoken:"  // OIDC ID token for logout (keyed by user ID)
	prefixPasskeyNonce  = "pknonce:"  // single-use passkey registration nonce (keyed by user ID)
	prefixElevateState  = "elevst:"   // pending passkey step-up state (keyed by OIDC state)
	prefixElevatedToken = "elevtok:"  // short-lived elevated Cognito access token (keyed by user ID), sealed
	prefixEmailAccess   = "emailacc:" // a changed address that waits for its code (keyed by user ID), with sealed access
	prefixSignIn        = "signin:"   // pending sign-in on our own page (keyed by the browser's id and the state)
	prefixSignInCode    = "signcode:" // what became of a code that was asked for, with its sealed session
	prefixSignInTries   = "signtry:"  // counter of the codes tried against one code that was sent
	prefixSignInLimit   = "signlim:"  // counters of the sign-in page's limits
)

// Typed helper functions for storing/retrieving auth states via the SessionStateStore.
// These handle JSON serialization and key prefixing.

func sessionSet[T any](ctx context.Context, store SessionStateStore, prefix, key string, val *T, ttl time.Duration) error {
	data, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return store.Set(ctx, prefix+key, data, ttl)
}

func sessionGet[T any](ctx context.Context, store SessionStateStore, prefix, key string) (*T, error) {
	data, err := store.Get(ctx, prefix+key)
	if err != nil {
		return nil, err
	}
	var val T
	if err := json.Unmarshal(data, &val); err != nil {
		return nil, err
	}
	return &val, nil
}

// sessionTake reads a value and removes it atomically: a single-use secret.
func sessionTake[T any](ctx context.Context, store SessionStateStore, prefix, key string) (*T, error) {
	data, err := store.Take(ctx, prefix+key)
	if err != nil {
		return nil, err
	}
	var val T
	if err := json.Unmarshal(data, &val); err != nil {
		return nil, err
	}
	return &val, nil
}

func sessionDelete(ctx context.Context, store SessionStateStore, prefix, key string) error {
	return store.Delete(ctx, prefix+key)
}
