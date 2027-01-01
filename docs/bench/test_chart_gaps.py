"""Missing measurements in chart.py. Run: python3 -m unittest docs/bench/test_chart_gaps.py"""

import csv
import os
import re
import subprocess
import sys
import tempfile
import unittest

CHART = os.path.join(os.path.dirname(os.path.abspath(__file__)), "chart.py")
MACHINE = "Test machine"
STAMP = "2026-12-01T10:00:00-0500"
STALE = "old summary\n"


def queue_rows(walls, agents=2):
    """walls: {arm: {round: wall, "" for a blank one}}"""
    common = {
        "machine": MACHINE, "agents": agents, "check_capacity": 1, "exit": 0, "flag": "",
        "started_at": STAMP, "wk_version": "0.3.1", "load1": "2.00", "mem_free_pct": 90,
    }
    rows = []
    for arm, by_round in walls.items():
        for run, wall in by_round.items():
            rows.append({**common, "way": arm, "run": run, "step": "wall", "seconds": wall})
            for agent in range(1, agents + 1):
                rows.append({
                    **common, "way": arm, "run": run, "step": "cold", "agent": agent, "cached": 0,
                    "start_offset_s": 0, "seconds": 3, "log_run_s": 2, "log_wait_s": 1,
                })
    return rows


def capacity_row(arm, run, step, seconds):
    return {
        "machine": MACHINE, "builds": 6, "way": arm, "run": run, "step": step, "seconds": seconds,
        "exit": 0, "flag": "", "started_at": STAMP, "wk_version": "0.3.1", "load1": "2.00", "mem_free_pct": 90,
    }


def capacity_samples(arm, run, swaps, mem_free_pct=90):
    return [
        {
            "machine": MACHINE, "builds": 6, "way": arm, "run": run, "t": t,
            "free_mb": 30000, "swap_mb": swap, "mem_free_pct": mem_free_pct, "load1": "2.00",
        }
        for t, swap in enumerate(swaps)
    ]


def gc_rows(loads, mems):
    return [
        {
            "step": "dry", "run": i, "seconds": 4, "flag": "", "started_at": STAMP,
            "wk_version": "0.3.1", "wk_commit": "abc", "load1": load, "mem_free_pct": mem,
        }
        for i, (load, mem) in enumerate(zip(loads, mems), 1)
    ]


