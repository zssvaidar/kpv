# internal/importedit

Edits an imported pipeline's graph into its source text (#97). A graph edit of
an offered entry point is written back (`internal/writeback`) into the text
the graph was drawn from and staged in the import's working copy
(`internal/workcopy`). Nothing reaches the project before the user applies the
working copy. `internal/httpapi` serves it as `POST /api/imports/graph` and
`POST /api/imports/edit`, and hands its `Writer` to a conflict resolve.

What it may import is held by `source_test.go`: `internal/catalog`,
`internal/conflicts`, `internal/importer`, `internal/parser`,
`internal/pipeline`, `internal/workcopy`, `internal/writeback`, and
`internal/projectfs` for the root's reason kind only; no file, process or
network package. Only `internal/httpapi` and `cmd/agent` import it, and it is
the only package besides `internal/workcopy` that names `StageImported`.
`cmd/agent` wires it over the same catalog, importer, working copies and
conflict store the routes use, with its own parser per pipeline language as a
value, so no parser package is imported here.

`Graph`, in order

1. `importer.Open`: a fresh detection, and only an entry point it offers is
   read. A path `catalog.CheckStagedPath` refuses answers that kind
2. the working copy's review. No working copy for the location, or no config
   directory (`unavailable`), means nothing is staged; any other refusal is
   answered
3. `conflicts.DeriveImported` with the staged paths, which starts tracking the
   file and takes no update
4. a staged text that is `Ready` is drawn, state `staged`. When the conflict
   store holds no record of it (after a restart) it is recorded there with
   `Staged(..., kind "")`, as an edit nothing is known about
5. a staged text that is not `Ready` (the project file changed since) in a
   file with no conflict is planned again with `conflicts.Refresh` and the
   review read once more. Still not ready: the project's text is drawn,
   state `outdated`
6. otherwise the project's text, state `none`

`Edit`, in order, holding the store's mutex

1. steps 1 to 3 of `Graph`, then the project's text is mapped, so a missing
   python3 or node is `unavailable` and not a conflict
2. the gate: a file the report does not hold as parsed, or holds a conflict
   for, is kind `conflict` with the report. Nothing is staged
3. the edit is made on the staged text when there is one, else on the
   project's. An `outdated` staged text, or a text whose SHA-256 is not the
   request's, is `changed`
4. `writeback.Apply`. A refusal is `refused` with its reason, message and,
   when the new text did not read back, its mapping. Any other failure is
   `parseFailed`
5. an edit that changes nothing answers the graph as it is and stages nothing
6. `StageImported` with a basis: the SHA-256 of the project file and of the
   staged text the new text was derived from. The working copy checks both
   under its own lock, so a file that moved since step 1 is `changed` and
   nothing is staged. A text equal to the project's unstages the file. Then
   `conflicts.Staged` records the edit
7. the new graph. After an insert its note (`InsertNote`) says the new
   destination copied the last one's key, value and options

`Writer` is the `conflicts.Writer` of one import. For each plan it reads the
project file through `catalog.ReadImportedSource` (the plan names a file that
was derived before, so no new detection runs), checks it against the plan's
`Project` (else `changed`), and runs the plan's edits in order through the
write-back, each on the result of the one before; a refusal is the conflicts
kind `invalid`. Every final plan is staged in one `StageImported` call with its
basis. A plan with no edits left stages the project's own text, which unstages
the file.

Locks

- `Edit` holds this store's mutex for the whole edit, so two edits on one text
  are serialized and the second is `changed`. Inside it, it takes the conflict
  store's and the working copy's locks one at a time
- `Writer` never takes this store's mutex: it runs inside the conflict store's
  lock (`Resolve` and `Refresh` call it there), and an `Edit` waiting for that
  lock while holding this mutex would deadlock. Inside the conflict store's
  lock it takes the working copy's, which is safe because workcopy never calls
  conflicts

What a restart loses

The staged text lives in the working copy and survives a restart; the conflict
store's record of what was edited does not. The graph still shows the staged
text and further edits work, but a resolve in that file is `invalid`: a
conflict there can only be left by discarding the staged change.

Kinds: every importer kind, plus `changed`, `conflict`, `refused`, `link`,
`generated`, `reserved`, `notRegularFile`, `unreadable` and `tooMany`. No
message or log line carries a path, file text or an underlying error; a
refusal's own sentence is passed on. `reasons_test.go` holds the schema's
refusal reasons equal to the write-back's and its edit error kinds equal to
this package's (without `conflict`, which answers the conflicts schema).

Tests (`importedit_test.go`) run the real parsers and a real working copy in a
scratch root and compare the project byte for byte; the Python and TypeScript
cases skip without python3 or node. Run the two concurrency tests with
`-race`.
