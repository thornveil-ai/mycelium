#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Generate daily anomaly report from anomaly logs."""

import sys
sys.path.insert(0, "/opt/rigrun/lib")

from anomaly_tracker import AnomalyTracker
from session_state import SessionMetrics
from datetime import datetime, timezone
import os

REPORT_DIR = "/opt/rigrun/reports"
os.makedirs(REPORT_DIR, exist_ok=True)

def main():
    date_str = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    if len(sys.argv) > 1:
        date_str = sys.argv[1]

    tracker = AnomalyTracker(session_id="report", session_metrics=SessionMetrics())
    report = tracker.generate_daily_summary(date_str)

    report_path = os.path.join(REPORT_DIR, f"anomaly-{date_str}.md")
    with open(report_path, "w") as f:
        f.write(report)
    print(f"Report written to {report_path}")
    print(report)

if __name__ == "__main__":
    main()
