package cache

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisClient interface {
	// Scan iterates matching keys without blocking Redis with KEYS.
	Scan(ctx context.Context, cursor uint64, match string, count int64) ([]string, uint64, error)
	FlushAll(ctx context.Context) error
	ZAdd(ctx context.Context, key string, z ...redis.Z) error
	BZPopMax(ctx context.Context, key string) (*redis.ZWithKey, error)
	Set(ctx context.Context, key string, value string) error
	SetEx(ctx context.Context, key string, value string, expiration time.Duration) error
	SetNX(ctx context.Context, key string, value string, expiration time.Duration) (bool, error)
	Get(ctx context.Context, key string) (string, error)
	GetDel(ctx context.Context, key string) (string, error)
	Del(ctx context.Context, keys ...string) error
	SAdd(ctx context.Context, key string, members ...interface{}) error
	SIsMember(ctx context.Context, key string, member interface{}) (bool, error)
	SMembers(ctx context.Context, key string) ([]string, error)
	SRem(ctx context.Context, key string, members ...interface{}) error
	SCard(ctx context.Context, key string) (int64, error)
	ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error)
	RunWhileLocked(ctx context.Context, resourceName string, expiration time.Duration, fn func(ctx context.Context) error) error
	WaitLockToRun(ctx context.Context, resourceName string, expiration time.Duration, fn func(ctx context.Context) error) error
	HSet(ctx context.Context, key string, field string, value interface{}) error
	HMSet(ctx context.Context, key string, vals ...interface{}) error
	HGet(ctx context.Context, key string, field string) (string, error)
	HExists(ctx context.Context, key string, field string) (bool, error)
	HLen(ctx context.Context, key string) (int64, error)
	HGetAll(ctx context.Context, key string) (map[string]string, error)
	HDel(ctx context.Context, key string, fields ...string) error
	ZRem(ctx context.Context, key string, value string) error
	RPush(ctx context.Context, key string, values ...interface{}) error
	LPopCount(ctx context.Context, key string, count int) ([]string, error)
	LPop(ctx context.Context, key string) (string, error)
	LPush(ctx context.Context, key string, values ...interface{}) error
	ZCard(ctx context.Context, key string) (int64, error)
	Exists(ctx context.Context, key string) (int64, error)
	Expire(ctx context.Context, key string, expiration time.Duration) error
	RunScript(ctx context.Context, scriptStr string, key []string, args ...any) (any, error)
	// LoadScript pre-loads a Lua script into the Redis script cache
	// (SCRIPT LOAD), so subsequent RunScript calls hit EVALSHA without the
	// first-call NOSCRIPT round trip. Implementations may no-op.
	LoadScript(ctx context.Context, scriptStr string) error
	Pipelined(ctx context.Context, fn func(redis.Pipeliner) error) ([]redis.Cmder, error)
	// Publish sends a message to a Redis Pub/Sub channel. Pub/Sub is used
	// as a best-effort wake-up acceleration (e.g. the admission reservation
	// queue); correctness never depends on message delivery.
	Publish(ctx context.Context, channel string, message interface{}) error
	// PSubscribe subscribes to the given channel glob patterns. Messages
	// arrive on the returned subscription's Channel() until Close or
	// context cancellation; the caller must Close it.
	PSubscribe(ctx context.Context, patterns ...string) (*redis.PubSub, error)
}

type RedisConfig struct {
	Addr           string   `comment:"Redis address, e.g. localhost:6379"`
	Username       string   `comment:"optional, Redis username"`
	Password       string   `comment:"optional, Redis password"`
	DB             int      `comment:"optional, Redis DB"`
	MaxRetries     int      `comment:"optional, Redis max retries; 0 uses go-redis default"`
	MinIdleConns   int      `comment:"optional, minimum idle connections"`
	SentinelMode   bool     `comment:"optional, use Redis Sentinel failover client"`
	SentinelMaster string   `comment:"optional, Redis Sentinel master name"`
	SentinelAddrs  []string `comment:"optional, Redis Sentinel addresses"`
	EnableTracing  *bool    `comment:"optional, override OTel tracing hook; nil follows global OTel switch"`
}

type Cache struct {
	core              *redis.Client
	releaseLockScript *redis.Script
}

const releaseLockScript = `
local value = redis.call("GET", KEYS[1])
if not value then
	return -1 -- not locked
end
if value == ARGV[1] then
	return redis.call("DEL",KEYS[1]) -- lock is successfully released
else
	return 0 -- lock does not belongs to us
end`

