# TODO

## Open

8. Speed restrictions, temporary and permanent (parked with bridges/tunnels: docs/trainapp/bridges_psrs_tunn/plan.md).
9. Level crossings and caution orders (would sit in TODO 8's feature list).
18. Safety check speed. Phases 1–2 built: sl-12 20.1 → 1.9 s, sl-24 29.8 → 13.5 s, same logs (docs/trainapp/perf_cache). Open: incremental check (option C), worth ~1 s on sl-24.
19. Reversals at termini and junctions. Built: reversing at a stop (`reverse`, `reversal_min`), rake links at termini (`forms`, `turnaround_min`, sl-irl-wed's two at TPJ from indiarailinfo), and the tools (docs/trainapp/reversals). Open: the IR minutes (`reversal_min`, `turnaround_min`).
22. Signal aspects. Requesting on approach is built (TRACK_APPROACH).
23. Overlap: hold track and switches beyond a stop signal (length-based carve-out of the next segment).
24. SPADs and failures: unmodelled on purpose; need a seeded random source.
25. Automatic signals on plain line could skip the safety check.
29. Safety check's precedence-mode reasoning (judge at route end, one move on a stop at a time) only runs with precedence on. Make it the default; changes logs.
30. Precedence projections assume free running once off; account for trains ahead.
32. Timetable generation is order-dependent (priority, then first come). Search other orders / crossing loops.
33. Time-distance graph needs a single line; draw branched worlds per route (WJN-EJN, WJN-NJN).
35. Projections flicker: `blockedUntil` takes the latest blocked track though retry is on the first; a projection built during another's build is cached in its weaker form.
36. Stand/reception prediction cost: path enumeration and `canReach` cached (sl-6 4.1 → 0.9 s). Open: cache the predictions across grants (option A).

## Done

1. Signalling: signals and platform ends bound MA sections (aspects → 22).
2. SwitchBlocks.
3. Interlocking out of Dispatcher.
4. Sim split into TrainController/Dispatcher.
5. Movement authority, MA/schedule end events.
6. Priority wake-up: class priority (JSON) + delay bands, then FIFO (sim/priority.go).
7. Accel/braking motion; tractive effort, gradients deferred (railway/motion).
10. Path to station: `Dispatcher.RequestEntry` / `RequestRoute` (sim/dispatcher.go).
11. MovementAuthorityEnded: held at signal, asks for next section (sim/controller.go).
12. RouteGranted from world entry and from signal stops.
13. Sim owns the Interlocking; World stays static.
14. TryReservePathToTrack removed.
15. MA and reservations one signal section at a time.
16. Blocker-aware retry (des.WaitList, ConflictError.Blockers).
17. Station exit verifier → safety check (sim/safety.go).
20. Precedence: holds, overtakes, crossings (sim/precedence.go).
21. Train length: head/rear, TRACK_EXITED, platform choice by length (railway/ops/body.go).
26. Not needed: the real single line is its own world.
27. Same-instant hops; MinDeltaTime is 0.001 min.
28. Through-track refuge, `through_track_max_stay_min` (docs/trainapp/through_refuge).
31. Trains from JSON (`-schedule`, ops.LoadTrains); generated timetables re-run.
34. Halts aren't block stations: PDKT–TYM and CTND–KKDI are one absolute block each on the real single line (docs/trainapp/absolute_block). The double line's halts are left as they were.
