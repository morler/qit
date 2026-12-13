#!/usr/bin/env python3

from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from runpy import run_path
import json
import os
import signal
import subprocess
import sys
from threading import Thread
from time import monotonic

probe = run_path(str(Path(__file__).with_name("check-timeout.py")))
process_tree, live = probe["process_tree"], probe["live"]
SAMPLE = "pilot-dry-batch-r0-A"
SOURCE = 'const v = await Promise.all([echo({value:5}), fail({reason:"dry-probe"}).catch(() => null)]); return JSON.stringify(v);'


def check(binary):
    observed = {}
    leftover = []
    with HTTPServer(("127.0.0.1", 0), Handler) as server:
        url = f"http://127.0.0.1:{server.server_port}/v1/responses"
        with subprocess.Popen([binary, "--local-pilot", url], stdout=subprocess.PIPE) as proc:
            server.root = proc.pid
            server.observed = observed
            server.requests = 0
            server.stopped_at = None
            server.next_at = None
            server.live_at_next = None
            thread = Thread(target=server.serve_forever)
            thread.start()
            try:
                log, _ = proc.communicate(timeout=25)
            finally:
                try:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=3)
                finally:
                    server.shutdown()
                    thread.join()
                    for pid, (_, started) in observed.items():
                        if live(pid, started):
                            leftover.append(pid)
                            signal_process(pid, started, signal.SIGKILL)
    if not observed or leftover:
        raise RuntimeError("did not observe a stopped worker and bubblewrap exit after timeout")
    records = [json.loads(line) for line in log.splitlines()]
    ends = [(r["sampleId"], r["status"]) for r in records if r["kind"] == "end"]
    if (proc.returncode != 1 or len(ends) != 6 or ends[0] != (SAMPLE, "worker-timeout")
            or any(status != "infrastructure-failure" for _, status in ends[1:])):
        raise RuntimeError(f"unexpected timeout log: {records}")
    if server.live_at_next != []:
        raise RuntimeError(f"timeout processes still live at next sample: {server.live_at_next}")
    if server.next_at is None or server.stopped_at is None or server.next_at - server.stopped_at < 9.5:
        raise RuntimeError("pilot advanced before the worker operation deadline")
    if records[-1] != {"kind": "complete", "samples": 6, "unexpected": 6} or server.requests != 6:
        raise RuntimeError("failed sample advanced to its next cell or did not finish recording")
    accepted = subprocess.run([binary, "--check-pilot-log", "/dev/stdin"], input=log,
                              stderr=subprocess.PIPE, timeout=3, check=False)
    if accepted.returncode != 1 or b'with status "success"' not in accepted.stderr:
        raise RuntimeError("pilot log verifier did not reject the failure")


def signal_process(pid, started, sig):
    try:
        fd = os.pidfd_open(pid)
        try:
            if not live(pid, started):
                return False
            signal.pidfd_send_signal(fd, sig)
            return True
        finally:
            os.close(fd)
    except ProcessLookupError:
        return False


class Handler(BaseHTTPRequestHandler):
    timeout = 3

    def log_message(self, *args):
        pass

    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))
        self.server.requests += 1
        if self.server.requests != 1:
            if self.server.requests == 2:
                self.server.next_at = monotonic()
                self.server.live_at_next = [pid for pid, (_, started) in self.server.observed.items()
                                            if live(pid, started)]
            self.send_error(503)
            return
        tree = process_tree(self.server.root, SAMPLE)
        workers = [pid for pid, (name, _) in tree.items() if name == b"/worker"]
        if len(workers) != 1 or {name for name, _ in tree.values()} != {b"/worker", b"/usr/bin/bwrap"}:
            self.send_error(500)
            return
        pid = workers[0]
        if not signal_process(pid, tree[pid][1], signal.SIGSTOP):
            self.send_error(500)
            return
        self.server.observed.update(tree)
        self.server.stopped_at = monotonic()
        event = {"type": "response.completed", "response": {
            "model": "gpt-5-mini-2025-08-07", "status": "completed", "output": [{
                "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": SOURCE}]
            }]
        }}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(f"data: {json.dumps(event)}\n\n".encode())


if __name__ == "__main__":
    if len(sys.argv) != 2 or not os.path.isabs(sys.argv[1]):
        sys.exit("usage: python3 testdata/check-pilot-timeout.py /absolute/path/to/paired-dry")
    check(sys.argv[1])
    print("local pilot: worker and bwrap exited after timeout; failure log rejected")
