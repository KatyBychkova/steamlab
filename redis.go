package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/redis/go-redis/v9"
)

const streamTTLSeconds = 1800

var errEmpty = errors.New("no observations for stream")

// Redis orders writes and returns each observation's own window atomically.
// Only the latest event stores a timestamp, which keeps slot decoding small.
var appendSample = redis.NewScript(`
local seq = redis.call('HINCRBY', KEYS[1], 'sequence', 1)
if seq == 1 then
    local now = redis.call('TIME')
    redis.call('HSET', KEYS[1], 'generation', now[1] .. ':' .. now[2])
end
local slot = (seq - 1) % tonumber(ARGV[3])
redis.call('HSET', KEYS[1], 'v' .. slot, ARGV[1], 'timestamp', ARGV[2])
redis.call('HDEL', KEYS[1], 'analysis')
redis.call('EXPIRE', KEYS[1], ARGV[4])
return redis.call('HGETALL', KEYS[1])
`)

// The generation guards against a stream expiring and reusing a sequence number.
var cacheIfCurrent = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'sequence') == ARGV[1]
   and redis.call('HGET', KEYS[1], 'generation') == ARGV[2] then
    return redis.call('HSET', KEYS[1], 'analysis', ARGV[3])
end
return 0
`)

type redisStore struct {
	client *redis.Client
}

func streamKey(stream string) string { return "streamlab:v2:" + stream }

func (s redisStore) append(ctx context.Context, stream string, event sample) (analysis, error) {
	var values [16]byte
	binary.LittleEndian.PutUint64(values[:8], math.Float64bits(event.CPU))
	binary.LittleEndian.PutUint64(values[8:], math.Float64bits(event.RPS))
	raw, err := appendSample.Run(ctx, s.client, []string{streamKey(stream)},
		string(values[:]), event.Timestamp.Format(timeFormat), ringSize, streamTTLSeconds).StringSlice()
	if err != nil {
		return analysis{}, err
	}
	fields := make(map[string]string, len(raw)/2)
	for i := 0; i < len(raw); i += 2 {
		fields[raw[i]] = raw[i+1]
	}
	return decodeAnalysis(stream, fields)
}

func (s redisStore) current(ctx context.Context, stream string, useCache bool) (analysis, string, error) {
	key := streamKey(stream)
	cacheState := "bypass"
	if useCache {
		cached, err := s.client.HGet(ctx, key, "analysis").Bytes()
		if err == nil {
			var result analysis
			err = json.Unmarshal(cached, &result)
			return result, "hit", err
		}
		if !errors.Is(err, redis.Nil) {
			return analysis{}, "error", err
		}
		cacheState = "miss"
	}
	fields, err := s.client.HGetAll(ctx, key).Result()
	if err != nil {
		return analysis{}, "error", err
	}
	result, err := decodeAnalysis(stream, fields)
	if err != nil || !useCache {
		return result, cacheState, err
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return analysis{}, "error", err
	}
	if err := cacheIfCurrent.Run(ctx, s.client, []string{key},
		fields["sequence"], fields["generation"], string(payload)).Err(); err != nil {
		return analysis{}, "error", err
	}
	return result, cacheState, nil
}

func decodeAnalysis(stream string, fields map[string]string) (analysis, error) {
	if len(fields) == 0 {
		return analysis{}, errEmpty
	}
	sequence, err := strconv.ParseInt(fields["sequence"], 10, 64)
	if err != nil || sequence <= 0 {
		return analysis{}, errors.New("invalid Redis stream sequence")
	}
	count := int(min(sequence, ringSize))
	var history [ringSize]sample
	for offset := range count {
		slot := (sequence - int64(count) + int64(offset)) % ringSize
		values := fields["v"+strconv.FormatInt(slot, 10)]
		if len(values) != 16 {
			return analysis{}, fmt.Errorf("invalid length for Redis slot %d", slot)
		}
		history[offset] = sample{
			CPU: math.Float64frombits(binary.LittleEndian.Uint64([]byte(values[:8]))),
			RPS: math.Float64frombits(binary.LittleEndian.Uint64([]byte(values[8:]))),
		}
	}
	history[count-1].Timestamp, err = parseTimestamp(fields["timestamp"])
	if err != nil {
		return analysis{}, err
	}
	return analyze(stream, sequence, history[:count]), nil
}
