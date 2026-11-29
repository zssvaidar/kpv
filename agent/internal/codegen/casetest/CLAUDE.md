# internal/codegen/casetest

The shared case runner of the Python (#17), TypeScript (#18) and Go (#19)
runtime tests: it reads #89's runtime cases
(`internal/runtimecontract/testdata/cases.json`) and #90's evaluate cases
(`internal/expression/testdata/cases.json`) into what a runtime test runs,
and judges what the runtime reports. The rules the cases hold are #89's and
#90's pages; nothing here restates them. A later runtime may only add to this
package, with the runtimes already landed still passing.

- pure: it is handed the files' bytes (the language test reads them), imports
  from the agent at most `internal/pipeline`, `internal/runtimecontract`,
  `internal/expression` and `internal/codegen`, and no `os`, `os/exec`,
  `path/filepath`, `io/fs`, `embed` or network package; only `_test.go`
  files import it (`source_test.go`)
- the case files are decoded strictly: a field this package does not know
  fails `Load`, so a case that grows a field is never half run

## Using it

```go
s, err := casetest.New(t, "python", runtimeCasesBytes, expressionCasesBytes)
// for each c in s.Cases:       err := s.Judge(c, casetest.Result{...})
// for each r in s.Refusals:    err := s.JudgeRefusal(r, generateErr)
// for each e in s.Evaluations: err := s.JudgeEvaluation(e, outcomeJSON)
```

`New` registers a cleanup on `t` that fails it once for every case,
refusal and evaluate case of the language no `Judge*` call reported, so
judge them all from one test (subtests are fine) and make the `Suite` in
that test. A case judged and failed counts as run. Each `Judge*` returns the
mismatch as an error naming the case and the first difference; the caller
reports it.

## Adaptation

For a language, `Load` gives:

- every case and refusal with no `languages`, or with `languages` naming it
- a case's pipeline (JSON, for `pipeline.Parse`) with `language` set to the
  language and a `customCode.path` ending in `.py` given the language's
  extension (`Extensions`); a refusal without `languages` the same way, one
  with `languages` as written. A path with another extension is kept
- `Environment`: the case's, or `defaultEnvironment` when it gives none; an
  empty `environment` stays empty
- `Files`: the case's `files` for the language (nil when none)
- `Input`, with `ProduceRefused`; `DestinationTopic`, the pipeline's
- every `evaluate` case, its expression parsed with
  `expression.ParseExpression` into `Tree`, its value as `Payload` bytes
  (`{"json": ...}` serialized compactly, `{"text": ...}` as UTF-8) with
  `MessageFormat`. Evaluate names are prefixed `evaluate/` in `NotRun`

## The driver protocol

A runtime test runs each case through a driver of its own: a program in the
runtime's language that runs the generated broker-free core (the step chain
and configuration parsing, importing no Kafka client) with a fake consumer
and producer, and the case's `Environment` as the process environment.

- in: `Case.DriverInput()` is JSON `{"records": [r, ...]}`, each record
  `{"partition", "offset", "timestamp", "key", "value", "headers":
[{"name", "value"}], "produceRefused"}` with every key, value and header
  value standard padded base64, or `null` for none. The fake consumer
  delivers them in order; after the last one the driver stops the runtime as
  by SIGTERM (Python's sends itself the signal). The fake producer refuses
  the produce of a record with `produceRefused` (its destination record or
  its dead letter) as the broker would, and acknowledges every other
- out: the driver writes a report, JSON `{"produced": [r, ...], "commits":
[{"partition", "offset"}]}`: every produce the fake producer acknowledged,
  in order, each with its `topic`, `key`, `value`, `headers` and `timestamp`
  in the same encoding (`partition` and `offset` are ignored), and the last
  offset committed for each partition. A produce to `DestinationTopic` is a
  destination record, to any other topic a dead letter
- `Result{Report, ExitCode, Stdout}`: the report's bytes (empty when the run
  wrote none: no records, no commits), the process's exit code and its whole
  stdout. Stderr is not judged
- evaluate cases: the runtime test renders each `Tree` with its generator's
  renderer, evaluates it against `Payload` (parsed as the runtime parses a
  `json` value; a `text` one is the string) and hands `JudgeEvaluation` the
  JSON object `{"value": v}` or `{"error": "<kind>"}`

## The comparison

In this order, the first difference reported:

- the exit code, exactly
- destination records, then dead letters (with their `topic`), in order and
  as many as expected: a key, value or header value expected as
  `{"json": ...}` is compared by value with every number a double (so `1.0`
  and `1`, `9007199254740993` and `9007199254740992` are equal); `{"text":
...}` and `{"base64": ...}` as bytes; `null` as absent, so an empty value
  is not `null`. Header names exactly, and the timestamp
- commits, sorted by partition
- stdout, line by line: each line one JSON object with a `time` matching
  `YYYY-MM-DDTHH:MM:SS.mmmZ`, compared without `time` and by value; the
  expected `startup` line gets `language` (the suite's) added. A missing,
  extra or non-JSON line is a difference
- a refusal: an error whose text contains the refusal's `stepId`; that
  `codegen.Run` wrote nothing is the language test's to check
- an evaluate case: a value by value with numbers as doubles, an error kind
  exactly

`casetest_test.go` covers the adaptation against the real files for all
three languages, each comparison rule on a synthetic case file, and the
not-run check through a recording `T`, without any interpreter.
