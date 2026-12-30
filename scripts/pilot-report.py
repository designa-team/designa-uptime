#!/usr/bin/env python3
"""Evaluate the last 576 completed five-minute slots from real Lambda logs."""
import argparse
import datetime as dt
import json
import math
import os
import re
import subprocess
import sys

SLOTS = 576
PERIOD = 300
ROUND = re.compile(r"round=(\S+) mode=(\w+) elapsedMs=(\d+) completed=(true|false)")

def date(timestamp):
    return dt.datetime.fromtimestamp(timestamp, dt.timezone.utc).isoformat()

def evaluate(events, end):
    start = end - PERIOD * SLOTS
    runs = {}
    for event in events:
        m = ROUND.search(event["message"])
        if not m or m[4] != "true":
            continue
        at = int(dt.datetime.fromisoformat(m[1].replace("Z", "+00:00")).timestamp())
        if start <= at < end:
            slot = at // PERIOD * PERIOD
            runs[slot] = max(int(m[3]), runs.get(slot, 0))
    values = sorted(runs.values())
    coverage = len(values) / SLOTS
    latency = values[math.ceil(len(values) * 0.95) - 1] / 1000 if values else None
    # Estimate with zero compute allowance, the CloudFront Free plan, and a
    # conservative fixed allowance for S3, alarms, scheduler and catalog.
    cost = (sum(values) / len(values) / 1000 * 8640 * 0.25 * 0.000014 + 0.65) if values else None
    return dict(start=date(start), endExclusive=date(end), completed=len(values),
                expected=SLOTS, coveragePercent=round(100 * coverage, 3),
                p95Seconds=latency, estimatedMonthlyUSD=round(cost, 2) if values else None,
                passed=coverage >= .995 and latency < 120 and cost < 5)

def main():
    parser = argparse.ArgumentParser(description="Valida las últimas 48 horas de Monitor Designa")
    parser.add_argument("--logs", help="JSON local de aws logs filter-log-events")
    parser.add_argument("--end", help="Fin UTC exclusivo, p. ej. 2027-01-01T02:00:00Z")
    args = parser.parse_args()
    now = dt.datetime.now(dt.timezone.utc)
    if args.end:
        now = dt.datetime.fromisoformat(args.end.replace("Z", "+00:00"))
        if now.tzinfo is None:
            parser.error("Incluye la zona horaria")
    end = int(now.timestamp()) // PERIOD * PERIOD
    if args.logs:
        with open(args.logs, encoding="utf-8") as f:
            events = json.load(f)["events"]
    else:
        events = json.loads(subprocess.check_output([
            "aws", "--region", os.getenv("AWS_REGION", "mx-central-1"), "logs",
            "filter-log-events", "--log-group-name", "/aws/lambda/designa-uptime",
            "--start-time", str((end - SLOTS * PERIOD) * 1000),
            "--end-time", str(end * 1000), "--filter-pattern", '"round="',
            "--output", "json", "--no-cli-pager"
        ]))["events"]
    report = evaluate(events, end)
    print(json.dumps(report, indent=2))
    return 0 if report["passed"] else 1

if __name__ == "__main__":
    sys.exit(main())
