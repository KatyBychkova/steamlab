import http.client
import json
import math
import statistics
import sys
import time
from urllib.parse import urlparse


def percentile(values, proportion):
    return sorted(values)[math.ceil(len(values) * proportion) - 1]


def main():
    target = urlparse(sys.argv[1])
    stream = sys.argv[2]
    pairs = int(sys.argv[3])
    second = sys.argv[4] if len(sys.argv) > 4 else "on"
    conn = http.client.HTTPConnection(target.hostname, target.port, timeout=4)
    request_headers = {"Host": "streamlab.test"}

    states = {}

    def read(mode, expected_headers):
        begin = time.perf_counter_ns()
        conn.request("GET", f"/analyze?stream={stream}&cache={mode}", headers=request_headers)
        response = conn.getresponse()
        content = response.read()
        elapsed = (time.perf_counter_ns() - begin) / 1e6
        cache_state = response.getheader("X-Stream-Cache")
        if response.status != 200 or cache_state not in expected_headers:
            raise RuntimeError(f"status={response.status}, cache={response.getheader('X-Stream-Cache')}, mode={mode}")
        states[cache_state] = states.get(cache_state, 0) + 1
        return json.loads(content), elapsed

    conn.request("GET", f"/analyze?stream={stream}", headers=request_headers)
    warmed = conn.getresponse()
    if warmed.status != 200:
        raise RuntimeError(f"warmup status={warmed.status}")
    baseline = json.loads(warmed.read())
    expected = {"local", "hit"} if second == "local" else {"hit"}
    modes = [("off", {"bypass"}), ("on", expected)]
    buckets = {"on": [], "off": []}
    for pair in range(pairs + 30):
        for mode, allowed_states in modes if pair % 2 == 0 else modes[::-1]:
            payload, elapsed = read(second if mode == "on" else mode, allowed_states)
            if payload != baseline:
                raise RuntimeError("stream changed during the cache experiment")
            if pair >= 30:
                buckets[mode].append(elapsed)
    conn.close()
    stats = {
        mode: {
            "mean_ms": statistics.mean(values),
            "p50_ms": statistics.median(values),
            "p95_ms": percentile(values, 0.95),
        }
        for mode, values in buckets.items()
    }
    stats["mean_reduction_percent"] = 100 * (1 - stats["on"]["mean_ms"] / stats["off"]["mean_ms"])
    stats["p50_reduction_percent"] = 100 * (1 - stats["on"]["p50_ms"] / stats["off"]["p50_ms"])
    print(json.dumps({
        "target": sys.argv[1], "stream": stream, "pairs": pairs,
        "mode": second, "response_cache_states_including_warmup": states, **stats,
    }, indent=2))


if __name__ == "__main__":
    main()
