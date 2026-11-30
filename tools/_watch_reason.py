#!/usr/bin/env python3
"""Watch orig DB cache_health_status_reason for 8 min, log distinct forms."""
import subprocess, time, sys
T0 = time.time()
seen = {}
while time.time() - T0 < 480:
    out = subprocess.run(["docker", "exec", "kb-ddl-test-mysql", "mysql", "-uroot", "-pkuboard",
        "-D", "kuboard_orig", "-e",
        "SELECT id, cache_health_status_reason FROM kb_cluster"], capture_output=True, text=True).stdout
    for line in out.splitlines()[1:]:
        if "\t" in line:
            k, v = line.split("\t", 1)
            if v not in seen:
                seen[v] = time.strftime("%H:%M:%S")
                print(f"{seen[v]} | {k} | {v}", flush=True)
    time.sleep(10)
print("DONE", flush=True)
