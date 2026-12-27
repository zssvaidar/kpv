# @kpv/web

Vite + React in strict TypeScript: the shell, the pipeline list, the import
flow, the graph editor, the full-file code view, the side panel, the directory
picker, the Kafka connection screen,
and the one client for the agent. Tests run in Node through the root
`vitest.config.ts`: components are rendered to a string and code is handed
its window, fetch and timers, so there is no DOM; only `dev/graph.test.ts`
opens the page in a real browser (Development). There are two `tsc` projects: `src/` (`tsconfig.json`) and `dev/`
plus `vite.config.ts` (`tsconfig.node.json`).

Rules a change can break

- `src/api/client.ts` is the only place the page reaches the agent. ESLint
  (`eslint.config.mjs`) refuses `fetch`, `WebSocket`, `XMLHttpRequest` and
  `EventSource` anywhere else in `src/`. The token is handed to
  `createAgentClient` once and sent as `Authorization: Bearer` on every
  request; no method takes headers or a URL. Answers are parsed with the
  generated Zod schemas from `@kpv/schema`, never hand-written types
- the agent answers every failed check with one uniform `404`
  (`agent/internal/httpapi/CLAUDE.md`), so the client reads a `404` that is not
  the endpoint's typed error as a rejection, shown as an authentication
  problem, and no response at all as an absent agent. A route the agent does
  not serve also reads as a rejection
- the token is held in memory only: `src/session/token.ts` removes it from the
  address bar and history with `history.replaceState` before anything renders,
  and ESLint refuses every storage API and `document.cookie` in `src/`. A
  reload therefore shows the authentication state; reopen the URL `pnpm dev`
  printed
- the page sends no `Referer`: a `<meta>` in `index.html`, and in development
  a `Referrer-Policy` header in `vite.config.ts`, because Vite's client script
  loads ahead of the `<meta>`
- whether a pipeline is valid is decided in one place: `schemaIssues` in
  `src/graph/edit.ts`, the generated Zod plus the schema's annotation rules.
  Every change to the pipeline is a pure transform in that file that returns
  an `EditResult` through `commit` and never changes the pipeline it was
  given. The panel forms (`src/panel/*-form.ts`) check as you type with the
  same `schemaIssues` and save through `updateKafkaBlock` and `updateStep`
  there (`edit.test.ts`, `kafka-form.test.ts`, `step-form.test.ts`)