func newRedisClient(cfg RedisConfig) (*redis.Client, error) {
	var client *redis.Client
	if cfg.SentinelMode {
		sentinelAddrs, err := validateSentinelAddrs(cfg.SentinelAddrs)
		if err != nil {
			return nil, err
		}
		client = redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:    cfg.SentinelMaster,
			SentinelAddrs: sentinelAddrs,
			Username:      cfg.Username,
			Password:      cfg.Password,
			DB:            cfg.DB,
			MaxRetries:    cfg.MaxRetries,
			MinIdleConns:  cfg.MinIdleConns,
		})
	} else {
		client = redis.NewClient(&redis.Options{
			Addr:         cfg.Addr,
			Username:     cfg.Username,
			Password:     cfg.Password,
			DB:           cfg.DB,
			MaxRetries:   cfg.MaxRetries,
			MinIdleConns: cfg.MinIdleConns,
		})
	}
	instrumentRedisClient(client, shouldEnableTracing(cfg.EnableTracing))
	return client, nil
}

func newCacheFromClient(client *redis.Client) *Cache {
	return &Cache{
		core:              client,
		releaseLockScript: redis.NewScript(releaseLockScript),
	}
}

// NewCache creates a Redis client and verifies connectivity with Ping.
// If Ping fails, the underlying client is closed and (nil, err) is returned.
func NewCache(ctx context.Context, cfg RedisConfig) (RedisClient, error) {
	client, err := newRedisClient(cfg)
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("pinging Redis: %w", err)
	}
	return newCacheFromClient(client), nil
}

// NewAutoReconnectCache creates a Redis client and checks initial connectivity with Ping.
// Unlike NewCache, if the initial Ping fails it still returns the constructed auto-reconnecting
// client alongside the ping error so startup-tolerant callers can log the outage and recover
// automatically when Redis becomes reachable.
func NewAutoReconnectCache(ctx context.Context, cfg RedisConfig) (RedisClient, error) {
	client, err := newRedisClient(cfg)
	if err != nil {
		return nil, err
	}
	c := newCacheFromClient(client)
	if err := client.Ping(ctx).Err(); err != nil {
		return c, fmt.Errorf("pinging Redis: %w", err)
	}
	return c, nil
}

// NewCacheWithClient is used for testing
func NewCacheWithClient(ctx context.Context, client *redis.Client) (cache RedisClient) {
	return newCacheFromClient(client)
}

// Close releases the underlying Redis client connection pool.
func (c *Cache) Close() error {
	if c == nil || c.core == nil {
		return nil
	}
	return c.core.Close()
}

func (c *Cache) FlushAll(ctx context.Context) error {
	return c.core.FlushAll(ctx).Err()
}

func (c *Cache) ZAdd(ctx context.Context, key string, z ...redis.Z) error {
	_, err := c.core.ZAdd(ctx, key, z...).Result()
	return err
}

func (c *Cache) BZPopMax(ctx context.Context, key string) (*redis.ZWithKey, error) {
	return c.core.BZPopMax(ctx, time.Second*10, key).Result()
}

func (c *Cache) Set(ctx context.Context, key string, value string) error {
	return c.core.Set(ctx, key, value, 0).Err()
}

func (c *Cache) SetEx(ctx context.Context, key string, value string, expiration time.Duration) error {
	return c.core.SetEx(ctx, key, value, expiration).Err()
}

func (c *Cache) SetNX(ctx context.Context, key string, value string, expiration time.Duration) (bool, error) {
	return c.core.SetNX(ctx, key, value, expiration).Result()
}

func (c *Cache) Get(ctx context.Context, key string) (string, error) {
	return c.core.Get(ctx, key).Result()
}

func (c *Cache) GetDel(ctx context.Context, key string) (string, error) {
	return c.core.GetDel(ctx, key).Result()
}

func (c *Cache) Del(ctx context.Context, keys ...string) error {
	return c.core.Del(ctx, keys...).Err()
}

func (c *Cache) SAdd(ctx context.Context, key string, members ...interface{}) error {
	return c.core.SAdd(ctx, key, members...).Err()
}

func (c *Cache) SIsMember(ctx context.Context, key string, member interface{}) (bool, error) {
	return c.core.SIsMember(ctx, key, member).Result()
}

