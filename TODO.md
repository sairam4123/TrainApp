~~1. Implement signalling, start with a simplified entry-gated signal system.~~ (signals and platform ends bound the sections a movement authority covers, see 15; aspects left for 22)
~~2. Implement SwitchBlocks for managing the switch state.~~
~~3. Refactor Interlocking code out of Dispatcher.~~
4. ~~Refactor Simulation into discrete parts, TrainController, Logging and Debug Dumping (TrainController and Dispatcher done; logging/dumping still live in sim.go)~~
~~5. Implement movement authority and MOVEMENT_AUTHORITY_END, SCHEDULE_END, etc. (ma/ScheduleEnd exist, but MovementAuthorized/MovementAuthorityEnded still empty stubs)~~
~~6. Rework reservation requests with priority requests & train priority.~~ (waiting requests are woken highest priority first, then FIFO; priority = class priority from a JSON config + delay bands, changeable with Sim.SetPriorityAt; see sim/priority.go)
~~7. Update physics, currently extremely simple constant speed calculation. t = d/s~~ (constant acceleration and braking, a lower limit held until the rear clears; tractive effort and gradients deferred. See railway/motion and docs/trainapp/length_dynamics/phase3.md)
8. Temporary Speed Restrictions and Permanent Speed Restrictions
9. Level crossings & caution orders
~~10. Implement RequestPathToStation, currently just panics. Fall back to last signal if platform reservation fails, only if another exit exists, else keep queued.~~
~~11. Handle MovementAuthorityEnded (empty case rn), check if at platform, else pathfind to one.~~
~~12. Handle RouteGranted from Home Signal Approach too, not just normal grants.~~
~~13. Move Interlocking out of Dispatcher into World.~~ (done differently: Sim owns the Interlocking and hands it to Dispatcher and TrainController; World stays static)
~~14. Deprecate TryReservePathToTrack once RequestPathToStation (10) works.~~
~~15. Cap movement authority at last available signal instead of granting whole path upfront, root cause of the coarse whole-leg locking thing.~~ (authority and reservations are one signal section at a time; platform ends count as signals)
~~16. Save the blocking edge on reservation failure so retry queue (6) can wake up the right train instead of retrying blind.~~ (des.WaitList, woken by ConflictError.Blockers)
~~17. Implement station exit verifier for (10)~~ (generalised into the safety check in sim/safety.go: no grant may leave a state where some train cannot finish its schedule)
18. Speed up the safety check for large worlds (cache static reachability per position/station, or check incrementally). Static reachability is cached and `Reach` uses bit sets (2026-12-15, docs/trainapp/perf_cache/plan.md); the incremental check is still open.
19. Model reversals so trains can change direction at termini and junctions.
~~20. Precedence: hold a lower-priority train (e.g. in a loop) so an approaching higher-priority one can overtake or cross. Priority (6) only orders trains already waiting on the same track. Must not fight the safety check.~~ (look-ahead, station plan, holds and platform moves, overrides; see sim/precedence.go and docs/trainapp/precedence/plan.md)
~~21. Train length: free a track only once the rear has cleared it (also stops switches unlocking under the tail). Needs several routes per train and a platform length check. Pairs with 7.~~ (head and rear pointers, TRACK_EXITED, trains across several routes, platform choice by length and the overhang dwell; see railway/ops/body.go and docs/trainapp/length_dynamics/phase2.md)
22. Signal aspects and requesting the next section on approach, once trains brake (7). Requesting on approach is built (TRACK_APPROACH, docs/trainapp/length_dynamics/phase3.md); signal aspects are not.
23. Overlap: hold track and switches beyond a stop signal. Needs a length-based carve-out of the next segment; only matters with 21 or 24.
24. SPADs and other failures: not modelled on purpose, they make a run probabilistic (see README). Would need a seeded random source and braking (7).
25. Automatic signals on plain line could skip the safety check (see 18).
~~26. Add the real line's skipped stations to the TPJ-KKDI world as non-stopping signalled points, for realistic headway. Low priority.~~ (not needed: the real single line, with every station, is its own world, worlds.BuildTpjKkdiSingleLineWorld)
34. Halts are not block stations: a train at NMN or KTYR should not split the block section around it (absolute block allows one train between PDKT and TYM). Today every platform end acts as a signal.
~~27. Each event hop costs des.MinDeltaTime (0.01 min), so a signal handoff takes 0.05 min. Let same-instant hops share a timestamp?~~
~~28. A train may take refuge on the main line or a through track when it would otherwise block the platforms (e.g. goods trains, trains that run through the loop line). Precedence never holds a train on a through track, nor on a main line beyond main_line_max_stay_min, yet.~~ (with `through_track_max_stay_min`, a train that does not call takes its own through track first and may be held there; see docs/trainapp/through_refuge/plan.md)
29. The safety check judges trains where their granted route ends, and lets one move on a stop at a time, only with precedence on (sim/safety.go). Both are sound and less cautious; turning them on always would change today's logs, so it was left for a separate change.
30. Precedence projections assume a train runs free once it can set off. Let them account for the trains ahead of it (e.g. a slower one on the same line), so holds are not longer than needed.
~~31. Load trains from JSON instead of building them in main.go. The timetable output (`-timetable`) has the same shape, so a generated timetable could go straight back in as input.~~ (schedule files, `-schedule` and ops.LoadTrains; a scenario's `timetable` runs a generated timetable again via TimedTrains)
32. Timetable generation is order-dependent: trains get their paths by priority, then first come. Search for a better one (e.g. try other orders, or hold trains for crossings at chosen loops) instead of taking the first that works.
33. The time-distance graph needs a single line. Draw branched worlds as one graph per route (e.g. WJN-EJN and WJN-NJN).
35. Precedence projections of a train refused as unsafe: `blockedUntil` takes the latest of the tracks it waits on, though it is retried on the first; and a projection built while another is being built is cached in its weaker form. Both make predictions (e.g. "this train will stand here") flicker between evaluations. Fixing them should make main-line standing rarer still.
36. The stand and reception predictions cost time: a single-line run with 18 trains takes about 2.8 times as long as before them. Cache them across grants, or compute them only for the stations a request concerns (see 18). Most of the cost was path enumeration, now pruned and cached per world: sl-6 takes 0.9 s, was 4.1 s, with the same logs (2026-12-15, docs/trainapp/perf_cache/plan.md). Caching the predictions themselves is Phase 2 there, open.
