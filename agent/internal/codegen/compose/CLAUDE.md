# internal/codegen/compose

The Compose generator (#21): `NewFor(root, directory)` is the one
`codegen.Generator`, `Name()` `compose`, whose `Generate` emits exactly
`generated/compose.yaml` — one deterministic single-service Compose v2
definition per pipeline, beside the runtime generator (#17-#19) and the
image generator (#20). It only names the service and points it at the
Dockerfile #20 emits and the pipeline-root `.env` #23 writes; bringing the
project up or down is deploy's (#32), and no claim that the referenced
Dockerfile builds belongs to this slice — that proof is #20/#32's.

- the generator is Go with `text/template` over
  `templates/compose.yaml.tmpl` (`embed`), emitting plain scalars only: the
  names below match the restricted charset, so quoting and float hazards
  cannot arise, and ordering is fixed by the template. It is pure per
  instance: it imports from the agent only `internal/codegen` and
  `internal/pipeline`, and no `os`, `path/filepath` or `internal/projectfs`
  (`source_test.go`). `codegen.Run` writes, under `generated/` only, and it
  never emits `kpv-manifest.json`
- `Generate` receives only the model, so the location is bound at
  construction: `NewFor` captures a catalog `Location`'s root (real path
  string) and directory (`""` when the root is itself the pipeline), and
  `#70`'s generated service builds it per locate through the always-on
  factory `cmd/agent` wires. Output bytes are a function of that captured
  pair plus `model.ID` and of nothing else — language, topics, steps,
  connections, name, runtime configuration and block ids all proven
  byte-invariant by test, including a re-parsed changed-steps model
  regenerating unchanged. No filesystem, hostname, time or map order
  reaches a byte

## Naming: ProjectName, deploy's surface

`ProjectName(root, directory, pipelineID)` is exported for deploy (#32),
which passes it to `compose -p` and never re-derives or re-sanitizes a name
itself:

```
sanitize(pipelineID) + "-" + 12 hex of sha256(root ‖ NUL ‖ directory ‖ NUL ‖ pipelineID)
```

- sanitize lowercases the ID, maps every character outside `[a-z0-9_-]` to
  `-`, caps the prefix at 24 characters (builder-pinned), drops leading
  separators, and answers `kpv` when nothing usable is left — a parsed
  pipeline's ID starts with a letter, so the fallback and the trim only
  serve inputs no pipeline file can hold, where the helper must still
  answer a legal name. The result always matches
  `^[a-z0-9][a-z0-9_-]*$` and is at most 37 bytes
- the raw ID, root and directory are hashed, so the same ID in two
  directories (#48's `Duplicates`) and IDs that sanitize alike (`Foo` /
  `foo`) still name distinct projects, while one pipeline is stable across
  runs and machines
- derived names, all from the project name: service = project, network =
  `<project>-net`, `container_name` = `<project>-container`, image =
  `<project>:latest`. Distinct pipelines collide on none of them, asserted
  from parsed emitted YAML for two same-ID pipelines and a case-colliding
  third

## The emitted file

Exactly `compose.yaml`, from the fixed template (Compose v2, no top-level
`version:`):

```yaml
name: <project>
services:
  <project>:
    build:
      context: ..
      dockerfile: generated/Dockerfile
    image: <project>:latest
    env_file: ../.env
    container_name: <project>-container
    networks: [<project>-net]
networks:
  <project>-net:
    name: <project>-net
    driver: bridge
```

- `context: ..` is the pipeline directory (`generated/`'s parent) and
  `dockerfile: generated/Dockerfile` is relative to it: #20's fixed path.
  If #20's landed path or context ever differs, this template follows the
  landed facts and says so in its PR
- `env_file` names the pipeline-root `.env`; no environment values are
  inlined anywhere, and nothing here runs `docker compose config` (which
  would expand them)
- the bridge network is explicit, with its `name` spelled out. No `ports:`
  anywhere — asserted absent: the pipeline model has no port field today,
  so "unless explicitly configured" (#21) has no source; a future port
  field is a model/schema decision, not a template tweak
- no connection name, bootstrap address, credential, topic, step id or
  expression literal reaches a byte (connection-invariance test)

## The tests

- `compose_test.go` drives the real `codegen.Run` beside a fixture runtime
  generator into guard-rooted scratch pipelines: `written`, second run
  `unchanged`, everything outside `generated/` byte-identical, a duplicate
  `compose.yaml` emitter refused with nothing written, two-pipeline
  non-collision from parsed emitted YAML, byte-identity across model
  variation, and a root-is-itself-the-pipeline run
- the emitted YAML is parsed with `yaml.v3` and held to exactly the
  structure above, plus a golden fixture (`testdata/golden/compose.yaml`)
  for fixed inputs; `ProjectName` has its own table for the inputs no
  pipeline fixture can produce (empty directory, boundary lengths, off-
  pattern IDs). No Docker and no network are needed: Compose semantics
  beyond structure — context and env-file resolution, `up` behaviour — are
  proven only in #32's docker tests
- selection through the generated service (no false orphan/unowned for
  `compose.yaml`, Resolve regenerating it when the ID changes) is tested in
  `internal/generated` (`TestComposeJoinsTheSelection`), with a fixture
  image generator standing in for #20 until it lands
