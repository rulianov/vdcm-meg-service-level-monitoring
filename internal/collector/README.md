# internal/collector

Supervisor and scheduler for the per-vDCM polling loops
(`docs/ARCHITECTURE.md` §5.2, §10.1). The package has no database, HTTP or
Prometheus dependency: everything it needs is an interface.

## Wiring

```go
sup, err := collector.New(collector.Config{
    Registry: registry,      // List(ctx) + Changes(): which vDCMs exist
    Leaser:   collector.SingleReplica{}, // Postgres leaser arrives in M7-02
    Factory:  factory,       // builds the loops of one vDCM
    Sink:     sink,          // receives reachability changes
    Metrics:  metrics,       // self-metrics (default: no-op)
    Clock:    clock.Real{},  // always inject; tests use clock.Fake
    Logger:   logger,
})
err = sup.Run(ctx) // blocks until ctx is cancelled and every goroutine has exited
```

For each target that is `Enabled` **and** owned by the `Leaser`, the supervisor
calls the `LoopFactory` and starts one scheduler goroutine per returned `Loop`.
It re-lists the registry whenever `Registry.Changes()` or `Leaser.Changes()`
fires (and every `ResyncInterval`, default 1 min, as a safety net):

| Registry / lease change | Reaction |
|---|---|
| target added or enabled, ownership gained | loops start |
| target removed or disabled, ownership lost | loops stop, in-flight runs are cancelled, reachability is forgotten |
| any `Target` field changed (`Address`, `Revision`, ...) | loops restart; published reachability is kept |

`Target` is comparable on purpose. Bump `Target.Revision` to force a restart
after an edit that is not visible in the other fields (credentials, TLS mode).

## Registering loops (later tasks)

A task that adds a collector (alarm cursor, scrape, redundancy, inventory, ...)
only provides a `LoopFactory`, or a function that appends to a shared one; the
supervisor is not edited.

```go
func AlarmLoops(deps Deps) collector.LoopFactory {
    return func(t collector.Target) []collector.Loop {
        client := deps.Clients.For(t.ID)
        return []collector.Loop{{
            Name:     "alarm_cursor",
            Class:    collector.ClassREST,
            Interval: 5 * time.Second,
            Timeout:  5 * time.Second,
            Run: func(ctx context.Context) error {
                return deps.Alarms.Poll(ctx, t.ID, client)
            },
        }}
    }
}
```

`Loop` fields:

* `Name` unique within the target (used in logs and metrics).
* `Class` interface class exercised: `ClassREST`, `ClassSvcMetrics`,
  `ClassHostMetrics`; empty means "does not affect reachability" (for example
  the inventory loop).
* `Interval` period between run *starts*, must be positive.
* `Timeout` per-run bound, default `Interval`. The context given to `Run` is
  cancelled with cause `ErrRunTimeout`. **`Run` must honour its context**; a
  run that ignores it is never abandoned (ticks are skipped while it lasts).
* `Run` one cycle. Return the adapter's typed errors unchanged or wrapped with
  `%w`. Return `nil` for "nothing to do".

Combine several factories by concatenating their results in a small wrapper
func; loop names must stay unique.

## Scheduling rules

* **Jitter.** The first run is delayed by a random duration in `[0, Interval)`
  (`Config.Rand`, injectable) so 200 devices are never polled in the same
  instant. Later runs follow every `Interval`.
* **Overlap guard.** Each loop has at most one run in flight. A tick that
  arrives while the previous run is still executing is skipped and counted
  (`Metrics.RunSkipped`); skipped ticks are not caught up.
* **Back-off.** After the n-th consecutive failure the next attempt is
  `Interval * 2^(n-1)` after the failure (1x, 2x, 4x, ...), capped at
  `max(Config.MaxBackoff = 60 s, Interval)`. A success resets the streak and
  returns to the plain interval.
* **Circuit breaker.** After `BreakerThreshold` (5) consecutive failures the
  breaker is `open`: the loop only probes once per back-off period. A
  successful probe closes it. Transitions go to `Metrics.BreakerChanged`.
* **Isolation.** Every (target, loop) has its own goroutine, timer and run
  goroutine, so a hung vDCM never delays another one.
* **Time.** All waiting goes through `Config.Clock`; nothing calls
  `time.Now` or `time.Sleep`.

## Reachability

Loops with a `Class` feed a per-target, per-class state published to
`StateSink.ReachabilityChanged(targetID, class, state, since)` exactly once per
change (`since` is the monitor-clock time of the run that caused it). Mapping
(`errors.Is`, docs/API_SPEC.md §7.4):

| Run result | State |
|---|---|
| `nil`, `ErrBusy`, `ErrNotSupported`, `ErrDecode`, `ErrEndpointFailed` | `up` (the device answered) |
| `ErrUnreachable`, run timeout | `down` |
| `ErrAuth`, `ErrForbidden` | `auth_failed` |
| `ErrTLS` | `tls_error` |
| any other error | no change |

When several loops share a class the worst state wins
(`tls_error` > `auth_failed` > `down` > `up`). The sink is called under the
tracker lock: hand off to a channel and return quickly; never call back into
the Supervisor from it. `Supervisor.Reachability(id)` returns the current
snapshot.

## Self-metrics

`Metrics` has three methods: `RunObserved(target, loop, duration, err)`,
`RunSkipped` and `BreakerChanged`. `NopMetrics` is the default and
`MemoryMetrics` is an in-memory implementation for tests. A Prometheus adapter
implements the same interface in the metrics package.

## Introspection

`Supervisor.Status()` lists every running loop (starts, completions, skips,
failure streak, breaker state, last error); `Targets()` lists running target
IDs. Tests use these counters, which are updated only after a scheduler has
re-armed its timers, to synchronise with a fake clock without sleeping.