func (c *Cache) SMembers(ctx context.Context, key string) ([]string, error) {
	return c.core.SMembers(ctx, key).Result()
}

func (c *Cache) SCard(ctx context.Context, key string) (int64, error) {
	return c.core.SCard(ctx, key).Result()
}

func (c *Cache) ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	return c.core.ZRevRange(ctx, key, start, stop).Result()
}

func (c *Cache) HSet(ctx context.Context, key string, field string, value interface{}) error {
	return c.core.HSet(ctx, key, field, value).Err()
}

func (c *Cache) HMSet(ctx context.Context, key string, values ...interface{}) error {
	return c.core.HSet(ctx, key, values).Err()
}

func (c *Cache) HGet(ctx context.Context, key string, field string) (string, error) {
	return c.core.HGet(ctx, key, field).Result()
}

func (c *Cache) HExists(ctx context.Context, key string, field string) (bool, error) {
	return c.core.HExists(ctx, key, field).Result()
}

func (c *Cache) HLen(ctx context.Context, key string) (int64, error) {
	return c.core.HLen(ctx, key).Result()
}

func (c *Cache) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	return c.core.HGetAll(ctx, key).Result()
}

func (c *Cache) HDel(ctx context.Context, key string, fields ...string) error {
	return c.core.HDel(ctx, key, fields...).Err()
}

func (c *Cache) ZRem(ctx context.Context, key string, value string) error {
	return c.core.ZRem(ctx, key, value).Err()
}

func (c *Cache) RPush(ctx context.Context, key string, values ...interface{}) error {
	return c.core.RPush(ctx, key, values...).Err()
}

func (c *Cache) LPush(ctx context.Context, key string, values ...interface{}) error {
	return c.core.LPush(ctx, key, values...).Err()
}

func (c *Cache) LPopCount(ctx context.Context, key string, count int) ([]string, error) {
	return c.core.LPopCount(ctx, key, count).Result()
}

func (c *Cache) LPop(ctx context.Context, key string) (string, error) {
	return c.core.LPop(ctx, key).Result()
}

func (c *Cache) SRem(ctx context.Context, key string, values ...interface{}) error {
	return c.core.SRem(ctx, key, values...).Err()
}

func (c *Cache) ZCard(ctx context.Context, key string) (int64, error) {
	return c.core.ZCard(ctx, key).Result()
}

func (c *Cache) Exists(ctx context.Context, key string) (int64, error) {
	return c.core.Exists(ctx, key).Result()
}

func (c *Cache) Expire(ctx context.Context, key string, expiration time.Duration) error {
	return c.core.Expire(ctx, key, expiration).Err()
}

// loadedScripts retains repository-defined Lua scripts and their computed SHA.
var loadedScripts sync.Map

func cachedScript(source string) *redis.Script {
	if script, ok := loadedScripts.Load(source); ok {
		return script.(*redis.Script)
	}
	script, _ := loadedScripts.LoadOrStore(source, redis.NewScript(source))
	return script.(*redis.Script)
}

func (c *Cache) RunScript(ctx context.Context, scriptStr string, keys []string, args ...any) (any, error) {
	script := cachedScript(scriptStr)
	res, err := script.Run(ctx, c.core, keys, args...).Result()
	if err != nil {
		return 0, err
	}
	return res, nil
}

func (c *Cache) LoadScript(ctx context.Context, scriptStr string) error {
	return cachedScript(scriptStr).Load(ctx, c.core).Err()
}

func (c *Cache) Pipelined(ctx context.Context, fn func(redis.Pipeliner) error) ([]redis.Cmder, error) {
	return c.core.Pipelined(ctx, fn)
}

func (c *Cache) Publish(ctx context.Context, channel string, message interface{}) error {
	return c.core.Publish(ctx, channel, message).Err()
}

func (c *Cache) PSubscribe(ctx context.Context, patterns ...string) (*redis.PubSub, error) {
	sub := c.core.PSubscribe(ctx, patterns...)
	// Surface an early subscription failure (e.g. connection refused) so the
	// caller can degrade instead of silently waiting on an empty channel.
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return nil, err
	}
	return sub, nil
}

// Scan returns one cursor page of matching keys.
func (c *Cache) Scan(ctx context.Context, cursor uint64, match string, count int64) ([]string, uint64, error) {
	return c.core.Scan(ctx, cursor, match, count).Result()
}
