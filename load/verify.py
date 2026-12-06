import json
import sys
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

base = sys.argv[1]
stream = f"smoke-{time.time_ns()}"


def api(path, payload=None):
    method = "POST" if payload is not None else "GET"
    body = json.dumps(payload).encode() if payload is not None else None
    request = Request(base + path, data=body, method=method, headers={
        "Content-Type": "application/json", "Host": "streamlab.test"
    })
    try:
        with urlopen(request, timeout=5) as response:
            return response.status, json.load(response), response.headers.get("X-Stream-Cache")
    except HTTPError as error:
        return error.code, json.load(error), error.headers.get("X-Stream-Cache")


def post(cpu):
    code, body, _ = api(f"/ingest?stream={stream}", {
        "timestamp": "2026-12-05T12:00:00Z", "cpu": cpu, "rps": 500
    })
    assert code == 200, body
    return body


path = f"/analyze?stream={stream}"
assert api(path)[0] == 404
assert api(f"/ingest?stream={stream}", {"cpu": 22})[0] == 400
for i in range(50):
    event = post(40)
    assert event["sequence"] == i + 1 and not event["ready"]
event = post(90)
assert event["sequence"] == 51 and event["ready"] and event["anomaly"]
assert abs(event["next_cpu_forecast"] - 41) < 1e-8
result_miss = api(path)
result_hit = api(path)
result_bypass = api(path + "&cache=off")
assert [item[2] for item in (result_miss, result_hit, result_bypass)] == ["miss", "hit", "bypass"]
assert result_miss[1] == result_hit[1] == result_bypass[1] == event
post(45)
code, next_event, state = api(path)
assert code == 200 and state == "miss" and next_event["sequence"] == 52
print(json.dumps({
    "endpoint": base, "stream": stream, "empty": 404, "invalid": 400,
    "first_complete_window": event, "cache_states": ["miss", "hit", "bypass", "miss"],
    "sequence_after_invalidation": next_event["sequence"],
}, indent=2))
