from pathlib import Path
import runpy
import unittest

report = runpy.run_path(str(Path(__file__).resolve().parents[1] / 'scripts/pilot-report.py'))

class ReportTest(unittest.TestCase):
    def test_coverage(self):
        end = 1800000000
        timing = report["date"]
        events = [{"message": f"round={timing(end-i*300)} mode=pilot elapsedMs=33000 completed=true"} for i in range(1,577)]
        check = report["evaluate"]
        self.assertTrue(check(events[:-2], end)["passed"])
        self.assertFalse(check(events[:-3]+events[:4], end)["passed"])
        self.assertFalse(check([], end)["passed"])
        for item in events[:35]:
            item["message"] = item["message"].replace("33000","122000")
        self.assertFalse(check(events, end)["passed"])
