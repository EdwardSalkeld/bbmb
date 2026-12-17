"""Compare identical benchmark workloads without trusting arbitrary log text."""

import statistics
import sys
from collections import defaultdict
from pathlib import Path


def measurements(path):
    samples = defaultdict(list)
    for line in path.read_text().splitlines():
        if not line.startswith("Benchmark"):
            continue
        name, _, *fields = line.split()
        metrics = dict(zip(fields[1::2], fields[::2], strict=True))
        if name == "BenchmarkListAvailableQueues":
            samples["Discovery"].append(float(metrics["ns/op"]))
        elif name in ("BenchmarkDelivery/Async", "BenchmarkDelivery/Sync"):
            mode = name.split("/")[1]
            for op in ("Enqueue", "Pickup", "Ack"):
                samples[f"{mode} {op}"].append(float(metrics[op.lower() + "-ns/op"]))
            samples[f"{mode} Total"].append(float(metrics["ns/op"]))
    expected = {
        f"{mode} {op}"
        for mode in ("Async", "Sync")
        for op in ("Enqueue", "Pickup", "Ack", "Total")
    }
    if not expected.issubset(samples) or any(len(v) != 6 for v in samples.values()):
        raise ValueError(f"Incomplete benchmark samples in {path}")
    return {key: statistics.median(values) / 1000 for key, values in samples.items()}


def rows(main, pr):
    for key in dict.fromkeys([*pr, *main]):
        before, after = main.get(key), pr.get(key)
        if before is None:
            change = "new"
        elif after is None:
            change = "unavailable"
        else:
            change = f"{(after / before - 1) * 100:+.1f}%"
        values = ["—" if v is None else f"{v:.2f}" for v in (before, after)]
        yield f"| {key} | {values[0]} | {values[1]} | {change} |"


if __name__ == "__main__":
    root = Path(sys.argv[1])
    for row in rows(measurements(root / "main.txt"), measurements(root / "pr.txt")):
        print(row)
