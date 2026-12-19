-- Rotate session refresh state atomically.
-- KEYS[1] = user version key
-- KEYS[2] = session key
-- KEYS[3] = user sessions key
-- ARGV[1] = expected user version
-- ARGV[2] = expected user id
-- ARGV[3] = old refresh id
-- ARGV[4] = new refresh id
-- ARGV[5] = new expiration unix seconds
-- ARGV[6] = new TTL in ms
-- ARGV[7] = session id
-- ARGV[8] = index TTL grace in ms
-- ARGV[9] = now unix seconds
-- ARGV[10] = now unix ms

local version = redis.call("GET", KEYS[1]) or "0"
if version ~= ARGV[1] then
  return 0
end

local session = redis.call("HMGET", KEYS[2], "user_id", "refresh_id", "expires_at")
if session[1] ~= ARGV[2] or session[2] ~= ARGV[3] then
  return 0
end
-- The request can wait in transit past expires_at while the key still has a TTL.
-- 请求到达时可能已超过 expires_at，但键的 TTL 尚未耗尽。
if tonumber(session[3]) <= tonumber(redis.call("TIME")[1]) then
  return 0
end

redis.call("HSET", KEYS[2],
  "user_id", ARGV[2],
  "refresh_id", ARGV[4],
  "expires_at", ARGV[5]
)
-- Refresh rotation preserves the existing session_only field.
-- Refresh 轮换保留既有 session_only 字段。
redis.call("PEXPIRE", KEYS[2], ARGV[6])

redis.call("ZREMRANGEBYSCORE", KEYS[3], "-inf", ARGV[9])
redis.call("ZADD", KEYS[3], ARGV[5], ARGV[7])

local max = redis.call("ZREVRANGE", KEYS[3], 0, 0, "WITHSCORES")
redis.call("PEXPIRE", KEYS[3], tonumber(max[2]) * 1000 + tonumber(ARGV[8]) - tonumber(ARGV[10]))
return 1
