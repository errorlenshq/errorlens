---
title: Profiling
description: See which functions take the time in slow transactions, as flame graphs from sampled call stacks, and the slowest functions across all of them.
section: Features
order: 3.6
seo_title: Code Profiling with Flame Graphs
---

A trace tells you which span was slow. A profile tells you which line of code was busy. While a sampled transaction runs, the SDK reads its thread's call stack about 100 times a second and sends the stacks with the transaction.

## Turn it on

Profiling needs tracing. `profiles_sample_rate` is the share of *sampled transactions* that are also profiled:

```python
import errorlens

errorlens.init(
    dsn="https://<key>@errorlens.example.com/1",
    traces_sample_rate=0.1,
    profiles_sample_rate=1.0,  # profile every sampled transaction
)
```

The Python profiler runs one background thread for the whole process, reads stacks with `sys._current_frames()` and never runs code inside your threads. A profile stops on its own after 30 seconds or 3,000 samples. Its own frames are left out.

Other SDKs that send profiles in the common sample format (version 1) work too.

## Look at profiles

- **Performance → Profiles** lists the functions with the most *own time* (time in the function itself, not in what it calls) over the period, and recent profiles. Libraries are hidden unless you tick **Include libraries**. **Slowest** opens the profile where the function took longest.
- A **profile** shows a flame graph: the root on top, callees below, the width of a box is its time. Your code is highlighted. Click a box to zoom in, type a name to highlight it.
- The **trace view** links a profiled transaction to its profile.

## Storage and privacy

Profiles hold function names, file paths and line numbers, not variable values. They are compressed and, with [encryption](/docs/encryption/) on, encrypted with the organization's key. They follow the project's retention, at most 90 days.

Ingest allows at most 5 profiles per envelope and is rate limited per project, like replays.
