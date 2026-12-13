#!/usr/bin/env python3

import json
import os
from pathlib import Path
import selectors
import subprocess
import sys
import time


SAMPLE = "fault-worker-timeout"


def process_tree(root, sample):
    processes = {}
    for path in Path("/proc").glob("[0-9]*/stat"):
        try:
            fields = path.read_bytes().rsplit(b")", 1)[1].split()
            pid = int(path.parent.name)
            processes[pid] = (int(fields[1]), fields[19])
        except (OSError, IndexError, ValueError):
            continue
    descendants = {root}
    while True:
        children = {pid for pid, (parent, _) in processes.items() if parent in descendants}
        if children <= descendants:
            break
        descendants |= children
    found = {}
    for pid in descendants - {root}:
        try:
            args = Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0")
        except OSError:
            continue
        if args[0] in (b"/worker", b"/usr/bin/bwrap") and sample.encode() in args:
            found[pid] = (args[0], processes[pid][1])
    return found


def live(pid, started):
    try:
        fields = Path(f"/proc/{pid}/stat").read_bytes().rsplit(b")", 1)[1].split()
        return fields[0] not in (b"Z", b"X") and fields[19] == started
    except FileNotFoundError:
        return False


def check(binary):
    deadline = time.monotonic() + 25
    observed = {}
    pending = b""
    log = bytearray()
    started = False
    proc = subprocess.Popen([binary, "--faults"], stdout=subprocess.PIPE)
    try:
        with selectors.DefaultSelector() as selector:
            selector.register(proc.stdout, selectors.EVENT_READ)
            while time.monotonic() < deadline:
                if started:
                    observed.update(process_tree(proc.pid, SAMPLE))
                if not selector.select(0.05):
                    continue
                data = os.read(proc.stdout.fileno(), 4096)
                if not data:
                    break
                log.extend(data)
                lines = (pending + data).split(b"\n")
                pending = lines.pop()
                for line in lines:
                    record = json.loads(line)
                    started |= record.get("kind") == "start" and record.get("sampleId") == SAMPLE
            else:
                raise RuntimeError("dry run did not finish within 25 seconds")
        if proc.wait(timeout=2) != 0:
            raise RuntimeError("dry run returned nonzero")
        if {name for name, _ in observed.values()} != {b"/worker", b"/usr/bin/bwrap"}:
            raise RuntimeError("did not observe both timeout worker and bwrap descendants")
        leftover = [pid for pid, (_, started_at) in observed.items() if live(pid, started_at)]
        if leftover:
            raise RuntimeError(f"timeout processes are still live: {leftover}")
        subprocess.run([binary, "--check-fault-log", "/dev/stdin"], input=bytes(log), check=True, timeout=3)
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait(timeout=3)
        proc.stdout.close()


if __name__ == "__main__":
    if len(sys.argv) != 2 or not os.path.isabs(sys.argv[1]):
        sys.exit("usage: python3 testdata/check-timeout.py /absolute/path/to/paired-dry")
    check(sys.argv[1])
    print("timeout worker and bwrap observed; none live after timeout; fault log accepted")
