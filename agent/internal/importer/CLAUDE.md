# internal/importer

The import service (#96, slice B): it lists the directories under the
authorized roots that hold no `pipeline.yaml`, reports what detection
(#41) finds in one of them, and parses the entry point the caller names
from that report — through the parser harness (#37) with its language's
parser (#38–#40) — and maps the result (#42) to the pipeline the graph
draws. It writes nothing, into the project or anywhere else, and it
keeps nothing between requests: every request re-pins, re-detects and,
for an import, re-reads, re-parses and re-maps what is on disk now. The
nowhere decision itself is recorded in `internal/catalog/CLAUDE.md`
("Importable directories"), beside the listing that shares the rule.

What it may import is in `agent/CLAUDE.md` (`source_test.go`):
`internal/catalog`, `internal/detect`, `internal/mapping`,
`internal/parser`, `internal/pipeline`, `internal/prereq` and
`internal/projectfs`, and nothing else in the agent, nor `os`,
`path/filepath` or `embed`. No lower package imports it;
`internal/httpapi` holds a `*Store` in `Options.Import` and imports only
this package of the pieces here. `cmd/agent` wires it over the same
catalog the pipeline endpoints use, with one parser per detected
language as a value — `{Python, pythonparser.New(...)}`,
`{TypeScript, tsparser.New(...)}`, `{Go, goparser.New(...)}` — so this
package imports no parser package, and httpapi imports none either.

## Selection and the choice

- `Detect` pins the importable directory through the catalog and runs
  `detect.Detect` in the pin. It answers the languages, the ranked
  candidates with their reasons, the outcome, whether the walk stopped
  at its limit, and the skipped entries — never a chosen candidate.
  A `noCandidate` or `noSupportedLanguage` outcome carries its own
  sentence in `Message` (`MessageNoCandidate`,
  `MessageNoSupportedLanguage`); `found` carries none.
- `Import` does the whole thing again from disk: pin, fresh detection,
  then the entry point is looked up among that detection's candidates.
  One detection did not offer — a file it skipped, a traversed path, a
  guess — is `notCandidate` and nothing is parsed; nothing is ever
  chosen silently, and a single candidate is still named by the caller.
  Only then is the file read (below), parsed with the parser its
  language wires, and mapped. A language with no wired parser is
  `unavailable` before anything is read beyond detection.
- `Import` is `Open` and then `Map`, and both are exported for
  `internal/importedit` (#97). `Open(location, entryPoint)` is the pin, the
  fresh detection, the candidate check and the read, and answers the
  language and the text: it is the check that only an offered entry point is
  edited. `Map(ctx, language, text)` parses and maps a text with `Import`'s
  own kinds, which is how an edit's staged text is drawn.
- An unparseable file is an import that ran: the harness answers it as
  a result, mapping gives it no blocks and its warnings, and that is
  the answer. Harness refusals are the errors: `sourceTooLarge` is
  `tooLarge`, `invalidSource` is `notText`, `unavailable` is
  `unavailable` carrying prereq's sentence for the missing program
  (`python3 is not installed.` / `node is not installed.`, asked of
  `prereq.Check` only on that path — the Go parser runs in process and
  is never unavailable), and every other parser kind is `parseFailed`.

## Reading the entry point

The candidate is read through the pinned directory only, directories on
its path pinned one name at a time (a link or swap on the way is
refused), the file by its single name in the last pin through
`OpenForRead`. Over 1 MiB (`detect.MaxSourceSize`) is `tooLarge` and is
not read past the limit; bytes that are not UTF-8 or hold a NUL are
`notText`. Detection only offers files it read within those rules, so
through `Import` they are reached only when the file changed between
the detection and the read in the same request; `read_test.go` holds
them at the read's own surface.

## Where things are refused

- The location answers through the catalog's pin (`PinImportable`):
  `invalid`, `notAuthorized`, `rootUnavailable` with its reason,
  `notFound` (gone, a link, dot-led, or inside a pipeline root) and
  `alreadyPipeline` for a directory holding `pipeline.yaml` — which is
  opened as a pipeline (#48), never imported. The importable list is
  the catalog's `ListImportable`, converted here unchanged in shape.
- Logs carry kinds and the language only: never a path, never file
  bytes, never a parser's stderr.

## Route

`GET /api/imports`, `GET /api/imports/detect?root=&directory=` and
`POST /api/imports` (strict `{root, directory?, entryPoint}` body,
8192-byte cap, lone-surrogate escapes and control characters in the
entry point refused from the bytes) are in `internal/httpapi`
(`importer.go` there): a nil service is the uniform rejection, failures
are `ImportError` kinds with fixed sentences (`reason` exactly with
`rootUnavailable`; `unavailable` carries the missing program's sentence
when the service has one), and a ran import answers `ImportAnswer` —
the language, the entry point, and the mapped pipeline as a plain
object, because a `$ref` cannot reach `pipeline.schema.json`. The
schema is `schema/import.schema.json`; its pairings (a root's reason
exactly when unavailable, a detection's message exactly when the
outcome is not found, an error's reason exactly with
`rootUnavailable`) are held by the shared fixtures in both toolchains,
and each answer's pipeline is held against `$defs/mappedPipeline` by
both fixture tests.

## Tests

Feature first, through the real surfaces (`importer_test.go`): detection
over python/TypeScript/Go trees built on disk (candidate paths,
languages, manifests and the records of their reasons), imports through
the real parsers where they are present (skipped without python3/node,
as the parser packages' own fixture tests skip) mapping the expected
topics with the skipped helper function as an opaque block, at the
root itself and in a subdirectory, an unparseable Python file answering
its warnings and no blocks, refusals (`notCandidate` for files
detection did not offer and for traversed paths, the two no-candidate
outcomes with their sentences, `alreadyPipeline`, `parseFailed` through
a fake parser, `unavailable` with prereq's sentence under an empty PATH
and with no parser wired), and re-reading: an import, a changed topic
on disk, the next import answering the changed project, then a file
that stops offering a candidate refusing as `noCandidate`. Every
operation snapshots the whole root before and after (`sourcetest.
Snapshot`) and asserts no `pipeline.yaml` appeared — the failure cases
included. `read_test.go` holds the read kinds no feature test can reach
(above). The route level is `internal/httpapi/imports_test.go`: the
rejection matrices for the detect query and the import body, the
end-to-end list/detect/import over a real tree answered schema-valid
with the whole tree unchanged, and the security suite's rows
(`agent/cmd/agent/security_routes_test.go`).