class ChartCase(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.data = os.path.join(folder.name, "data")
        self.out = os.path.join(folder.name, "out")
        os.mkdir(self.data)
        os.mkdir(self.out)
        with open(os.path.join(self.out, "SUMMARY.md"), "w") as f:
            f.write(STALE)

    def write_csv(self, name, rows):
        columns = list(dict.fromkeys(column for row in rows for column in row))
        with open(os.path.join(self.data, name), "w", newline="") as f:
            writer = csv.DictWriter(f, columns)
            writer.writeheader()
            writer.writerows(rows)

    def run_chart(self):
        env = {**os.environ, "BENCH_DATA": self.data, "BENCH_OUT": self.out}
        done = subprocess.run([sys.executable, "-B", CHART], env=env, capture_output=True, text=True)
        self.assertEqual(done.returncode, 0, done.stderr)
        summary = self.read_out("SUMMARY.md")
        self.assertNotEqual(summary, STALE)
        return summary

    def read_out(self, name):
        with open(os.path.join(self.out, name)) as f:
            return f.read()

    def has_out(self, name):
        return os.path.exists(os.path.join(self.out, name))


class QueueRound(ChartCase):
    def assert_round(self, walls, run, off, on):
        self.write_csv("G-queue.csv", queue_rows(walls))
        summary = self.run_chart()
        self.assertIn(
            f"done at {off} s without the cache and {on} s with it (round {run}, the median round)", summary
        )
        svg = self.read_out("G-queue.svg")
        self.assertIn(f">2 agents, round {run}<", svg)
        self.assertIn(f">all done at {off} s;", svg)
        self.assertIn(f">all done at {on} s;", svg)
        return summary

    def assert_no_chart(self, walls):
        self.write_csv("G-queue.csv", queue_rows(walls))
        summary = self.run_chart()
        self.assertFalse(self.has_out("G-queue.svg"))
        self.assertNotIn("README text", summary)
        return summary

    def test_median_round_without_cache_on(self):
        summary = self.assert_round(
            {"cache_off": {2: 10, 3: 30, 4: 20, 5: 22}, "cache_on": {2: 5, 3: 6, 5: 7}}, 5, "22.0", "7.0"
        )
        self.assertIn("| 2 | cache_off | 4 | 21.00 | 10.00 | 30.00 |", summary)
        self.assertIn("| 2 | cache_on | 3 | 6.00 | 5.00 | 7.00 |", summary)

    def test_blank_cache_on_wall_is_no_wall(self):
        self.assert_round(
            {"cache_off": {2: 10, 3: 30, 4: 20, 5: 22}, "cache_on": {2: 5, 3: 6, 4: "", 5: 7}}, 5, "22.0", "7.0"
        )

    def test_blank_cache_off_wall_is_no_wall(self):
        self.assert_round(
            {"cache_off": {2: "", 3: 30, 4: 20, 5: 22}, "cache_on": {2: 5, 3: 6, 4: 8, 5: 7}}, 5, "22.0", "7.0"
        )

    def test_lowest_cache_on_round_without_cache_off(self):
        self.assert_round({"cache_off": {3: 30, 4: 22, 5: 20}, "cache_on": {2: 5, 3: 6, 5: 7}}, 5, "20.0", "7.0")

    def test_gap_outside_the_median_round_still_moves_the_median(self):
        self.assert_round({"cache_off": {2: 10, 3: 30, 4: 20}, "cache_on": {3: 6, 4: 8}}, 4, "20.0", "8.0")
        self.assert_round({"cache_off": {2: 30, 3: 10, 4: 20}, "cache_on": {3: 6, 4: 8}}, 3, "10.0", "6.0")

    def test_complete_even_count_takes_lower_median(self):
        self.assert_round(
            {"cache_off": {1: 1, 2: 10, 3: 30, 4: 20, 5: 22}, "cache_on": {1: 1, 2: 5, 3: 6, 4: 8, 5: 7}},
            4, "20.0", "8.0",
        )

    def test_complete_odd_count_takes_median(self):
        self.assert_round({"cache_off": {2: 10, 3: 30, 4: 20}, "cache_on": {2: 5, 3: 6, 4: 8}}, 4, "20.0", "8.0")

    def test_tie_goes_to_lower_round(self):
        self.assert_round({"cache_off": {5: 20, 3: 20, 2: 20}, "cache_on": {5: 7, 3: 6}}, 3, "20.0", "6.0")

    def test_round_one_used_when_alone(self):
        self.assert_round({"cache_off": {1: 9}, "cache_on": {1: 4}}, 1, "9.0", "4.0")

    def test_round_one_not_used_to_fill_a_gap(self):
        self.assert_no_chart({"cache_off": {1: 9, 2: 10}, "cache_on": {1: 4}})

    def test_no_common_round_leaves_chart_out(self):
        summary = self.assert_no_chart({"cache_off": {3: 30, 4: 20}, "cache_on": {2: 5, 5: 7}})
        self.assertIn("| 2 | cache_off | 2 | 25.00 |", summary)
        self.assertIn("| 2 | cache_on | 2 | 6.00 |", summary)

    def test_all_blank_arm_leaves_chart_out(self):
        summary = self.assert_no_chart({"cache_off": {2: 10, 3: 30}, "cache_on": {2: "", 3: ""}})
        self.assertNotIn("| 2 | cache_on |", summary)

    def test_other_agent_count_keeps_its_panel(self):
        self.write_csv(
            "G-queue.csv",
            queue_rows({"cache_off": {2: 10, 3: 30}, "cache_on": {2: 5, 3: 6}})
            + queue_rows({"cache_off": {2: 40}, "cache_on": {3: 50}}, agents=4),
        )
        self.run_chart()
        svg = self.read_out("G-queue.svg")
        self.assertIn(">2 agents, round 2<", svg)
        self.assertNotIn(">4 agents, round", svg)


class SwapGrowth(ChartCase):
    def run_capacity(self, cap1_runs, cap2_runs, mem_free_pct=90):
        """Capacity 2 is the faster arm, so its swap and memory decide between the two."""
        rows, samples = [], []
        for arm, wall, runs in (("cap1", 100, cap1_runs), ("cap2", 95, cap2_runs)):
            for run, swaps in enumerate(runs, 1):
                rows += [capacity_row(arm, run, "wall", wall), capacity_row(arm, run, "build1", 50)]
                samples += capacity_samples(arm, run, swaps, mem_free_pct if arm == "cap2" else 90)
        self.write_csv("D-capacity.csv", rows)
        self.write_csv("D-capacity-samples.csv", samples)
        return self.run_chart()

    def assert_swap(self, summary, growth, start):
        line = next(line for line in summary.splitlines() if line.startswith(f"| {MACHINE} | 6 | cap2 |"))
        cells = [cell.strip() for cell in line.split("|")]
        self.assertEqual((cells[13], cells[14]), (growth, start))

    def assert_cap2_safe(self, summary, safe):
        self.assertIn(f"safe arms {'cap1, cap2' if safe else 'cap1'};", summary)

    def run_slow_cap1(self, cap2_runs):
        """Capacity 1 is over 10 percent slower, so capacity 2 is the advice while it is safe."""
        rows = [capacity_row("cap1", 1, "wall", 200)]
        samples = capacity_samples("cap1", 1, [0, 0])
        for run, swaps in enumerate(cap2_runs, 1):
            rows.append(capacity_row("cap2", run, "wall", 100))
            samples += capacity_samples("cap2", run, swaps)
        self.write_csv("D-capacity.csv", rows)
        self.write_csv("D-capacity-samples.csv", samples)
        return self.run_chart()

    def assert_advice(self, summary, capacity):
        self.assertEqual(re.findall(r"`\[slots\.heavy\] capacity = (\d+)`", summary), [str(capacity)])

    def test_blank_first_sample_keeps_capacity_two(self):
        summary = self.run_slow_cap1([["", 2000, 2000]])
        self.assert_swap(summary, "0", "2000")
        self.assert_advice(summary, 2)

    def test_complete_steady_swap_gives_the_same_advice(self):
        summary = self.run_slow_cap1([[2000, 2000, 2000]])
        self.assert_swap(summary, "0", "2000")
        self.assert_advice(summary, 2)

    def test_real_zero_first_sample_gives_capacity_one(self):
        summary = self.run_slow_cap1([["0.00", 2000, 2000]])
        self.assert_swap(summary, "2000", "0")
        self.assert_advice(summary, 1)

    def test_several_blank_samples_before_the_first_reading(self):
        summary = self.run_capacity([[0, 0]], [["", "", 2000, 2300]])
        self.assert_swap(summary, "300", "2000")
        self.assert_cap2_safe(summary, True)

    def test_blank_then_real_zero_starts_at_zero(self):
        summary = self.run_capacity([[0, 0]], [["", 0, 2000]])
        self.assert_swap(summary, "2000", "0")
        self.assert_cap2_safe(summary, False)

    def test_later_blank_sample_changes_nothing(self):
        summary = self.run_capacity([[0, 0]], [[2000, "", 2100]])
        self.assert_swap(summary, "100", "2000")
        self.assert_cap2_safe(summary, True)

    def test_growth_limit_after_a_blank_sample(self):
        for peak, safe in ((3023, True), (3024, False)):
            with self.subTest(peak=peak):
                summary = self.run_capacity([[0, 0]], [["", 2000, peak]])
                self.assert_swap(summary, str(peak - 2000), "2000")
                self.assert_cap2_safe(summary, safe)

    def test_memory_limit_after_a_blank_sample(self):
        for pct, safe in ((25, True), (24, False)):
            with self.subTest(pct=pct):
                summary = self.run_capacity([[0, 0]], [["", 2000, 2000]], mem_free_pct=pct)
                self.assert_cap2_safe(summary, safe)

    def test_run_without_reading_leaves_the_other_run(self):
        summary = self.run_capacity([[0, 0]], [["", ""], [2000, 2100]])
        self.assert_swap(summary, "100", "2000")
        self.assert_cap2_safe(summary, True)

    def test_run_without_reading_does_not_hide_growth(self):
        summary = self.run_capacity([[0, 0]], [["", ""], [2000, 4000]])
        self.assert_swap(summary, "2000", "2000")
        self.assert_cap2_safe(summary, False)

    def test_arm_without_reading_has_empty_swap_cells(self):
        self.assert_swap(self.run_capacity([[0, 0]], [["", ""], ["", ""]]), "", "")


class RunConditions(ChartCase):
    def assert_conditions(self, loads, mems, cells):
        self.write_csv("E.csv", gc_rows(loads, mems))
        self.assertIn(f"| E | {len(loads)} | 1 | {cells} | 0 | 0 |\n", self.run_chart())

    def test_no_memory_reading(self):
        self.assert_conditions(["2.50", "3.00"], ["", ""], "2.50 | 3.00 | ")

    def test_no_load_reading(self):
        self.assert_conditions(["", ""], ["90", "85"], " |  | 85")

    def test_no_reading_at_all(self):
        self.assert_conditions(["", ""], ["", ""], " |  | ")

    def test_one_reading_is_enough(self):
        self.assert_conditions(["", "3.00"], ["85", ""], "3.00 | 3.00 | 85")

    def test_zero_is_a_reading(self):
        self.assert_conditions(["0", "0"], ["0", "0"], "0.00 | 0.00 | 0")

    def test_complete_readings(self):
        self.assert_conditions(["2.50", "3.00"], ["90", "85"], "2.50 | 3.00 | 85")

    def test_scenario_without_reading_leaves_the_others(self):
        self.write_csv("E.csv", gc_rows(["", ""], ["", ""]))
        self.write_csv("G-queue.csv", queue_rows({"cache_off": {2: 10}, "cache_on": {2: 5}}))
        summary = self.run_chart()
        self.assertTrue(self.has_out("G-queue.svg"))
        self.assertIn("| E | 2 | 1 |  |  |  | 0 | 0 |\n", summary)
        self.assertIn("| G-queue | 6 | 1 | 2.00 | 2.00 | 90 | 0 | 0 |\n", summary)

    def run_six_builds(self, loads):
        row = {"way": "plain", "run": 1, "exit": 0, "flag": "", "started_at": STAMP, "wk_version": "0.3.1", "wk_commit": "abc", "load1": loads[0], "mem_free_pct": 90}
        self.write_csv("D.csv", [{**row, "step": "wall", "seconds": 60}, {**row, "step": "build1", "seconds": 50}])
        self.write_csv("D-samples.csv", [
            {"way": "plain", "run": 1, "t": t, "free_mb": 30000, "swap_mb": 0, "mem_free_pct": 90, "load1": load}
            for t, load in enumerate(loads)
        ])
        return self.run_chart()

    def test_six_builds_without_load_reading(self):
        summary = self.run_six_builds(["", ""])
        self.assertIn("| 0 | 0 | 90 |  |  |\n", summary)
        self.assertIn("| D | 2 | 1 |  |  | 90 | 0 | 0 |\n", summary)

    def test_six_builds_with_load_readings(self):
        summary = self.run_six_builds(["2.00", "3.50"])
        self.assertIn("| 0 | 0 | 90 | 3.50 |  |\n", summary)
        self.assertIn("| D | 2 | 1 | 2.00 | 2.00 | 90 | 0 | 0 |\n", summary)


if __name__ == "__main__":
    unittest.main()
