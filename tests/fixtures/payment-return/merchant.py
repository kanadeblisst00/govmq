"""Synthetic merchant for the isolated browser payment-return check."""
import hashlib
import hmac
import html
import http.server
import json
import os
import threading
import time
import urllib.parse
from pathlib import Path

KEY = "isolated-payment-fixture-key"
PUBLIC = os.environ["PAYMENT_PUBLIC_URL"]
RETURN = os.environ["MERCHANT_RETURN_URL"]
CALLBACK = os.environ["MERCHANT_CALLBACK_URL"]
PREFIX = os.environ["PAYMENT_CASE_PREFIX"]
DATA = Path("/data")
LOCK = threading.Lock()
COUNTS = {}


def signature(params, mode):
    plain = "&".join(
        key + "=" + params[key]
        for key in sorted(params)
        if key not in ("sign", "sign_type")
    )
    if mode == "HMAC-SHA256":
        return hmac.new(KEY.encode(), plain.encode(), hashlib.sha256).hexdigest()
    if mode == "MD5":
        return hashlib.md5((plain + KEY).encode()).hexdigest()
    return ""


def parameters(case):
    mode = "MD5" if case == "success" else "HMAC-SHA256"
    params = dict(
        pid="1000", type="wxpay", out_trade_no=PREFIX + "-" + case,
        money="10.00" if case == "success" else "20.00",
        notify_url=CALLBACK + "/notify/" + case + "?route=fixture",
        return_url=RETURN + "/return/" + case,
        name="测试商品_A+B & 中文~", sitename="隔离测试商店", isHtml="1",
    )
    params["sign"] = signature(params, mode)
    params["sign_type"] = mode
    return params


def record(filename, value):
    with (DATA / filename).open("a", encoding="utf-8") as stream:
        stream.write(json.dumps(value, ensure_ascii=False) + "\n")


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def send(self, text, status=200, content_type="text/html; charset=utf-8"):
        body = text.encode()
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def page(self, title, body, status=200):
        self.send(
            '<!doctype html><html lang="zh"><meta charset="utf-8"><title>'
            + title + '</title><style>body{font:18px system-ui;max-width:850px;'
            'margin:40px auto;padding:20px}button{padding:12px;margin:12px}'
            'pre{white-space:pre-wrap;background:#eee;padding:20px}</style><h1>'
            + title + '</h1><p>隔离测试环境；仅合成订单，无真实付款。</p>'
            + body + "</html>", status,
        )

    def do_GET(self):
        parsed = urllib.parse.urlsplit(self.path)
        query = dict(urllib.parse.parse_qsl(parsed.query, keep_blank_values=True))
        if parsed.path == "/health":
            self.send("isolated-merchant", content_type="text/plain")
            return
        if parsed.path.startswith("/notify/"):
            signed = {key: value for key, value in query.items() if key != "route"}
            valid = bool(query.get("sign")) and hmac.compare_digest(
                query.get("sign", ""), signature(signed, query.get("sign_type")),
            )
            case = parsed.path.rsplit("/", 1)[-1]
            with LOCK:
                COUNTS[case] = COUNTS.get(case, 0) + 1
                status = 400 if not valid else (503 if case == "retry" and COUNTS[case] == 1 else 200)
                record("callback.jsonl", dict(case=case, attempt=COUNTS[case],
                       valid_signature=valid, query=query, status=status, time=time.time()))
            self.send("success" if status == 200 else "retry" if status == 503 else "invalid",
                      status, "text/plain")
            return
        if parsed.path.startswith("/return/"):
            valid = (
                query.get("trade_status") == "TRADE_SUCCESS"
                and bool(query.get("sign"))
                and hmac.compare_digest(query["sign"], signature(query, query.get("sign_type")))
                and query.get("out_trade_no", "").startswith(PREFIX + "-")
            )
            with LOCK:
                record("return.jsonl", dict(path=parsed.path, host=self.headers.get("Host"),
                       valid_signature=valid, query=query, time=time.time()))
            self.page("商户支付结果" if valid else "商户验签失败",
                      "<h2>" + ("支付成功；同步跳转签名：通过" if valid else "返回参数无效")
                      + "</h2><pre>" + html.escape(json.dumps(query, ensure_ascii=False, indent=2))
                      + "</pre>", 200 if valid else 400)
            return
        if parsed.path != "/":
            self.send("not found", 404, "text/plain")
            return
        forms = []
        for case, label, endpoint in [
            ("success", "下单：MD5", "/createOrder"),
            ("retry", "下单：HMAC 通知重试", "/createOrder"),
        ]:
            inputs = "".join('<input type="hidden" name="' + key + '" value="'
                             + html.escape(value, quote=True) + '">'
                             for key, value in parameters(case).items())
            forms.append('<form method="post" action="' + PUBLIC + endpoint + '">'
                         + inputs + "<button>" + label + "</button></form>")
        self.page("隔离测试商店", "".join(forms))


if __name__ == "__main__":
    DATA.mkdir(exist_ok=True)
    http.server.ThreadingHTTPServer(("0.0.0.0", 80), Handler).serve_forever()
