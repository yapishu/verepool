## Correctness argument

State the observable behavior that must be preserved. Explain why the change preserves it, including its assumptions, boundary cases, error behavior, and any effects on noun ownership or sharing. For a fast path, identify the guard and explain why every input it accepts is equivalent to the baseline. Identify any cases that remain unproven.

## Correctness evidence

Identify the pinned commits, checks, fixtures, and raw evidence. Describe which products, errors, and effects were compared, and where the comparison could miss a regression. Label formal proofs, informal arguments, and test results accurately.

## Paired benchmarks

Replace the example row with measured values. Use one row per workload and metric, including regressions and neutral results. State the unit and whether lower or higher is better.

| Workload | Metric (unit) | Baseline | Candidate | Paired change | Pairs | Uncertainty |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| [fixture] | [metric and unit] | [measured] | [measured] | [effect] | [n] | [spread or interval] |

Describe the run order, hardware, compiler, warm-up, estimator, and resource tradeoffs. Link or identify the raw samples. If measurements are unavailable, explain what prevented the comparison.
