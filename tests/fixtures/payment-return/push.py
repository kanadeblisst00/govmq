"""Simulate signed events only for the dedicated disposable payment database."""
import hashlib
import hmac
import json
import os
import subprocess
import sys
import time
import urllib.parse
import urllib.request
from pathlib import Path

if len(sys.argv) != 2 or sys.argv[1] not in ("success", "retry"):
    raise SystemExit("usage: push.py success|retry")
CASE = sys.argv[1]
KEY = "isolated-payment-fixture-key"
BASE = "http://8.254.252.4:28019"
CLIENT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def api(path, params):
    request = urllib.request.Request(BASE + path, urllib.parse.urlencode(params).encode())
    with CLIENT.open(request, timeout=8) as response:
        return json.load(response)


raw = subprocess.check_output([
    "docker", "exec", "govmq-dns-return-1012-db", "psql", "-U", "postgres", "-d", "govmq_payment", "-Atc",
    "SELECT json_build_object('id',id,'orderId',order_id,'price',really_price::text,'state',state)::text "
    "FROM pay_order WHERE pay_id='DNS-RETURN-1012-" + CASE + "'",
], text=True)
order = json.loads(raw)
before = api("/getOrder", {"orderId": order["orderId"]})
pending = api("/checkOrder", {"orderId": order["orderId"]})
assert before["data"]["state"] == 0 and pending["code"] == -1
mode = "HMAC-SHA256"
event = "fixture-dns-return-1012-" + CASE
params = dict(type="1", price=order["price"], t=str(int(time.time() * 1000)),
              transMemo=str(order["id"]), event_id=event, sign_type=mode, sign_version="2")
plain = json.dumps(["govmq-monitor", "2", "/appPush", params["t"], "1", params["price"],
                    params["transMemo"], event], separators=(",", ":"))
params["sign"] = hmac.new(KEY.encode(), plain.encode(), hashlib.sha256).hexdigest()
first = api("/appPush", params)
duplicate = api("/appPush", params)
after = api("/getOrder", {"orderId": order["orderId"]})
check = api("/checkOrder", {"orderId": order["orderId"]})
assert first["code"] == 1 and duplicate["code"] == 1
assert after["data"]["state"] in (1, 2) and check["code"] == 1
result = dict(case=CASE, before=before, pending=pending, first=first,
              duplicate=duplicate, after=after, check=check)
(Path(os.environ["VMQ_PAYMENT_LAB_ROOT"]) / ("dns-return-" + CASE + "-receipt.json")).write_text(
    json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8",
)
print(json.dumps(result, ensure_ascii=False))
