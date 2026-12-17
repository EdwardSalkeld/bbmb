#!/usr/bin/env bash
# Usage from the PR checkout: bash .github/benchmarks/run.sh MAIN_CHECKOUT RESULTS_DIR
set -euo pipefail
main=$(realpath "$1")
mkdir -p "$2"
results=$(realpath "$2")
cp server/queue/benchmark_test.go "$main/server/queue/benchmark_test.go"
(cd "$main/server" && go test -c -o "$results/main.test" ./queue)
(cd server && go test -c -o "$results/pr.test" ./queue)

: > "$results/main.txt"
: > "$results/pr.txt"
measure() {
  "$results/$1.test" -test.run='^$' -test.cpu=1 \
    -test.bench='^Benchmark(Delivery|ListAvailableQueues)$' \
    -test.benchtime=500ms | tee -a "$results/$1.txt"
}

# Alternate the first binary to spread runner warmup and disk contention.
for i in {1..6}; do
  if (( i % 2 )); then
    measure main
    measure pr
  else
    measure pr
    measure main
  fi
done
