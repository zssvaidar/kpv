kpv project guide

Read this page, then only the `CLAUDE.md` of the area your task touches.
Claude Code loads a nested `CLAUDE.md` by itself when you read a file under
its directory, so the area pages below arrive when you open the code.

Documents

- `_docs/process.md` - how work is organized
- `_docs/task-template.md` - the shape a task has once it is groomed
- `_docs/team/` - one file per role, read the one you are acting as
- `_docs/outdated/` - superseded documents, not current; take no facts from them
- Testing guidelines and a design system are not written yet (#52, #53)

Areas

- `schema/CLAUDE.md` - the JSON Schemas, everything generated from them, the
  shared fixtures
- `agent/CLAUDE.md` - the Go module: which package may import which, the
  module-wide bans, the startup lines
- `agent/internal/pipeline/CLAUDE.md` - parsing, validating and rendering a
  pipeline document
- `agent/internal/catalog/CLAUDE.md` - where a pipeline lives: the pipeline
  list, open, create, and reading and writing `pipeline.yaml`
- `agent/internal/connections/CLAUDE.md` - named Kafka connections: the
  record and its rules, the credential store, the reference check
- `agent/internal/sample/CLAUDE.md` - live-message sampling (#26): the
  agent-side franz-go sampler, its bounds, message fidelity and failure kinds
- `agent/internal/probe/CLAUDE.md` - the containerized connection check
  (#25, #45): the probe image, the outcome table, what may leave the
  container and what the agent reaches from the host
- `agent/internal/replay/CLAUDE.md` - the local replay engine (#29): messages
  run through built-in steps on this machine, with no broker contact
- `agent/internal/conflicts/CLAUDE.md` - graph/source conflict detection
  (#44): snapshots, reparse and compare, resolution, the apply gate
- `agent/internal/projectfs/CLAUDE.md` - the path guard and authorized project
  roots
- `agent/internal/workcopy/CLAUDE.md` - the managed working copy: staging the
  tool's own edits, review, apply, snapshots and restore (#43)
- `agent/internal/codegen/CLAUDE.md` - generating files into `generated/`, the
  manifest, and the boundary with the user's `src/`
- `agent/internal/generated/CLAUDE.md` - the preview/resolve service over
  codegen: which generator a pipeline's language selects, the per-file
  choices, and the `pipelineSha256` re-check (#70)
- `agent/internal/deploy/CLAUDE.md` - the deploy operation: the step order
  (prerequisites, environment, generate, up, cleanup), the compose
  process extension it runs through, what its report promises (the
  bounded redacted tail, redaction), its streaming bounds (coalescing,
  single flight, cancel, status query), and its docker and broker test
  commands (#32)
- `agent/internal/importer/CLAUDE.md` - the import service: the
  importable listing and detection, candidate choice, parsing and
  mapping an existing project read-only, and keeping its model nowhere
  between requests (#96, slice B)
- `agent/internal/codegen/python/CLAUDE.md` - the Python runtime generator:
  its templates, the emitted files, how its cases and end-to-end test run (#17)
- `agent/internal/codegen/compose/CLAUDE.md` - the Compose generator: the
  `ProjectName` naming algorithm and its inputs, the emitted `compose.yaml`
  shape, and what may and may not influence a byte (#21)
- `agent/internal/codegen/image/CLAUDE.md` - the runtime image generator:
  the per-language Dockerfile stages, pinned bases and user, the
  dockerignore rationale, and the docker-gated build checks (#20)
- `agent/internal/codegen/typescript/CLAUDE.md` - the TypeScript runtime
  generator: its templates, the emitted files, how its cases and end-to-end
  test run (#18)
- `agent/internal/codegen/golang/CLAUDE.md` - the Go runtime generator:
  its templates, the emitted files, how its cases, driver and end-to-end
  test run, and the offline build (#19)
- `agent/internal/codegen/casetest/CLAUDE.md` - the case runner the three
  runtime tests share: adaptation, the driver protocol, the comparison
- `agent/internal/runtimecontract/CLAUDE.md` - the contract the generated
  Python, TypeScript and Go runtimes share: the `KPV_` variables, exit codes,
  step semantics, custom code, logging, start commands, Kafka clients, the
  shared cases and the test broker
- `agent/internal/expression/CLAUDE.md` - the step expression and field path
  language: its grammar, the tree generators render, parse errors and limits,
  what an expression means, and the shared expression cases (#90)
- `agent/internal/secrets/CLAUDE.md` - the secret type, and the merged writes
  of `.env` and `.gitignore` at a pipeline root
- `agent/internal/connectionenv/CLAUDE.md` - the deploy-time environment
  mapping: a block's connection as the `KPV_` variables of the pipeline's
  `.env`, what it refuses and what it defers (#68)
- `agent/internal/gittrack/CLAUDE.md` - whether git tracks a pipeline's
  `.env`, read from the repository's index without running git (#73)
- `agent/internal/manifests/CLAUDE.md` - which dependency manifests a
  directory holds, the names they declare, and the recognized Kafka client
  table (#22)
- `agent/internal/detect/CLAUDE.md` - the languages a project directory
  holds and its ranked candidate entry points: the walk, its exclusions and
  limits, the import markers and the ranking (#41)
- `agent/internal/httpapi/CLAUDE.md` - the local HTTP API: token, origin,
  routes
- `agent/internal/channel/CLAUDE.md` - the WebSocket push channel
- `agent/internal/process/CLAUDE.md` - the one package that may start a
  process: the fixed program table, `Run` and its bounds
- `agent/internal/parser/CLAUDE.md` - the parser harness: sidecar and
  in-process transports, and the validation of the parser contract
- `agent/internal/pythonparser/CLAUDE.md` - the Python parser sidecar: its
  embedded script, the `confluent-kafka` patterns it recognizes, the regions
  and ranges it answers (#38)
- `agent/internal/tsparser/CLAUDE.md` - the TypeScript parser sidecar: its
  embedded script and generated `acorn` copy, the
  `@confluentinc/kafka-javascript` patterns it recognizes, the regions and
  ranges it answers (#39)
- `agent/internal/goparser/CLAUDE.md` - the in-process Go parser: the
  franz-go consumer-loop and produce patterns it recognizes, the Go Kafka
  clients it covers and names unsupported, its build-constraint and panic
  answers (#40)
- `agent/internal/mapping/CLAUDE.md` - mapping a parse result onto graph
  blocks: the stage configuration parsers emit, opaque blocks, ids and ranges
- `agent/internal/prereq/CLAUDE.md` - the prerequisite check: Docker, Compose,
  `python3` and `node`, their kinds, sentences and programs
- `packages/web/CLAUDE.md` - the web app, its one agent client, `pnpm dev`

The schema is the source of truth

What a pipeline is, and every shape the agent and the page exchange, is a
JSON Schema in `schema/`. Go and TypeScript are generated from it, so a model
change is a schema edit followed by `pnpm generate`. Never edit by hand
what `generatedPaths` in `scripts/check-generated.mjs` lists, apart from
`schema/` itself:

- `packages/schema/src/generated/`
- every `agent/internal/**/*models_gen.go` (`pipelines_models_gen.go`,
  `connections_models_gen.go` and `parser/models_gen.go` included)
- the `*.schema.json` copies under `agent/internal/`
- `agent/internal/tsparser/acorn.mjs`, acorn's distributed module at the
  version the root `package.json` pins, copied by the same script (#39)

`pnpm generate:check` (`scripts/check-generated.mjs`, run by CI) regenerates
and fails on any diff, which catches both a stale schema and a hand edit. It
asks `git status`, so it needs a git work tree: in a tarball copy, run
`pnpm generate` and diff against an untouched copy, or `git init` and commit
the copy first.

Commands

Root scripts in `package.json` are the single entry point; CI
(`.github/workflows/`) runs the same ones.

- `pnpm install` - install the TypeScript workspace (`@kpv/web`, `@kpv/schema`)
- `pnpm test` - Vitest for the workspace (`vitest.config.ts`), then
  `go test ./...`. `packages/web/dev/` tests build and start a real agent, so
  they need Go too
- `pnpm typecheck` - `tsc` at the root, each package's `typecheck`, `go vet`
- `pnpm lint` - ESLint, `prettier --check .`, golangci-lint (`.golangci.yml`).
  Prettier checks every Markdown file except `_docs/` and `@CLAUDE.md`
  (`.prettierignore`), so the area `CLAUDE.md` pages are formatted
- `pnpm build` - generate, `tsc` per package plus `vite build`, `go build`
- `pnpm generate`, `pnpm generate:check` - see above
- `pnpm format` - Prettier rewrites everything `pnpm lint` checks; in the
  main checkout it would also rewrite the user's untracked root `CLAUDE.md`,
  so run `pnpm exec prettier --write <your files>` there instead
- `pnpm dev` - start a fresh agent and the Vite dev server, print the URL to
  open (`packages/web/CLAUDE.md`)
- one TypeScript test file: `pnpm exec vitest run <path>`
- `cd agent && go test -race ./...` - CI does not run `-race`
  (`.github/workflows/ci.yml`), so run it yourself

The whole suite, which a commit and a QA verdict need, is `pnpm lint`,
`pnpm typecheck`, `pnpm test`, `pnpm build`, `pnpm generate:check` and
`cd agent && go test -race ./...`. In the main checkout `pnpm lint` exits 1 on
one file only: Prettier flags the user's untracked root `CLAUDE.md`, which is
local tool state and not repo content (`.prettierignore` names `@CLAUDE.md`,
not it). There, `pnpm exec prettier --check . '!CLAUDE.md'` plus `pnpm lint:ts`
and `pnpm lint:go` stand in for `pnpm lint`; a clean clone and CI run
`pnpm lint` as it is. This is known; a comment need not report it.
- one Go package: `cd agent && go test ./internal/<pkg>/ -run <TestName>`
- the security boundary suite alone (#46, `agent/CLAUDE.md`):
  `cd agent && go test ./cmd/agent -run '^TestSecurity' -count=1 -v`. It
  builds and starts the real agent binary, so it takes about 20 seconds
- the preservation suite alone (#47, `agent/cmd/agent/preservation_test.go`):
  `cd agent && go test ./cmd/agent -run '^TestPreservation' -count=1 -v`.
  Its import cases start the Python and TypeScript parsers, so it needs
  `python3` and the Node in `.nvmrc` on `PATH` and takes a few seconds; no
  docker, broker or network. CI runs it as the `Preservation suite` step
  beside the security step

The Go module is `agent/` (`github.com/zssvaidar/kpv/agent`), so plain `go`
commands run from there.

Versions are pinned once: Node in `.nvmrc` plus `engines`, pnpm in
`packageManager`, Go in the `go` directive of `agent/go.mod`. CI reads the
same files.
