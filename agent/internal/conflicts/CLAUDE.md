# internal/conflicts

Graph/source conflict detection (#44, slice 1). The package comment in
`conflicts.go` has the model: triggers, snapshots, reliability, outcomes.
What this package may import is held by `source_test.go`;
`internal/httpapi/conflicts.go` serves it and gates the apply with `Precheck`.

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
- `Check` and `Precheck` open the pipeline through the catalog before they
  look at what is tracked, so a pipeline nothing has been derived for is
  still validated (`notAuthorized`, `rootUnavailable`, `notFound`,
  `unavailable` as every other pipeline route answers them) and only then
  answers an empty report.
  The cost is one read of `pipeline.yaml` per call, and the apply gate calls
  `Precheck` on every apply
  (`TestCheckValidatesTheLocationEvenWhenNothingIsTracked`). `Check` stops
  at the first tracked file it cannot read and answers that error alone.
  `Precheck` visits every tracked file and answers its report beside the
  first error in path order; the apply gate answers the error, the save gate
  reads the report. A tracked file that cannot be read or mapped has its
  `Unparseable` cleared and the rest of its snapshot kept
  (`TestConflictsAnUnreadableTrackedFileDoesNotOpenTheSaveGate`)
- a path catalog reserves is refused by ReadSource: after #28 also
  kpv-messages.json. `Derive` refuses only `catalog.IsPipelineFile` itself;
  any other reserved path answers the catalog's `KindReserved` from the read
- a read failure other than a gone tracked file (`tooLarge`, `notText`,
  `link`, `io`) is not a finding: `Derive` and `Check` answer its kind, and
  the apply gate refuses the apply with it
  (`TestConflictsASourceOverTheSizeCapIsRefusedAndSoIsTheApply`)
- equal block ids do not prove that nothing moved: deleting one stage and
  adding another of the same type leaves the same ids. `movedIDs` treats a
  changed stage that now reads what another changed stage last read as moved,
  and the file fails closed. A delete and an add that share no version with
  the old stages look like edits in place and still auto-update
- an unmatched stage stays a conflict until it is resolved or its two sides
  read the same again (`stage.unmatched`). The mark is set when the stage is
  gone from the source, when only the source has it, or when the file shifted
  while its sides differed. The next trigger compares against the source this
  one stored, so it no longer sees the shift; the mark is what keeps the stage
  from auto-updating there (`TestConflictsAnUnmatchedStageStaysAConflictAtEveryTrigger`)
- an update is taken only by a trigger whose report names it. The compare
  marks the stage `pending` and does not advance the graph; `Derive` and
  `Check` take every pending stage of the pipeline once all files were
  visited without an error, and the report they answer carries the graph
  version from before. `Precheck` (the apply gate) takes none, so the next
  query reports the update once
  (`TestConflictsAnUpdateSeenByTheApplyIsReportedAtTheNextQuery`), and a check
  stopped by an error takes none either
  (`TestConflictsACheckStoppedByAnErrorLosesNoUpdate`). After a `Precheck` a
  stage's graph and last read source can differ, so `movedIDs` compares
  against both (`TestConflictsASwapBackAfterThePrecheckIsAConflict`)
- a stage that would auto-update in a file with a staged change (#43) is a
  `stagedChange` conflict, and the graph does not advance: the staged change
  and the source's are two edits to one file. `Derive` and `Check` take
  `staged func(path string) bool` (nil, nothing staged), which
  `internal/httpapi` builds from the working copy's review, so this package
  still does not import `internal/workcopy`. It is worked out afresh at every
  trigger, so after a discard the next query auto-updates. After a
  resolution the apply meets #43's own `drift` check instead
  (`TestConflictsAReadableConcurrentEditIsAConflictAndAppliesNothing`)
- after a keepGraph on a stage the source no longer has, the graph keeps an id
  the source lacks, so every later edit in that file is a conflict and none
  auto-updates, until the stage comes back or the agent restarts
- `unreliableGraph` is not reachable through the routes: a block id starts
  with the block's type, so a stage that turns from opaque to typed changes
  its id and is `unmatched`. A stage only the source has is `unmatched` before
  its reliability is looked at, because it has no graph side to judge
- the Go parser's messages carry no identifier or literal from the file
  (`internal/goparser`, `withoutSource`), and a scanner error can still name
  the one character it stopped at. Python's and Node's own messages are
  passed on as they are: they name tokens, and can name an identifier
- locations and paths are compared as exact strings (`key`, the snapshot
  map), so two spellings of one file on a case-insensitive disk are two
  entries, each with its own snapshot
- restore (`POST /api/workcopies/restore`) is not gated: it writes a
  snapshot back over the project files, and #43's own drift check is what
  protects an external edit made since
- `Forget` has no production caller, so closing a pipeline does not drop its
  snapshots; an agent restart does
- a pipeline save (`PUT /api/pipelines`) runs `Precheck` first and is
  refused with the report (`conflict` 409, nothing written) while a tracked
  file is `File.Unparseable`: the parser read it and refused it, so the graph
  is its last good state. A parser that could not run leaves `Unparseable`
  false and never blocks a save; a conflict, a missing file or a warning does
  not either. `Precheck` answers its report beside the first file it could
  not read, so the save is refused when any file it read does not parse,
  error or not; a file it cannot read blocks nothing by itself, and a
  `Precheck` error with no report (a pipeline that does not open, no parser)
  lets `Save` answer. The source write (`PUT /api/pipelines/source`) is not
  gated: it is how the file is repaired. `Unparseable` is not in the schema
  (`TestConflictsAFileThatDoesNotParseBlocksTheSaveAndNotTheRepair`,
  `TestConflictsAnUnreadableTrackedFileDoesNotOpenTheSaveGate`)
- the store's one mutex is held across the parser run in `visit`.
  The parser bound is `parser.DefaultTimeout` (10 s) per file unless the
  wiring sets `Options.Timeout`, and a timed-out parse is answered at the
  deadline while its goroutine may keep running. So one slow file can hold
  every other pipeline's trigger, query, resolve, apply and save for up to
  10 s per tracked file in a `Check` or `Precheck`. The in-process Go parser runs under the same
  harness and deadline (`parser.InProcess`) as the Python and TypeScript
  sidecars

An imported file (#97, `staged.go`)

- an importable directory holds no `pipeline.yaml`, so its files are derived
  with `DeriveImported`, told the language by `internal/importedit`; `Check`,
  `Precheck` and `Resolve` find the kind of the location themselves. A
  location is either kind, and deriving it as the other drops what was
  derived before. `DeriveImported` takes no update, as `Precheck` takes none:
  its caller does not show its report. The query route's `path` form runs
  `Derive`, which opens a pipeline, so for an import it answers `notFound`;
  the recheck without a path serves an import
- the rule behind the rest: the graph side of an imported file is what its
  staged text maps to, or the source when nothing is staged. A file's
  `edit` holds the SHA-256 of the project text the staged text was derived
  from (`base`), the staged text's own (`sha`), its stages, the inserted
  destinations' versions and whether what was edited is `known`. Each stage
  keeps its source version from when the edit was made (`base`), and a
  deleted stage is marked `deleted` with no graph side. Inserted stages stay
  out of the stage list, so `sameIDs` and `movedIDs` still compare source
  with source
- `Staged` records a staged text and reads nothing. The block id is the
  graph's, found among the stages that are not deleted and then the inserted
  ones. The first edit needs an established, parsed file whose hash is the
  text's base; a later one needs the previous staged text and the same base.
  When that does not hold, or the kind is `""` (after a restart only the
  staged text is left), the graph sides are kept and the edit is not
  `known`. A text equal to its base puts the graph back
- the compare, before anything else, for a file with an `edit`: the staged
  text on disk is the apply (the staged stages become the file's, no
  finding); the base on disk with the file staged is nothing changed outside
  (no finding, the user's own edit is never one); the file no longer staged is
  a discard (graph sides back to their `base`, then compared as usual);
  anything else with the file staged is a change outside, where a stage whose
  source still reads as its `base` is no finding and a deleted stage whose
  source changed is a `stagedChange` conflict with no graph side. `Applied`,
  which the apply route calls with the written paths, does what the first row
  does without a trigger
- a resolve in an imported file plans the edits that make its graph side true
  of the source and hands them to a `Writer`, once, with a plan for every file
  touched: an edit with the whole graph version for each typed stage whose
  sides differ and which is no longer in conflict, then an insert per inserted
  destination (its topic only), then the deletes, last in the file first.
  `Final` is set when no conflict is left in the file, and only a final plan's
  text is staged. A writer's error records nothing, so the same resolve can be
  sent again. The writer runs under the store's mutex, as the parser runs do
- keepGraph in an imported file needs a typed version on both sides, or a
  deleted stage whose source is typed; otherwise it is `invalid`: an opaque
  block is never rewritten and a stage gone from the source is not put back
  on a guess. It is settled once the file's text is final. keepSource takes
  the source and drops a stage gone from it. A nil writer is `unavailable`,
  and an edit that is not `known` is `invalid`: discarding the staged change
  is the way out
- `Refresh` plans the edits again, with no resolution, for a file with a
  known edit, no conflict and a source that is no longer the edit's base, so
  an outside change that touched no stage does not leave a staged text that
  can only be discarded. `internal/importedit` calls it when it draws a graph

What each refusal answers

| Case                                                 | Query, resolve                             | Apply gate                     | Pipeline save                                     |
| ---------------------------------------------------- | ------------------------------------------ | ------------------------------ | ------------------------------------------------- |
| a location the catalog refuses                       | the location's kind                        | the same kind, in #43's shape  | the save's own answer                             |
| a pipeline that does not open                        | `unreadable` 422                           | `unreadable` 422               | the save's own answer                             |
| no parser for the language                           | `unavailable` 503                          | `unavailable` 503              | saved                                             |
| a tracked file over the cap, not text, a link        | that kind (query); a resolve reads no file | that kind                      | saved, unless another tracked file does not parse |
| a file the parser read and refused                   | in the report, `blocked` true              | `conflict` 409 with the report | `conflict` 409 with the report                    |
| a parser that could not run (no python3, a timeout)  | in the report, `blocked` true              | `conflict` 409 with the report | saved                                             |
| an unresolved conflict, a lost file                  | in the report, `blocked` true              | `conflict` 409 with the report | saved                                             |
| a resolve of no standing conflict                    | `notFound` 404                             |                                |                                                   |
| a malformed resolve, or keepGraph with no graph side | `invalid` 400                              |                                |                                                   |
| an import: keepGraph whose version cannot be written | `invalid` 400, nothing staged              |                                |                                                   |
| an import: a staged edit not known after a restart   | `invalid` 400 on a resolve                 | `conflict` 409 with the report |                                                   |
| an import: the file changed since the check          | `changed` 409 on a resolve, nothing staged |                                |                                                   |
| an import: no edit service wired                     | `unavailable` 503 on a resolve             |                                |                                                   |

Which test holds which criterion of #44 (all in `internal/httpapi/conflicts_test.go`)

| Criterion                                 | Tests                                                                                                                                                                                                                          |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| the snapshot is tracked                   | `TestAFirstDerivationEstablishesTheSnapshotAndFindsNothing`, `TestConflictsTheSnapshotIsSessionStateRebuiltFromDisk`                                                                                                           |
| affected files are reparsed               | `TestConflictsTheCheckReparsesEveryTrackedFile`                                                                                                                                                                                |
| divergence is detected                    | `TestAReliableExternalEditIsAutoUpdatedAndIsNotAConflict`, `TestConflictsAnUpdateSeenByTheApplyIsReportedAtTheNextQuery`, `TestConflictsACheckStoppedByAnErrorLosesNoUpdate`                                                   |
| both versions are reported                | `TestAStageThatBecomesOpaqueIsAConflictWithBothVersions`                                                                                                                                                                       |
| auto-update only where reliable           | `TestConflictsAMovedStageIsNeverAutoUpdated`, `TestConflictsAnUnmatchedStageStaysAConflictAtEveryTrigger`, `TestConflictsASwapBackAfterThePrecheckIsAConflict`, `TestConflictsAnOpaqueStageThatBecomesTypedIsNeverAutoUpdated` |
| concurrent edits conflict                 | `TestTheConcurrentWriterRaceConflictsAndAppliesNothing`, `TestConflictsAReadableConcurrentEditIsAConflictAndAppliesNothing`, `TestConflictsConcurrentTriggersAreSerialized`                                                    |
| an opaque neighbour warns                 | `TestAnEditNextToAnOpaqueBlockWarnsAndLeavesItsBytesAlone`                                                                                                                                                                     |
| a parse failure keeps the last good graph | `TestAParseFailureKeepsTheLastGoodGraphAndRecovers`, `TestConflictsAFileThatDoesNotParseBlocksTheSaveAndNotTheRepair`, `TestConflictsAnUnreadableTrackedFileDoesNotOpenTheSaveGate`                                            |
| an unresolved conflict blocks the apply   | `TestAResolvedConflictLetsTheApplyThrough`, `TestConflictsFileLevelDriftStaysItsOwnKindAfterResolution`                                                                                                                        |
| opaque text is never rewritten            | `TestConflictsNothingOnTheResolvePathWritesToTheProject`, `TestConflictsReportsAndLogsCarryNoFileBytes`                                                                                                                        |
