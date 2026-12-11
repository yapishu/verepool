#!/bin/sh
# Run immediately before timing builds made from the two source directories.
set -eu
fail() {
  echo "$*" >&2
  exit 1
}
[ "$#" -eq 3 ] || fail "Usage: sh check-baseline.sh TASK_SHA BASELINE_DIR CANDIDATE_DIR"
upstream=https://github.com/urbit/vere.git
ref=refs/heads/develop
remote=$(git ls-remote --exit-code "$upstream" "$ref")
head=${remote%%[[:space:]]*}
checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)
[ "$1" = "$head" ] || fail "Task baseline $1 differs from upstream develop $head at $checked"
base=$(git -C "$2" rev-parse --verify HEAD)
candidate=$(git -C "$3" rev-parse --verify HEAD)
[ "$base" = "$head" ] || fail "Baseline checkout is $base, expected $head"
git -C "$3" merge-base --is-ancestor "$head" "$candidate" || fail "Candidate must include upstream develop $head"
for checkout in "$2" "$3"; do
  changes=$(git -C "$checkout" status --porcelain --untracked-files=normal --ignore-submodules=none)
  [ -z "$changes" ] || fail "Build from a clean checkout: $checkout"
done
printf 'Upstream: %s %s\nChecked (UTC): %s\nBaseline: %s\nCandidate: %s\n' "$upstream" "$ref" "$checked" "$base" "$candidate"
