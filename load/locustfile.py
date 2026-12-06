import math
import os
from itertools import count

from locust import FastHttpUser, constant_throughput, task

RATE = float(os.getenv("TARGET_RPS", "500"))
USERS = int(os.getenv("LOAD_USERS", "50"))
MODE = os.getenv("LOAD_MODE", "ingest")
STREAM = os.getenv("LOAD_STREAM", "load")
HEADERS = {"Host": os.getenv("INGRESS_HOST", "streamlab.test")}
TICK = count()


class StreamUser(FastHttpUser):
    wait_time = constant_throughput(RATE / USERS)
    connection_timeout = 3
    network_timeout = 3

    @task
    def request(self):
        if MODE == "ingest":
            tick = next(TICK)
            spike = 1 if tick % 97 == 96 else 0
            payload = {
                "timestamp": "2026-12-05T12:00:00Z",
                "cpu": round(38 + 2 * math.sin(tick / 13) + 35 * spike, 3),
                "rps": round(500 + 8 * math.cos(tick / 17) + 400 * spike, 3),
            }
            self.client.post(f"/ingest?stream={STREAM}", json=payload, headers=HEADERS, name="POST /ingest")
        else:
            mode = "off" if MODE == "bypass" else "on"
            with self.client.get(
                f"/analyze?stream={STREAM}&cache={mode}", headers=HEADERS,
                name="GET /analyze", catch_response=True
            ) as response:
                expected = "bypass" if mode == "off" else "hit"
                if response.status_code == 200 and response.headers.get("X-Stream-Cache") != expected:
                    response.failure(f"expected cache status {expected}")
