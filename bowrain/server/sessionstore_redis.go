package server

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisSessionStore implements SessionStateStore using Redis with SETEX
// for automatic key expiry. Suitable for multi-instance deployments.
type RedisSessionStore struct {
	client *redis.Client
}

// NewRedisSessionStore creates a Redis-backed session store. The redisURL
// should be a Redis connection string (e.g. "redis://localhost:6379" or
// "rediss://host:10000" for TLS). If password is non-empty, it overrides
// any password in the URL.
func NewRedisSessionStore(redisURL, password string) (*RedisSessionStore, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, err
	}
	if password != "" {
		opts.Password = password
	}

	client := redis.NewClient(opts)

	// Verify connectivity. Startup wiring — no request context exists yet;
	// bounded by its own timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		client.Close()
		return nil, err
	}

	return &RedisSessionStore{client: client}, nil
}

func (s *RedisSessionStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.client.Set(ctx, key, value, ttl).Err()
}

func (s *RedisSessionStore) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := s.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrSessionNotFound
	}
	return val, err
}

// Take reads and deletes a key in one GETDEL, so every server instance sees a
// single-use key spent once.
func (s *RedisSessionStore) Take(ctx context.Context, key string) ([]byte, error) {
	val, err := s.client.GetDel(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrSessionNotFound
	}
	return val, err
}

// countScript sets the expiry with the first count. A counter without one, which a
// Redis that stopped between the two steps would leave, gets it at the next count.
var countScript = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
local left = redis.call("PTTL", KEYS[1])
if left < 0 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
	left = tonumber(ARGV[1])
end
return {n, left}`)

// Count runs as one script, so all server instances share the counter.
func (s *RedisSessionStore) Count(ctx context.Context, key string, window time.Duration) (int64, time.Duration, error) {
	got, err := countScript.Run(ctx, s.client, []string{key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(got) != 2 {
		return 0, 0, errors.New("the count script returned no pair")
	}
	return got[0], time.Duration(got[1]) * time.Millisecond, nil
}

func (s *RedisSessionStore) Delete(ctx context.Context, key string) error {
	return s.client.Del(ctx, key).Err()
}

// Ping checks Redis connectivity.
func (s *RedisSessionStore) Ping(ctx context.Context) error {
	return s.client.Ping(ctx).Err()
}

// Close closes the Redis client connection.
func (s *RedisSessionStore) Close() error {
	return s.client.Close()
}
