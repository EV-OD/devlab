"""Stats worker: every few seconds, count the notes and record the number.

It runs on a different machine from the API, so it has to reach the database
over the network. Used from Task 03 onward.

Config (environment variables):
    DATABASE_DSN  libpq connection string, e.g.
                  "host=10.99.0.2 dbname=notes user=notes_worker passfile=/etc/notes-worker/pgpass"
    INTERVAL      seconds between samples (default 10)

Table it writes to (created in Task 03):
    note_stats(id serial primary key, note_count integer not null, taken_at timestamptz default now())
"""
import os
import sys
import time

import psycopg2

DSN = os.environ["DATABASE_DSN"]
INTERVAL = int(os.environ.get("INTERVAL", "10"))


def tick():
    # A fresh short-lived connection each time: slow, but if the network or the
    # database goes away the next tick recovers with no extra code.
    conn = psycopg2.connect(DSN, connect_timeout=5)
    try:
        with conn, conn.cursor() as cur:
            cur.execute("SELECT count(*) FROM notes")
            n = cur.fetchone()[0]
            cur.execute("INSERT INTO note_stats (note_count) VALUES (%s)", (n,))
        print(f"recorded {n} notes", flush=True)
    finally:
        conn.close()


if __name__ == "__main__":
    while True:
        try:
            tick()
        except psycopg2.Error as e:
            print(f"error: {str(e).strip()}", file=sys.stderr, flush=True)
        time.sleep(INTERVAL)
