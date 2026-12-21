# internal/conflicts

Graph/source conflict detection (#44, slice 1). The package comment in
`conflicts.go` has the model: triggers, snapshots, reliability, outcomes.
What this package may import is held by `source_test.go`;
`internal/httpapi/conflicts.go` serves it and gates the apply with `Check`.

- a file is established, not compared, until it has held a good parse once
  (`snapshot.established`): its first clean derivation or, when that did not
  parse or the file was gone, its first clean reparse. A parse failure or a
  missing file never sets it and nothing resets it, so a file that parsed
  once keeps its last good stages through both
- a resolve applies to the state the last trigger left: a resolution names
  a path, a block id and a choice and carries no hash
  (`schema/conflicts.schema.json`, `conflictResolution`), so keepSource takes
  the source version the last trigger read and keepGraph settles against it,
  even if the file changed since without a trigger. The next trigger
  re-reports what changed as a fresh finding, so nothing is settled unseen
  (`TestConflictsAResolveActsOnTheSourceTheLastTriggerRead`). Not changed in
  slice 1; a hash on the resolution would make a stale resolve refusable
- keepGraph on a stage only the source has (an added stage) is `invalid`: the
  graph holds no version to keep, and settling it would silence the finding
  while the graph never gains the block
- a resolution naming a path or block id the standing report holds no
  conflict for is `notFound` (404, "there is no such pipeline, source file or
  conflict"): there is no such conflict to resolve in this pipeline, and the
  whole request is refused with nothing resolved. The request shape (no
  resolutions, an unknown choice, a stage named twice) is checked for every
  resolution first and stays `invalid`, as does keepGraph needing a graph
  version (`TestAResolveNamingNoStandingConflictIsNotFound`)
- `Check` opens the pipeline through the catalog before it looks at what is
  tracked, so a pipeline nothing has been derived for is still validated
  (`notAuthorized`, `rootUnavailable`, `notFound`, `unavailable` as every
  other pipeline route answers them) and only then answers an empty report.
  The cost is one read of `pipeline.yaml` per call, and the apply gate calls
  `Check` on every apply
  (`TestCheckValidatesTheLocationEvenWhenNothingIsTracked`)
- a path catalog reserves is refused by ReadSource: after #28 also
  kpv-messages.json. `Derive` refuses only `catalog.IsPipelineFile` itself;
  any other reserved path answers the catalog's `KindReserved` from the read
- a read failure other than a gone tracked file (`tooLarge`, `notText`,
  `link`, `io`) is not a finding: `Derive` and `Check` answer its kind, and
  the apply gate refuses the apply with it
  (`TestConflictsASourceOverTheSizeCapIsRefusedAndSoIsTheApply`)
- for C6: the store's one mutex is held across the parser run in `visit`.
  The parser bound is `parser.DefaultTimeout` (10 s) per file unless the
  wiring sets `Options.Timeout`, and a timed-out parse is answered at the
  deadline while its goroutine may keep running. So one slow file can hold
  every other pipeline's trigger, query and resolve for up to 10 s per
  tracked file in a `Check`. The in-process Go parser runs under the same
  harness and deadline (`parser.InProcess`) as the Python and TypeScript
  sidecars
