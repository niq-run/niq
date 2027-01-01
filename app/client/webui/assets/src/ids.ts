// isValidWorkerId mirrors the control plane's validateWorkerID: the id becomes
// a bus identity and an event map key, so the only characters rejected are the
// ones that would make it unaddressable or ambiguous — whitespace, path
// separators, the '@' mention prefix and control characters. Everything else,
// non-ASCII included, is accepted.
export function isValidWorkerId(id: string): boolean {
  if (id === '' || id === '.' || id === '..') return false
  return !/[\s/\\@\u0000-\u001f\u007f-\u009f]/.test(id)
}

// Snowflake id generator for the quick-create flow: 41-bit millisecond time,
// 10-bit per-page node and 12-bit per-millisecond sequence, rendered as a
// decimal string (the id is an identity string, not a JS number).
const SNOWFLAKE_EPOCH = 1288834974657n // 2010-11-04T01:42:54.657Z, the common Snowflake epoch
const SNOWFLAKE_NODE = BigInt(Math.floor(Math.random() * 1024))
let snowflakeLastMs = -1n
let snowflakeSequence = 0n

function nextSnowflakeId(): string {
  let now = BigInt(Date.now())
  if (now < snowflakeLastMs) now = snowflakeLastMs
  if (now === snowflakeLastMs) {
    snowflakeSequence = (snowflakeSequence + 1n) & 4095n
    if (snowflakeSequence === 0n) now = snowflakeLastMs + 1n
  } else {
    snowflakeSequence = 0n
  }
  snowflakeLastMs = now
  const id = ((now - SNOWFLAKE_EPOCH) << 22n) | (SNOWFLAKE_NODE << 12n) | snowflakeSequence
  return id.toString()
}

// generateWorkerId creates a fresh snowflake id for the quick-create flow. The
// roster check guards against the astronomically rare same-ms collision across
// reloads; callers still validate through createWorker.
export function generateWorkerId(existing: Iterable<string> = []): string {
  const taken = new Set(existing)
  for (let attempt = 0; attempt < 8; attempt += 1) {
    const id = nextSnowflakeId()
    if (!taken.has(id) && isValidWorkerId(id)) return id
  }
  return nextSnowflakeId()
}
