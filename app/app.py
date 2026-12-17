"""Notes API: the one small app every task in the lab deploys.

Deliberately tiny and dependency-light so the infrastructure is the lesson.

    GET  /health        -> 200 {"ok": true} if the database answers, else 503
    GET  /notes         -> latest 50 notes
    POST /notes         -> body: {"body": "text"}  -> 201 with the new row

Config (environment variables):
    DATABASE_DSN  libpq connection string, e.g. "dbname=notes user=notes host=/var/run/postgresql"
    HOST          interface to bind (default 127.0.0.1)
    PORT          port to listen on (default 8000)
"""
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import psycopg2

DSN = os.environ["DATABASE_DSN"]  # fail loudly at start if it is missing


def query(sql, params=(), fetch=True):
    # One short-lived connection per request: simple and obviously correct.
    # Task 5 will show why this stops being fine.
    conn = psycopg2.connect(DSN, connect_timeout=3)
    try:
        with conn, conn.cursor() as cur:
            cur.execute(sql, params)
            return cur.fetchall() if fetch else None
    finally:
        conn.close()


class Handler(BaseHTTPRequestHandler):
    def _send(self, code, payload):
        data = json.dumps(payload, default=str).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        try:
            if self.path == "/health":
                query("SELECT 1")
                return self._send(200, {"ok": True})
            if self.path == "/notes":
                rows = query("SELECT id, body, created_at FROM notes ORDER BY id DESC LIMIT 50")
                return self._send(200, [{"id": r[0], "body": r[1], "created_at": r[2]} for r in rows])
            return self._send(404, {"error": "not found"})
        except psycopg2.Error as e:
            return self._send(503, {"error": "database unavailable", "detail": str(e).strip()})

    def do_POST(self):
        if self.path != "/notes":
            return self._send(404, {"error": "not found"})
        try:
            length = int(self.headers.get("Content-Length", 0))
            body = json.loads(self.rfile.read(length))["body"]
            row = query(
                "INSERT INTO notes (body) VALUES (%s) RETURNING id, body, created_at",
                (body,),
            )[0]
            return self._send(201, {"id": row[0], "body": row[1], "created_at": row[2]})
        except (ValueError, KeyError):
            return self._send(400, {"error": 'send JSON like {"body": "text"}'})
        except psycopg2.Error as e:
            return self._send(503, {"error": "database unavailable", "detail": str(e).strip()})


if __name__ == "__main__":
    host = os.environ.get("HOST", "127.0.0.1")
    port = int(os.environ.get("PORT", "8000"))
    print(f"notes api listening on {host}:{port}", flush=True)
    ThreadingHTTPServer((host, port), Handler).serve_forever()