- every processing step type has a side-panel form (`panel/step-form.ts`,
  `panel/StepBlockForm.tsx`, #13 and #88): a filter, transform or validate
  step's configuration, a custom-code step's `entrypoint` and `timeoutMs`,
  and on all four the `customCode` reference the step may name. A field left
  blank is left out of the step and nothing is called a default the schema
  does not give (the timeout has none); both reference fields blank leave the
  whole `customCode` key out, and a `symbol` with no `path` goes in without
  one, so the schema refuses it on the path field. The timeout is text like
  every other field: a number the schema refuses is that field's error, never
  corrected here. The one check that is not `schemaIssues` is the path the
  agent will not read (`sourcePathRefusal` in `blocks/source-buffer.ts`, the
  rules in `agent/internal/catalog/source.go`: `sourceSegments`, then
  `isReserved`, then `isGenerated` on a write): the schema's pattern allows a
  `..`, `.` or dot-led segment, a trailing `/` and a top-level
  `pipeline.yaml`, so the form shows #87's own refusal sentence for the kind
  (`invalid` or `reserved`) on the path field and `saveStepDraft` refuses it.
  The form's check is a read check, so a `generated/` reference stays allowed
  (readable read-only); `agentWritesPath` is the write verdict. Both verdicts
  and the schema verdict are held to the one corpus in
  `schema/fixtures/source-paths.json`, read by `source-buffer.test.ts` and by
  the catalog's corpus test in Go. The file itself is read and edited on the
  node (#14), not here. A filter, transform or validate step that names a
  code reference says so in its summary, last and in the custom-code step's
  words (`panel/step-summary.ts`, #132); naming neither path nor symbol adds
  no sentence
- the pipeline list (`src/pipelines/`, #48) is the graph area's entry screen.
  It opens an entry by the root and directory the agent listed, never a path
  it builds, and draws the answer only after `schemaIssues` accepts it: a
  document that fails is shown unreadable with its problems, never drawn, and
  there is no form-level fallback. The create form checks every field with
  `schemaIssues` too (`create-form.ts`) and preselects nothing the schema
  gives no default. Words for every kind are in `pipelines/words.ts`; an
  unavailable root uses the picker's `unavailableWords`
- an opened pipeline whose answer's `envTracking` is `tracked` shows a
  warning above the graph (`pipelines/EnvTrackingNotice.tsx`, words in
  `pipelines/words.ts`): git tracks `.env`, `.gitignore` does not stop a
  deploy's credentials there being committed, and the person can run
  `git rm --cached .env` themselves. `cannotTell` is one sentence with the
  reason in words; `notTracked` and `noRepository` show nothing (#73)
- the Kafka connection screen (`src/connections/`, #24; not `src/connection/`,
  which is the agent connection's state) is its own screen in the graph area,
  reached from the status bar, never the side panel. Its form checks with
  `connectionIssues` and asks `protocolAllowsSasl`/`protocolAllowsTls` from
  `@kpv/schema` which fields to show (`form.ts`), restating no rule. The
  password and client key are never prefilled, show only set or not set, use
  `autocomplete="new-password"`, and are cleared from the form the moment a
  save is sent (`controller.ts`); a kept one is left out of the update, a
  removed one listed in `remove`. A referenced delete or rename shows the
  agent's report and sends `confirm` only when the person asks.
  `client.ts`'s `listConnectionNames` is what #12's select is filled from.
  Each row can check its connection as it is stored (#25,
  `client.ts`'s `probeConnection`), about a topic when one is typed;
  `checkBlocker` says why it cannot, for the button and the action both.
  State by connection name is a `ReadonlyMap`, never an object: a connection
  may be named `constructor`. An answer that is out of date is never shown:
  each check has a token never used again, and its answer is applied only
  while the check stored for that name still has it. A check, running or
  finished, is dropped when an edit of its connection is sent (old and new
  name; sent, not answered, since the agent may apply an edit whose answer is
  lost and a changed password does not show in the list), when a delete of it
  is sent, when a list arrives without it or with a different summary of it,
  and when the agent goes away. Success is said only when `checkOutcome`
  (`check-words.ts`) answers `ok`, never by default, and the agent's sentence
  about a failure is shown as it is. `networkExplanation` (#45) adds below it
  what the check's own facts say: the advertised addresses a container could
  not reach (and that localhost inside a container is the container), or
  whether this computer reaches a bootstrap address. It claims no Kafka broker
  from `reachableFromHost`, which proves only that something accepts
  connections there
- the Kafka form names a connection only by a `<select>` of the names
  `panel/connection-names.ts` read last, re-read whenever a Kafka form or the
  sampled messages section is shown and after the connection screen's list
  changes; never free text. A
  name the block holds that the list lacks is offered as it is, marked
  dangling (or unchecked before any read), and kept on save: a reference
  matches exactly, letter case included (`connectionChoices` in
  `kafka-form.ts`). No connection leaves the key out
- `client.ts`'s `readSource` and `writeSource` (#87) read and write a
  pipeline's source file by the listed root and directory and a path inside
  the pipeline directory, for #14's editor. `SourceWrite` holds by its type
  that a write has exactly one of `expectedSha256` (the hash the read
  answered) and `expectedAbsent`; a `changed` error carries the current hash.
  `listSourceFiles` (#91) lists one directory inside the pipeline directory
  the same way (`path` absent for the pipeline directory itself), parsed
  with the generated Zod, each `SourceFilesError` kind typed; #15's tree
  opens only paths a listing currently holds, or a step's `customCode.path`
- a custom-code node shows its step's `customCode.path` in a CodeMirror 6
  editor (#14; only a `customCode` step, highlighting by the pipeline's
  `language`). The node is controlled (`blocks/BlockNode.tsx`,
  `blocks/CodeEditor.tsx`): the shell owns one buffer per path
  (`shell/sources.ts`), reads each path once when an opened pipeline is drawn
  and again only on Reload, and writes only on Save with the hash read. The
  model is pure and tested without a DOM (`blocks/source-buffer.ts`): unsaved
  is judged by what a save would write (a lone surrogate counts as U+FFFD, as
  the agent's decoder writes it), and `textToWrite` keeps each unchanged
  line's own ending, so CRLF and a missing final newline survive. The editor
  hangs below the card, outside the node box `geometry.ts` gives; expanded it
  is 720px wide and its editor 480px tall, over the canvas. Its host carries
  `nodrag nopan nowheel nokey` and stops its keydowns, so nothing typed in it
  reaches the graph. Arrow up/down and Page Up/Down are `lineMotion`, not
  CodeMirror's: zoomed out a line is under 2 screen pixels and CodeMirror
  6.43's `moveVertically` loops forever (`textHeight >> 1` is 0). Deleting the
  last step naming unsaved code, going back to the list and Reload ask first
  (`confirm`); an opened pipeline stays drawn while disconnected, Save
  disabled with the connection state as the reason
- an opened pipeline has a full-file code view (`src/code/`, #15): the
  graph area's Graph/Code switch (`shell/App.tsx`), offered only for a
  pipeline opened from disk — a fixture offers neither it nor any request,
  and the custom-code node's "Open in code view" control
  (`blocks/BlockNode.tsx`, only when the shell offers the view) opens its
  step's path there, in its tab or the one already open. The tree
  (`code/controller.ts`, `code/model.ts`, `code/words.ts`) lists the pipeline
  directory and each expanded directory once through `listSourceFiles`, and
  again only on Refresh or when a save creates a file in a listed directory;
  it shows nothing above the pipeline directory, offers no typed path, and
  leaves out any name that is not one safe segment (a `../x`-shaped or
  dot-led name a listing somehow held never becomes a request), as does a
  file a later listing no longer holds. Each entry shows its name and kind;
  a link or `other` cannot be opened or expanded; dot-led entries are absent
  with their count said (`hiddenCount`), a truncated directory says so, and a
  failed one shows its kind's sentence with the rest usable. `generated`
  marking and `pipeline.yaml`'s reserved mark are the agent's answer, never
  the page's reading of a path; `pipeline.yaml` says it is edited through
  the graph and opens no tab. Tabs read through #14's one shared buffer per
  path (`shell/sources.ts`), so a tab and the node naming its path show the
  same typed text and unsaved state, a tab already open reads nothing, a
  missing step file opens empty marked as not existing (its save creates it
  with `expectedAbsent`), and a generated file is read-only with no Save.
  Save is explicit per tab — a control and the platform shortcut Monaco
  binds, which never reaches the browser's save dialog — enabled only when
  unsaved, with no save-all; closing a dirty tab asks first and discards by
  reloading the shared buffer, and going back to the list or opening another
  pipeline asks once for every unsaved buffer as before (`discardQuestion`,
  `leaveQuestion`). A tab's id, its panel's `aria-labelledby` and its
  save-reason id encode the path character by character — every
  non-alphanumeric character as its hex code point between hyphens — so
  distinct paths such as `src/a.py` and `src-a.py` never share an id, and
  the encoding is the same on every render. Monaco (`monaco-editor` 0.58.0 exact, `code/monaco.ts`,
  `code/MonacoEditor.tsx`) is imported dynamically in an effect, so a string
  render still works without a DOM and the graph's first load carries none
  of it: at the sizes measured for this change the main chunk went from
  1,223.42 kB (gzip 386.83 kB) to 1,240.09 kB (gzip 391.79 kB) — the view's
  own glue only — and Monaco's chunks are `vs` 1,316.12 kB (gzip 332.29 kB),
  `editor.api` 2,824.11 kB (gzip 728.38 kB) and the 1.09 kB loader, loaded
  when a tab first mounts, with its editor, JSON and TypeScript workers
  bundled by Vite (aliased in `vite.config.ts`, because the package's
  exports map cannot resolve their `?worker` imports) and nothing from a
  CDN; its language chunks load per model. Highlighting is by extension
  (`.py`, `.ts`/`.tsx`, `.go`, `.json`, `.yaml`/`.yml`, `.md`, else plain),
  its built-in TypeScript, JavaScript and JSON diagnostics are off, and its
  theme follows the page's light/dark scheme (`vs`/`vs-dark`). The tree,
  tabs, guard, refusals and asks are a pure model and controller tested
  without a DOM (`code/model.test.ts`, `code/controller.test.ts`,
  `code/CodeView.test.tsx`) driving the real client; Monaco itself is
  checked by hand in headless Chrome (see Development)
- an opened pipeline's edits are written back to its `pipeline.yaml` by Save
  (#78): `pipelines/SaveControls.tsx` above the graph, the request in
  `pipelines/controller.ts` through `client.ts`'s `savePipeline`
  (`PUT /api/pipelines`), words in `pipelines/words.ts` (`saveWords`). The
  save sends the pipeline the graph has now and the hash the open, or the last
  save, answered, so a `pipeline.yaml` changed on disk since it was opened is
  never written over: a `changed` answer is its own sentence, nothing was
  written and the edits stay. A save the conflict gate refuses while a tracked
  source file does not parse (#44) is `saveFailure` `conflict`: its own
  sentence, the edits kept unsaved, and its report in the conflict panel.
  Whether there is anything to save is a comparison of what a save would
  write with what was last written
  (`unsavedEdits`, `samePipeline` in `graph/edit.ts`), so an edit put back as
  it was counts as nothing to save; the baseline is the pipeline that was
  sent, not the one on screen when the answer arrives. Going back to the list
  with unsaved edits, unsaved code, an unsaved message set (#28), or any of
  them together asks one question first
  (`leaveQuestion` in `shell/App.tsx`, `confirm`); the control stays while
  disconnected, disabled with the connection state as the reason, as the code
  editor's Save is. There is no `beforeunload` guard, as there is none for
  unsaved code
- the staged-changes review (`src/review/`, #43): only edits the tool makes
  are staged (in the agent; the page never stages), the person's own Save
  stays a direct write. An opened pipeline shows the review's summary and its
  control whenever `reviewEntry` (`controls.ts`) says there is something to
  show: staged files ("N files staged", "Review staged changes"), snapshots
  ("N snapshots", "Show snapshots", so a snapshot stays reachable after an
  apply left nothing staged), or a working copy that could not be read (the
  sentence itself, "Open the review"); with none of them, neither
  (`App.tsx`), and a custom-code node or
  a staged `pipeline.yaml` says `codeWords.staged` ("This file has staged
  changes waiting for review") with the same control; the editor keeps
  showing the disk. `review/controller.ts` owns every request (through
  `client.ts`'s `reviewWorkcopy`, `applyWorkcopy`, `restoreSnapshot`,
  `discardWorkcopy`, `removeSnapshot`, `listWorkcopies`), sends apply only
  when the person activates it with the revision drawn, and reads the review
  again after every action (a `changed` answer means it was out of date).
  An apply the conflict gate refuses (#44) says nothing was applied and the
  conflicts are under Conflicts, and its report opens the conflict panel.
  After a discard it calls its optional `onDiscarded`. A drawn import (#97)
  shows the same summary (`StagedSummary.tsx`) and panel, from a review
  controller its editing object owns.
  The diff model (`diff.ts`: lines with their own ending, so a CRLF or
  final-newline change shows changed lines named CRLF, LF or no final
  newline), the enabled controls (`controls.ts`; disabled while disconnected
  with the connection state as the reason) and the panel rendered to a
  string are tested without a DOM (`review.test.tsx`). After an apply or
  restore the shell re-reads every buffer it holds for a written path, asking
  first where one holds typed code. Discard and removing a snapshot ask
  first. How QA stages changes for a check by hand is in
  `agent/internal/workcopy/CLAUDE.md`
- the conflict page (`src/conflicts/`, #44): an opened pipeline shows a
  `conflicts-summary` (`ConflictsSummary.tsx`) beside the generated summary,
  and its panel before the review in both shell branches, and a drawn import
  (#97) shows the same summary and panel above its graph, whenever
  `conflictsEntry` (`controls.ts`)
  says there is something to show: a file with a finding or not parsed, a
  report that blocks the apply (the number of conflicts and that staged
  changes are not applied until they are resolved), or a last read that failed
  with a kind worth a sentence. `unavailable` (no parser for the pipeline's
  language) and `notFound` are quiet, because every such pipeline would
  otherwise carry one. A fixture pipeline has neither. The page never starts
  tracking a file: `client.ts`'s `queryConflicts` sends no `path`, so a read
  only rechecks what the agent already tracks, and an ordinary pipeline's
  report has no files. Tracking a pipeline's custom code from here would make
  every edit of it count as a conflict; what starts tracking is the tool's own
  write-back (#97).
  `conflicts/controller.ts` owns every request (`queryConflicts`,
  `resolveConflicts`), one controller per opened entry, and for an import one
  the import's editing object owns. It reads the report on becoming online,
  on show, on Check again, after a refused or unanswered resolve, and after
  an apply or restore wrote files, and sends nothing while offline or while a
  resolve runs. After a resolve that answered, or got no usable answer, it
  calls its optional `onResolved`, which an opened pipeline does not pass. A
  refused apply, save or import edit carries the report it was refused on,
  and the shell (or the import's editing object) hands it to `refusedBy`,
  which opens the panel on that report and sends nothing; the same report
  object is one refusal. A refused edit (`refused: 'edit'`) says nothing was
  staged and the conflicts have to be resolved first. A resolve sends one
  stage, the one chosen in the panel. Keep the source asks first (`confirm`,
  naming the stage and the file), because it drops the version the tool
  held; Keep the graph does not ask, and is not offered for a stage the tool
  holds no version of (`offeredChoices`), which the agent would refuse. After
  Keep the source on a file with a staged change the panel says to discard
  that change before the apply; an import passes no `stagedPaths`, because a
  resolve in an import stages a new text itself, and no `onOpenFile`, so its
  paths are plain text. Both versions are shown setting by setting, and an
  unreadable version by its reason, never its hash: a version of an
  `unreliable` finding that has a `sha256` key is always shown by its reason,
  whatever the key's type and whatever other keys it has, and the reason is
  used only when it is text (`opaqueVersion`). Words are exhaustive records
  over the conflict enums (`words.ts`), and no sentence may say the drawn
  graph or `pipeline.yaml` changed: "the graph" in a report is the version
  the agent holds for this session, and a resolve writes no project file.
  The controller, the controls and the panel rendered to a string are tested
  without a DOM (`conflicts.test.tsx`)
- the generated-files view (`src/generated/`, #70): an opened pipeline shows
  a `generated-summary` beside the staged summary whenever `generatedEntry`
  (`choices.ts`) says there is something to show \u2014 preview conflicts, or a
  last read that failed with a typed `GeneratedError` (so `unavailable` or
  `unreadable` explain themselves); hidden before a read answers, when
  clean, and for fixture pipelines. Its panel renders above the graph in
  both shell branches, disabled while disconnected with the connection
  state as the reason. `generated/controller.ts` owns every request
  (through `client.ts`'s `previewGenerated` and `resolveGenerated`),
  `choices.ts` derives the offered action server-shape-only (discard only
  modified/unowned with hash and both texts, delete only orphaned with a
  hash; nothing for not-regular/blocked/failed, and keep is omission),
  holds `pipelineSha256` from the preview the choices came from, and drops
  selections a re-preview drops. Discard candidates show the review's
  `diffLines` (imported unchanged) labelled on-disk/yours vs
  generated/replacing; orphans show their on-disk lines; not-regular files
  are manual-only with Re-preview. A destructive submit asks one confirm
  question naming paths/actions first; a 200 report renders per-file
  outcomes, `manifestWritten` and the problem sentence, then the preview
  reloads and choices reset; `changed`/`invalid` reload at once. Words are
  exhaustive records over the generated enums (`words.ts`)
- the deploy view (`src/deploy/`, #32, slice 2): an opened pipeline
  shows a `deploy-summary` beside the staged and generated summaries —
  the Deploy button, or while running the step name with "… running" and
  a "Show progress" button, and while the panel is closed a "Logs and
  controls" button that opens it — and a `DeployPanel` above the graph in
  both shell branches, like `reviewPanel`/`generatedPanel`. A fixture
  pipeline has no deploy entry. `deploy/controller.ts` mirrors the
  generated controller (per opened entry, `setOnline`, a
  request-sequence guard): it takes one hold on the monitor's `watch` on
  becoming online, kept through a disconnect (the monitor subscribes
  again on reconnect) and released on dispose, fetches the status query
  (`client.ts`'s `deployStatus`) to reconcile because the channel has no
  replay, starts deploys only when online and idle, and applies `deploy`
  events (`deploy/channel.ts` narrows the open payload and refuses
  malformed ones whole) dropping `seq` at or below the last applied for
  its deploy, gaps tolerated. The step rows follow the operation (#33):
  a report's rows are its own steps in their order, and since no event or
  status names the operation, a live run is told apart by its down step —
  a down before any other step is a stop's one row, a down after others
  goes before up as a recreate's, and a plain deploy never shows one. A
  running status at down is shown as a stop until another step's event
  shows that it was a recreate. Stop and Recreate are only in the panel
  and go through the same guarded function as Deploy (`operate`).
  `deploy/restart.ts` decides from the runtime status when each is
  enabled: Stop for running, restarting and failed, Recreate for running
  and restarting; every other view disables both, with the reason in
  words. An operation's answer is dropped after a disconnect, and an ok
  answer is ignored when a `finished` event was applied since the request
  was sent. What a failed recreate left running is said from the report's
  steps, never from the status badge. What a restart means for messages is
  in `agent/internal/deploy/CLAUDE.md`; no word on the page may claim
  exactly-once processing (`words.test.ts`). Cancel is visible only while
  running, disables once sent, and claims nothing until the `finished`
  event arrives. Only Recreate asks a confirm question first, because it
  stops a running pipeline; Deploy, Stop and Cancel do not ask. Words are
  exhaustive records over the deploy enums (`words.ts`). The monitor
  stays the channel's only socket owner: `onMessage` registers a handler
  (a malformed frame or a throwing handler reaches nobody else), and the
  controller unregisters and releases its hold on dispose, which the
  shell calls when the controller is replaced.
- the network mode (#45) is a select in the deploy panel
  (`deploy/NetworkMode.tsx`), drawn whenever a pipeline is shown. It is an
  ordinary edit through `setNetworkMode` in `graph/edit.ts`, handed to the
  shell's `onEdit` and written by Save like any other; it sends nothing, so
  it stays enabled while offline and while a run goes on. A change applies on
  the next deploy or recreate, and the panel says so; while the mode shown is
  not the saved one (`listed.saved`) it says a deploy still uses the saved
  one, because a deploy reads the file. The report's mode and broker address
  translations come only from its `networking`, in the agent's order; with
  none, "No broker address was changed" is said only when the environment
  step ran ok. The page is not told the agent's platform, so it never says
  this computer is not Linux: the hint says host mode works only on Linux,
  and the refusal `unsupported` is what says it for a deploy
- what the last run's validation found (#36) is the report's `findings`,
  however the report came (finished event, POST answer or status query);
  nothing else is asked for. `deploy/findings.ts` is pure: errors before
  warnings, each in the agent's order (`orderedFindings`), and the blocks a
  finding can be about (`findingBlocks`) by an exhaustive record of roles
  per kind — schema any block, connection the source or destination, the
  rest a processing step — and its bare `blockId`. Source, destination and
  step ids may be equal, so every block of an allowed role with that id is
  returned and the panel shows one button per block, its type before its id;
  the page does not guess. No `blockId` is "The whole pipeline", an id the
  pipeline shown lacks is text. The list (`DeployPanel.tsx`) sits after the
  `role="status"` report, outside it, because a live region holds no
  buttons, and is the same for a refused deploy and one that completed with
  warnings. It says "from the last run": the status query brings the last
  report back after a Save or a reopen, so the findings are about the files
  as they were then, not the edits shown; a new run's started event clears
  them. The deploy summary counts them ("Last run: 2 errors, 1 warning")
  when nothing runs, so a refusal with the panel closed is seen. The graph
  marks each block (`findingMarks`, by node id) through a context in
  `graph/PipelineGraph.tsx`, as the status badge does, so new findings
  redraw nodes without a new layout. The mark is a span positioned
  absolutely above the node's top right edge, outside the card, its status
  slot, the selection outline and a custom-code card's code panel, so no
  node changes size; a click on it selects the node. A finding's button
  selects its node and switches the area to the graph, so the selection is
  seen from the code view too
- the log viewer (`src/deploy/`, #34, slice 2) is the "Container log"
  section inside the deploy panel. `logs.ts` is the pure model (merge by
  `seq`, generations, gaps, severity, filter), `logs-controller.ts` decides
  when to read, `LogSection.tsx` draws, `log-words.ts` holds the words. It is
  active only while the panel is open and the agent is there. The channel has
  no replay, so becoming active it subscribes first (a hold on the monitor's
  `watch`) and then reads the snapshot (`client.ts`'s `deployLogs`). At most
  one read is in flight and at most one is started per second; a failed read
  stops automatic reads until a new log event, becoming active again or Read
  again. A log message the page cannot read causes a read, and a read that
  throws counts as a failed read. The agent publishes at most 200 lines per
  100 ms and keeps the rest only in its ring, so lines cut at the end of a
  burst are followed by no event that would show the gap: the quiet check
  reads once after 200 or more live lines and then a second of silence, and
  once after becoming active.
  The markers: "not received yet" is a gap a read can still fill, "no longer
  available" one it cannot (dropped from the agent's ring, or cut by the
  view's own 1000 lines), "A new run started" that a newer generation
  replaced the lines on screen, and the ended marker why the run's log ended.
  The filter hides lines, never markers. Severity comes only from a line that
  is a whole JSON object with a `level` of exactly debug, info, warn or
  error, never from words in the text; a line with no known level stays under
  a level filter until the person hides those. The section says only what is
  known: an unread log is neither empty nor missing. The controller is kept
  per location and pipeline id (`logsKey` in `shell/App.tsx`), not per opened
  entry, so a Save of the pipeline keeps the log. Lines are held in memory
  only
- the runtime status (`src/status/`, #35, slice 2): one controller per
  session (`status/controller.ts`, created in `shell/App.tsx` over the
  client and the monitor) owns the status of every pipeline the page
  shows. Its targets come from `statusTargets` in `shell/App.tsx`: the
  opened entry, or, with nothing opened, the readable listed entries
  with an id, in list order, while the list shows; else none, which
  releases them. For each target it takes a hold on the monitor's
  `watch`, then asks the status query (`client.ts`'s `deployStatus`)
  once, because the channel has no replay and the agent pushes a status
  only on change; after that only `status` pushes change a view. There
  is no polling: no timer and no repeated query. At most `watchLimit`
  (32) targets are watched, because the agent closes a connection above
  64 subscriptions and the page stays well under that, and at most
  `queryLimit` (4) queries are in flight, the rest waiting in order. A
  push beats an answer still on its way: it cancels that query, whose
  answer is then dropped. Every view that is not a known status says
  Unknown and why — not checked yet, disconnected (with the connection
  state), a shared id (targets that share an id cannot be told apart
  on the channel, so they are neither watched nor queried), not watched
  past the limit, a push the page cannot read, a refusal's sentence and
  a request problem. `derivedAt` values are never compared to decide
  which status is newer; the time is shown in UTC, built from UTC parts
  (`checkedAt`). Words are exhaustive records over the generated enums
  and a switch over the view kinds (`status/words.ts`), the word
  carrying the meaning and the badge colour only repeating it. The
  badge (`StatusBadge.tsx`) is in every node's status slot
  (`graph/PipelineGraph.tsx`), a line (`StatusLine`) sits beside the
  deploy summary, and the badge is in each list row
  (`pipelines/PipelinesScreen.tsx`). A fixture pipeline has none
- the sampled messages section (`src/metadata/`, #31): an opened pipeline
  shows a `sample-summary` button beside the staged, generated and deploy
  summaries, which opens `SampledMessages` in the bottom panel (the shell's
  footer). A fixture pipeline has neither. `metadata/controller.ts` owns one
  request (`client.ts`'s `sampleConnection`), one controller per opened entry,
  its connection and topic filled from the pipeline's source. It sends only
  when the person activates Sample: opening the section, coming online and
  editing the form send nothing. A blank count is left out of the request, so
  the agent's default applies. An error or a problem keeps the last result on
  screen, and an answer that arrives after a disconnect is dropped. Message
  contents are held in memory only, never stored or logged. The metadata view
  (`MessageMetadata.tsx`) is display only and holds no control
  (`metadata.test.tsx`): partition, offset and timestamp are in the "Kafka
  metadata" band, key and headers in the "Message" part, and the payload is
  not shown. `render.ts` decodes nothing: base64 is shown as it came and
  marked, headers keep their order and repeated names, and a null key (`null`),
  an empty key (`(empty)`) and a header with no value (`no value`) each have
  their own words. A timestamp is always `YYYY-MM-DD HH:mm:ss.SSS UTC`, built
  from UTC parts, never the locale, and says "(type not reported)" because the
  sample has no timestamp type; never guess one. Words are exhaustive records
  over the sample enums (`words.ts`). A Save of the pipeline replaces the
  opened entry, so the section starts again: closed, with no result
- the message editor (`src/messages/`, #28): an opened pipeline shows a
  "Test messages" button (`messages-summary`) beside the sampled messages
  one, which opens `MessagesPanel` in the footer after that section; a
  fixture pipeline has neither. It lists, opens, saves and deletes the named
  sets in the pipeline's `kpv-messages.json` through `client.ts`'s
  `listMessageSets`, `readMessageSet`, `saveMessageSet` and
  `deleteMessageSet`, and "Use in a message set" below a selected sample
  pastes it into the open set, or into a new one. `model.ts` is pure: a
  payload's type is what the person chose, never inferred, so text that looks
  like JSON stays text, a sample pastes as text, changing the type leaves the
  text alone, and invalid JSON blocks Save until it is fixed or made plain
  text. A null header value in a sample pastes as empty, with a note.
  `controller.ts` runs one request at a time. The agent's hash guards the
  whole file, not one set: a save sends `base`, the hash the draft was read
  or checked at, and never another. `stale` is derived (the list's hash is
  not `base`), never stored; a refused save only reads the list again.
  `check()` ("Check again") reads the list and the set, moves `base`, and
  says whether this set changed, only others did or it is gone; it never
  drops or changes what was typed. Renaming an open set saves a second one
  and the first stays; a name another set has is refused by the page, because
  the agent replaces a set of the same name without saying so. The controller
  is kept per location (`messagesKey` in `shell/App.tsx`), not per opened
  entry like the sections above: a Save of the pipeline replaces the entry,
  and what was typed here must outlive it. Going back to the list drops it,
  after asking. `kpv-messages.json` at the top of a pipeline directory is
  reserved as `pipeline.yaml` is, ignoring case, and opens no code tab
- the replay inspector (`src/replay/`, #30): an opened pipeline shows a
  "Replay a message set" button (`replay-summary`) beside the message
  editor's, with or without a result, because Run is inside the section. It
  opens `InspectorPanel` in the footer after the message editor; a fixture
  pipeline has neither. Run executes the pipeline's own code on this computer,
  so a replay is sent only by the controller's `run()`, which only the Run
  button calls (`client.ts`'s `replayPipeline`); opening the section, choosing
  a set and coming online only read the list of sets, and nothing is chosen
  for the person. The input is one of #28's saved sets, by name, never
  messages in the request: the agent reads the set itself, as it reads
  `pipeline.yaml` and the code, so all three are used as saved on disk and
  unsaved edits are not. One controller per opened entry, so a Save of the
  pipeline closes the section and drops the result. The last result is kept
  across a failed run and a disconnect. Keys and headers are shown only when
  the messages file did not change around the run (`agent.ts`: the set is
  read before, the list after, and the hash and the message count must
  match). The comparison is bounded (`diff.ts`): JSON, and text that is not
  identical, over 256 KiB, 10,000 nodes or depth 100 is shown plain side by
  side with a note; each side shows 500 lines, Expand adds 500, up to 5,000.
  This `diff.ts` is not `review/diff.ts` and does not import it. No Kafka
  metadata is shown here (#31). Results are held in memory only, never stored
  or logged
- the import flow (`src/import/`, #96, slice C, and editing it, #97): the
  pipeline list offers an `Import` for each directory the agent lists as
  importable — an authorized root (#63) or a directory directly inside one
  that holds no `pipeline.yaml` (`ImportOffers` in `ImportFlow.tsx`,
  rendered per root by `pipelines/PipelinesScreen.tsx` when the shell hands
  it the offering). A directory that holds a `pipeline.yaml` is in the
  entries with the list's own Open (#48) and in no offer; the agent's listing
  decides that, never the page's reading of a path. `import/controller.ts`
  owns the flow and its three read requests (`client.ts`'s `listImportable`,
  `detectImport` and `importGraph`, generated types only): starting an import
  sends the detection, whose ranked candidates are shown with every reason
  the agent gave and **nothing chosen** — `chosen` starts `null` with one
  candidate as with several, so the single candidate is still shown and
  confirmed — and confirming asks for that entry point's graph
  (`POST /api/imports/graph`). A detection whose outcome is not `found` says
  the agent's own sentence for that outcome and stops there with no choice
  offered; a refusal says the kind's sentence from `import/words.ts`
  (`unavailable` also shows the agent's program sentence) and draws nothing.
  The graph is drawn from the text the import's working copy stages for the
  entry point when one is staged, else from the project's, and says which
  (`staged`: `none`, `staged`, `outdated`). Its `pipeline` is parsed with the
  generated `mappedPipelineSchema` before anything is drawn; `ImportedPipeline`
  also keeps the answer as it came (`graph`, its `pipeline` unparsed). The
  page keeps no model of its own: leaving drops it and asks nothing, and
  importing the entry point again shows what is staged
- an import is edited by `import/editing.ts`, one `createImportEditing` per
  drawn import (the shell makes it by `useMemo` over `importState.imported`,
  which keeps its identity until the person leaves). It owns the drawn graph,
  the selection, the typed topics and the edits (`client.ts`'s `editImport`,
  `POST /api/imports/edit`), and creates and owns the import's review and
  conflicts controllers, so the wiring between the three is a plain module
  the tests drive, not the shell. A topic changed, a Kafka destination added
  (after the last one, as a copy of it) or a stage deleted is staged by the
  agent; the project changes only when the person applies it in the review.
  One edit runs at a time and nothing is sent offline; a redraw asked for
  while an edit runs waits for its answer, and an answer older than the
  latest request or from before a disconnect is dropped. After an edit that
  answered, the graph is the answer and the review and conflicts are read; a
  conflict refusal (`isConflictRefusal`) opens the conflict panel on its
  report (`refusedBy('edit')`) and draws the graph again; `changed` or no
  usable answer draws the graph and reads both; any other refusal reads
  nothing. An apply, restore or discard draws the graph again and reads the
  conflicts; a resolve draws it again and reads the review (the review's
  `onDiscarded` and the conflicts' `onResolved` say so); "Read the file
  again" reads all three; coming back online draws it again. An edit's
  `settings` are the selected block **in the answer as it came** without
  `id` and `type`, with only the topic replaced (`editSettings`): the
  mapped-pipeline schema fills in defaults (`acks`, `autoOffsetReset`,
  `preserveKey`, `messageFormat`) a mapped block does not carry, and the
  agent refuses any setting added, left out or changed. Every edit names the
  `sha256` of the graph it was made on, and a graph drawn with another
  `sha256` clears the selection and the typed topic, because block ids are
  ordinals and the same id can now be another stage; only the person's own
  successful topic change keeps the selection. A failure and an insert's
  `note` are shown until the next action
- what an import offers is pure (`import/offers.ts`, `offers.test.ts`), and
  the editing object asks the same functions before it sends. Reasons come in
  the order offline, busy, `outdated`, then the block: a topic change for a
  Kafka source or destination with a topic typed, not empty and different;
  a delete of any mapped stage but an unsupported-code block and a Go Kafka
  source, whose statement also creates the client (the agent has the last
  word on the others); a new Kafka destination when the file has one to copy
  and a topic is typed. The other step types and Move stay visible and
  disabled with one reason: the tool cannot write them back into source
  code. Every disabled control carries its reason through
  `aria-describedby`, and a delete asks nothing first: it is only staged
- the drawn result is `ImportedView`: one sentence at the top that edits are
  staged and the project changes only when they are applied (with `staged`,
  that the graph shows the staged change; with `outdated`, that the file
  changed in the project since, the graph shows the project's version, and
  the two ways out), the import's staged and conflicts summaries and panels
  (the review and conflict page entries above), the controls
  (`ImportedEditControls`: the selected block's id, type and settings with
  only the topic an input, or a line saying to select a block; an
  unsupported-code block says why it cannot be changed), the parser's and
  the mapping's warnings, and `ImportedGraph` — React Flow over
  `import/layout.ts`, the graph's own measurements (`graph/geometry.ts`) and
  the block components (#10), so an opaque `unsupportedCode` block is the
  dashed node they already draw and code outside every parser range (slice
  A's gap blocks) is visible. It takes `selected` and `onSelect` by block id
  through the pipeline graph's `selectionAfter`; nothing is dragged,
  deleted, connected or reconnected there (`importedGraphProps`). A refused
  edit shows the agent's `refusal.message` under a title from
  `importRefusalTitles`, and when `refusal.pipeline` passes
  `mappedPipelineSchema`, "What the changed file would read as" with each
  block's id, type and topic and the warnings, never an unsupported block's
  `sourceText`; every other kind says nothing was staged
  (`importEditErrorWords`). A drawn import stays drawn while disconnected,
  below the words saying why, its controls disabled with the connection state
  as the reason. `dev/import.test.ts` drives the real client and controller
  against a real agent on a real project and compares the whole root byte for
  byte before and after every request, refusals included: drawing an import
  writes nothing into the project; `dev/import-edit.test.ts` edits, reviews,
  applies and resolves one
- `src/connection/monitor.ts` holds the connection state the status bar shows.
  The channel WebSocket is the liveness signal; on a drop one request says why,
  and it reconnects with backoff (`backoff.ts`: 250ms doubling to 10s) unless
  it was a rejection. It owns the channel subscriptions through `watch`: it
  counts holders per pipeline, sends subscribe for the first and unsubscribe
  after the last release, and subscribes every held id again on each open
  before the state becomes connected

Development (`pnpm dev`, `dev/`)

- `pnpm dev` (`dev/dev.ts`) builds the agent from this checkout, reads its
  startup lines for the port and token (`dev/agent-process.ts`), starts Vite
  (5173 or the next free port) and prints `open http://127.0.0.1:<port>/?token=...`.
  Every run is a new agent, port and token; nothing is configured
- the agent does not outlive the process that started it: `startAgent` ends
  every agent it started and was not stopped on `exit`, and on a SIGINT,
  SIGTERM or SIGHUP that nothing else listens to, which it then sends again so
  the process ends as that signal. A signal another listener handles (in
  `pnpm dev`, `dev.ts`'s and Vite's) is left to it and to `exit`. Only SIGKILL
  leaves the agent running. `dev/agent-process.test.ts` holds this with real
  processes, `pnpm dev` among them
- `/api` is proxied by `dev/agent-proxy.ts`, not Vite's `server.proxy`, which
  answers `502` for a dead agent and logs URLs that carry the token. The proxy
  presents the agent's origin for a request that is same-origin to the dev
  server, passes anything else through for the agent to reject, and never
  touches the token
- `server.cors` and `preview.cors` are off (#65), held by `dev/cors.test.ts`
- `dev/dev.test.ts` runs all of this against a real agent, twice in a row
- `dev/import.test.ts` (#96, slice C) starts the agent with a scratch `HOME`
  and `XDG_CONFIG_HOME` (`startAgent`'s second argument), authorizes a project
  inside that home and drives the page's own client and import controller
  against it, comparing the whole root byte for byte around every request. The
  client's `fetch` is wrapped only to add the `Origin` header a browser adds,
  which the agent requires. Because the dev project now type-checks the page
  client, `tsconfig.node.json` carries the DOM libs as well as the Node types.
  An import draws through `POST /api/imports/graph`. Each case waits on what
  it needs (the list read, the detection answered, the import answered or
  failed), never on a fixed time. It stops its agent in `afterAll`
- `dev/messages.test.ts` (#28) starts the agent the same way, creates a
  pipeline through the client and drives the messages controller against it:
  what `kpv-messages.json` holds after a save, the same draft opened again,
  two editors of one file, and `pipeline.yaml` keeping its bytes throughout
- `dev/replay.test.ts` (#30) starts the agent the same way, with a real Python
  pipeline on disk, and drives the replay controller against it: the stages
  the engine records, exactly three requests for one Run, the project's bytes
  kept, the files read as saved, no keys or headers when the messages file
  changed around the run, and a set deleted on disk
- `dev/logs.test.ts` (#34) starts the agent the same way, with a stand-in
  `docker` command first on its `PATH` whose `compose logs` tails a file, and
  drives the monitor and the log controller against it: a dropped socket,
  bursts of 600 and 3000 lines, a second deploy and a stop. It does not test
  Compose itself
- `dev/connections.test.ts` (#25) starts the agent the same way and checks
  stored connections through the connections controller, looking after every
  check for a planted password and client key in the raw answers, the state,
  the drawn page, the agent's log and the files left behind. Its first group
  needs no Docker: the agent's `PATH` holds only a stand-in. Its live case is
  skipped unless `KPV_TEST_DOCKER=1` is set, and when the probe image is not
  built also needs `KPV_TEST_PROBE_BUILD=1`, which lets the check build it. It
  draws a screen, so `tsconfig.node.json` sets `jsx`
- `dev/restart.test.ts` (#33) starts the agent the same way, with a stand-in
  `docker` whose `up`, `down` and `ps` share one file, and drives the deploy
  and status controllers against it: a stop, a second stop, a recreate, a
  recreate that fails before its down, one whose image does not build, and
  (on Linux only) a network mode switched to host through `setNetworkMode`
  and the pipelines controller's Save, which runs nothing and is used by the
  next recreate (#45). It does not test Compose itself
- `dev/conflicts.test.ts` (#44) starts the agent the same way, creates a Go
  pipeline through the client and writes its `src/main.go` (one consumer, one
  produce and a helper function the parser cannot read; the Go parser runs
  inside the agent, so no python3 or node is needed). The page never starts
  tracking, so the test does, with the one `GET /api/pipelines/conflicts` that
  names a `path`. It drives the conflicts controller, the panel and the
  pipelines controller against it: a topic changed in place, taken once
  without blocking; a consumer inserted before the first, which shifts the
  ordinals into conflicts with both versions, and the panel showing neither an
  unreadable block's hash nor the helper's text; an apply refused on that
  report; both choices until nothing blocks; and a save refused while the file
  does not parse, sent once a source write repairs it. The inserted consumer
  binds its client to a name: a bare `kgo.NewClient` call is code the parser
  does not read, and shifts nothing. After every request it compares every
  file in the project with what it last wrote there
- `dev/import-edit.test.ts` (#97) starts the agent the same way with a Go
  project (`orders/go.mod` and `orders/main.go`, the text of `goApp` in the
  agent's import edit tests: one consumer, two produces and a helper the
  parser cannot read), so no python3 or node is needed, and drives the page's
  own import controller and `createImportEditing` against it: the import
  drawn with nothing staged; two topics changed, which holds the settings
  rule; a destination added after the last; the Go source's delete refused,
  sent through the client because the page does not offer it; a second
  import showing the staged graph; a second editor on a moved text answered
  `changed`, its selection cleared; an apply that writes exactly the staged
  text; a change made outside resolved with each choice; and a discard.
  After every request it compares every file in the project with what it
  last wrote there, and only an apply may change `main.go`, to exactly the
  expected bytes
- `dev/graph.test.ts` starts the dev setup with the agent the same way
  (`startDev`'s `environment`, and its own Vite `cacheDir` because other dev
  tests run beside it on the same root) and opens the page in headless Chrome
  at 1600x1000 through `dev/chrome.ts`, which speaks the DevTools protocol
  over Node's own WebSocket: a saved pipeline opened from the list (6 blocks)
  and an imported one (4 blocks, measured again after its Kafka destination
  is selected and the topic input holds its topic, so the controls above it
  still leave the whole graph inside the window), and a deploy of the saved
  one that
  validation refuses (#36): its two findings on `apply-discounts` listed,
  that node alone marked "2 errors", and the list's button selecting it.
  A stand-in `docker` first on the agent's `PATH`, in the scratch home,
  answers only `info` and `compose version` and fails anything else, so no
  real Docker is reached. It measures React Flow's root
  (`.react-flow`), not `.pipeline-graph`: with no definite height above it
  that root is 0 px high and nothing is drawn, while `.pipeline-graph` keeps
  its size and every node keeps a box and computed visibility. Every node must
  lie inside that root and the graph area and be what is hit at its centre.
  Its last case resizes the window to 1024x500 and checks that the page does
  not scroll: `.side-panel` is `position: relative` so that it clips the
  absolutely positioned `.visually-hidden` spans inside it.
  Without Chrome on `PATH` (`google-chrome`, `google-chrome-stable`,
  `chromium`) it is skipped, and when `CI` is set it fails
- `.pipeline-graph` needs a definite height (`src/graph/graph.css`): React
  Flow takes a percentage of it, and a min-height alone draws nothing. It is
  `max(20rem, 40vh)`, and `.imported-graph` is `flex: none` so the import
  view's column does not change it
- `/graph-preview.html?fixture=<name>` and `/blocks-preview.html` draw
  checked-in fixtures in the dev server with no agent (`src/preview/`); a
  build leaves them out
- apart from `dev/graph.test.ts`, tests have no DOM, so a check in a real
  browser is by hand: headless Google Chrome is at `/usr/bin/google-chrome`,
  driven over CDP by `playwright-core` or `puppeteer-core` installed in a
  scratch directory. No
  browser driver is a dependency of the workspace (`package.json`,
  `pnpm-lock.yaml`), and adding one is not part of a check. Where `pnpm dev`
  keeps its store is in `agent/CLAUDE.md` (Startup lines)
- 50 custom-code editors, measured by hand (#14): a pipeline of 51
  custom-code steps (50 with an editor: two sharing a file, one generated,
  one missing, one CRLF, the rest 52-line Python files with one line 344
  characters long; one with no reference) opened through `pnpm dev` with `HOME` and
  `XDG_CONFIG_HOME` scratch, in headless Chrome 1600x1000 driven by
  `puppeteer-core`. Keystroke to paint is the Event Timing API's `duration`
  of each `keydown` (to the next frame presented), checked against a
  `requestAnimationFrame` then `setTimeout` stamp, over 80 keys 60ms apart in
  one editor. Fitted to the view (zoom 0.087, all 50 editors on screen) the
  median was 40-112ms and the 95th percentile 64-144ms across runs on a host
  under load average 5-11; zoomed to 0.26 (26 on screen) the median was
  24-72ms. Script per keydown stayed under 1ms (median 0.3ms); the rest is
  style, layout and software paint. Typing in a plain text input on the same
  page measured a median of 75ms in the same conditions. Panning by a mouse
  drag of the pane over 60 moves gave frames of median 16.7ms, 95th
  percentile 33ms. This is the dev server's development React build
