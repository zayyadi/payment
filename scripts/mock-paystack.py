#!/usr/bin/env python3
"""Minimal mock of the Paystack endpoints this app calls, for local testing.

It answers every charge/verify/transfer with success (transfers start as
"pending" and settle as "success"), so the full top-up -> transfer -> withdrawal
-> settlement flow works without real Paystack credentials.

Run:
    python3 scripts/mock-paystack.py            # listens on 127.0.0.1:9999

Then point the server at it:
    PAYSTACK_BASE_URL=http://127.0.0.1:9999

This is a test harness only. Never use it in production.
"""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ADDR = ("127.0.0.1", 9999)


class Handler(BaseHTTPRequestHandler):
    def _send(self, data):
        body = json.dumps({"status": True, "message": "ok", "data": data}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _reference_from_body(self):
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            return json.loads(raw or b"{}").get("reference", "mock_ref")
        except Exception:
            return "mock_ref"

    def do_POST(self):
        if self.path.startswith("/charge"):
            self._send({"reference": self._reference_from_body(), "status": "success", "id": 1})
        elif self.path.startswith("/transfer"):
            # Accepted; the settlement worker will verify it to "success".
            self._send({"reference": self._reference_from_body(), "status": "pending"})
        else:
            self._send({})

    def do_GET(self):
        reference = self.path.rstrip("/").rsplit("/", 1)[-1]
        if self.path.startswith("/transaction/verify/"):
            self._send({"reference": reference, "status": "success"})
        elif self.path.startswith("/transfer/verify/"):
            self._send({"reference": reference, "status": "success"})
        else:
            self._send({})

    def log_message(self, *_args):
        pass


if __name__ == "__main__":
    print(f"mock paystack listening on http://{ADDR[0]}:{ADDR[1]}")
    ThreadingHTTPServer(ADDR, Handler).serve_forever()