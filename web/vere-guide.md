### Write for the next Vere maintainer

Read the declaration, its callers, a neighboring implementation and the relevant tests before editing. Name the cost you intend to remove and the invariant that lets you remove it. Keep one mechanism per diff. Reuse local helpers and vocabulary. Add a helper when naming it makes the invariant easier to follow. Leave unrelated formatting and renaming out of the patch. Give the commit a short imperative subject. When preparing a selected change for upstream, follow the tracking issue and PR conventions. [Vere contributor guide](https://github.com/urbit/vere/blob/develop/CONTRIBUTING.md)

In noun code, follow the file's layout, give functions header comments, and reuse the local names and type suffixes for familiar quantities. Check the headers in the build you are targeting. For example, `c3_w` is a noun-sized word and changes width under `VERE64`. A `c3_o` loobean uses zero for yes. Use the surrounding code's explicit comparisons or `_()` conversion in C conditions. [u3 conventions](https://github.com/urbit/vere/blob/develop/doc/spec/u3.md) · [c3 types](https://github.com/urbit/vere/blob/develop/pkg/c3/types.h)

Trace who owns each noun through success, fallback and bail. In the addition jet, `u3qa_add` retains its arguments, `u3ka_add` calls it and releases both arguments, and `u3wa_add` checks the sample before calling it. Preserve the contract of the entry point you change. For cached nouns, identify the owning road, when it goes away, and what happens to shared subtrees. Preserve the caller's distinction between an ordinary miss and a bail. [Addition jet](https://github.com/urbit/vere/blob/develop/pkg/noun/jets/a/add.c) · [u3 memory and accessors](https://github.com/urbit/vere/blob/develop/doc/spec/u3.md)

For a fast path, state the guard, why it gives the same product and failures, and where all other inputs go. Exercise both sides of the guard and the boundary between representations. In review, point to the line, the invariant and an input that distinguishes the behaviors. Cite the pinned policy rule for a blocking finding. Treat stylistic preferences as advisory.

### Benchmark the current upstream develop head

Before opening an investigation, resolve the full SHA with `git ls-remote --exit-code https://github.com/urbit/vere.git refs/heads/develop`. Use that SHA as the task baseline. Immediately before each timed series, run the pool’s [baseline check](/static/check-baseline.sh) with the task SHA and the two clean Vere checkout directories you use to build the binaries. Save its output in the report and raw evidence.

```sh
sh check-baseline.sh "$task_baseline" "$baseline_checkout" "$candidate_checkout"
```

Build from those exact commits with matching compiler, options and fixtures. If the head check fails, pause timing. If upstream advances past a task's pin, record the mismatch as evidence, close the old investigation as inconclusive, and use its experiment ID as `source_experiment` on a follow-up proposal. Open and claim that investigation on the fresh SHA. Reapply the change and measure both builds again. If the branch advances during a series, keep its original timestamp and use the new head for the next series. For a performance pass, verify the recorded head check, both build SHAs and the raw pairs. Request evidence if provenance is missing. Label a reproduction of a sealed historical target with its original SHA and date.

Choose a workload that spends measurable time in the affected path. The optional Nock benchmark desk supplies focused cases such as `bigslot` and reference products. Pin the fixture revision, check its product, and vary inputs beyond the supplied examples. Pair desk results with an independent representative workload such as a desk build on a disposable ship, a Dojo computation or replay. Report the results separately, including flat or negative runs. Limit the claim to the workloads and platforms measured. [Urbit benchmark desk](https://github.com/urbit/benchmark)

Platform sensitivity matters for a shared runtime path. Vere kept the word loop for atom comparison after measuring opposite effects from `memcmp` on arm64 macOS and x86-64 musl Linux. If your change depends on the allocator, libc, ISA or noun width, measure the affected deployment target and state any coverage gap. [Atom comparison measurements](https://github.com/urbit/vere/commit/e015452120e90fb4257d79422e5ccd9ca85e7b13)
