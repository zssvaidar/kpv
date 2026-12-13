# internal/codegen/image

The runtime container image generator (#20): `New()` is the one
`codegen.Generator`, `Name()` `image`, pure and a function of the model's
`language` only (`python`, `typescript`, `go`; any other value is an error
and `codegen.Run` writes nothing). It emits exactly two files under
`generated/`, beside each pipeline's runtime generator (#17-#19): the
`Dockerfile` for the language and `Dockerfile.dockerignore`. Two pipelines
of one language differing in id, topics, steps or connections generate
byte-identical files — one Dockerfile per language; images built from
different pipelines differ only by the pipeline files copied in. The
generator imports from the agent only `internal/codegen`,
`internal/pipeline` and `internal/runtimecontract`, and no `os`,
`path/filepath` or `internal/projectfs` (`source_test.go`,
`agent/CLAUDE.md`): it emits text from embedded `*.tmpl` templates
(`text/template`, `embed`) and never reads the filesystem, so no
`Dockerfile` in the repo is picked up by a linter. It never emits
`kpv-manifest.json`. No other generator emits either file: a second emitter
is refused as `duplicate` through `Run`, with nothing written
(`TestDuplicateDockerfileEmitterIsRefusedThroughRun`).

Selection is the always-on factory `cmd/agent` wires into
`internal/generated` beside #21's compose generator: `[runtime generator
for the language, compose for the location, image]` to Preview and Resolve,
so after a run with that selection the preview shows no false orphan or
unowned for `Dockerfile`/`Dockerfile.dockerignore` (service-level tests with
the real generators in `internal/generated/generated_test.go`).

## The emitted files

| File                      | What it is                                                                               |
| ------------------------- | ---------------------------------------------------------------------------------------- |
| `Dockerfile`              | the language's multi-stage Dockerfile (below), one template per language                 |
| `Dockerfile.dockerignore` | BuildKit's per-Dockerfile ignore file for `-f generated/Dockerfile`, one shared template |

## Bases, user and start command

Every `FROM` names an image by exact tag plus `@sha256:` digest, never
`latest`. The language version in the tag is #89's, held by a test against
its source (`TestTagsAgreeWithLowestPythonNvmrcAndGoMod`): Python's tag
carries `runtimecontract.LowestPython`, Node's the major of `.nvmrc`, Go's
build stage the `go` directive of `agent/go.mod`. Pinned at build time from
the registry (2026-12-13; index digests):

| Role                 | Image                                                                                                  |
| -------------------- | ------------------------------------------------------------------------------------------------------ |
| Python (both stages) | `python:3.10.22-slim-bookworm@sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370` |
| Node (both stages)   | `node:24.22.1-bookworm-slim@sha256:be8204d4bd327363357f532187b752ff62759c31bedf98e9e18fc08c9cbd605c`   |
| Go build stage       | `golang:1.27.3-bookworm@sha256:dc0963f32053e4bc451d24d87e3892d42d01021b61f093e98eb95c0352bb84b0`       |
| Go final stage       | `debian:12.12-slim@sha256:d5d3f9c23164ea16f31852f95bd5959aad1c5e854332fe00f7b3a20fcc9f635c`            |

`USER 10001:10001` — a fixed numeric non-zero UID:GID — is the final stage's
user in every language. Copied files stay root-owned and world-readable, so
they are readable but not writable by that user. `CMD` is exec form (a JSON
array, no shell wrapper) running #89's start command, so the runtime is
PID 1 and receives SIGTERM directly: `["python3", "-m", "generated"]`,
`["node", "generated/main.ts"]`, and for Go `["/kpv-runtime"]`, the binary
the build stage built with `go build -C generated -o /out/kpv-runtime .`
(#89 explicitly allows the built-binary form instead of `go run`).

No `ARG`, `ENV` or `LABEL` names a `KPV_` variable or anything
credential-shaped, there is no `--mount=type=secret`, and no step copies
`.env` (the Dockerfile text holds none of those strings;
`TestNoCredentialBearingInstruction`).

## What each stage does

The pipeline directory is the build context, so `src/` (and any other
user file a custom-code path names) is reachable. Each build stage copies
the whole context to `/work` — the context already excludes the credential
file and installed trees through `Dockerfile.dockerignore` — and installs
only from the declared manifests, in the build stage only. The conditional
mechanism for the user's own manifest is a shell test on the copied tree:
install it only when it exists. The Dockerfile never creates, edits or
appends to a manifest and installs nothing a manifest does not declare
(`TestInstallsAreManifestDrivenOnlyInTheBuildStage` asserts the only install
commands are the manifest-driven forms, all in the build stage).

- Python: the build stage makes a virtual environment at `/opt/venv` and
  pip-installs (`--no-cache-dir`) `generated/requirements.txt`, then the
  user's root `requirements.txt` when it exists in the context. The final
  stage (the same Python base) copies in only that environment and the
  pipeline files (`COPY . /app`), puts the environment's `bin` first on
  `PATH` so `python3` is the venv interpreter, and sets
  `PYTHONDONTWRITEBYTECODE=1`. No pip cache reaches the final stage.
- TypeScript: the build stage runs `npm ci --prefix generated`, then a bare
  `npm ci` at the pipeline root when the user's `package-lock.json` exists
  in the context (the lockfile is `npm ci`'s input; a root `package.json`
  declaring only `"type": "module"`, as #89 describes, installs nothing),
  and ensures a root `node_modules` directory exists for the final copy.
  The final stage (the same Node base) copies in the pipeline files with
  `generated/node_modules` and the root `node_modules` from the build
  stage, so generated imports resolve under `generated/` and the user's
  imports under the pipeline root. No npm cache reaches the final stage.
- Go: the build stage runs
  `CGO_ENABLED=0 GOFLAGS=-mod=readonly go build -C generated -o /out/kpv-runtime -trimpath .`,
  so `generated/go.mod`/`go.sum` (and the user's `go.mod`/`go.sum` when
  `generated/go.work` joins the `kpv.local/user` module, which it does
  exactly when a step has Go custom code) are the only dependency sources,
  downloaded read-only in the build stage. The final stage is the slim
  Debian base — no Go toolchain — holding only the static binary
  (`/kpv-runtime`) and the CA bundle copied from the build stage for broker
  certificates; it also carries `id`, which the tests below use.

## Dockerfile.dockerignore

Beside the Dockerfile, so BuildKit honours it for
`-f generated/Dockerfile` with the pipeline directory as context; patterns
are relative to that root. Why each is there:

- `.env`, `.env.*` — the pipeline's credential file (#23) must never enter
  a build context or a layer.
- `.git`, `**/.git` — version-control data: not run by the image, and a
  context-size and leak risk.
- `node_modules`, `**/node_modules` — installed trees are installed in the
  build stage from the declared manifests; a host-installed tree in the
  context would bypass them.
- `.venv`, `**/.venv` — the same, for a host Python environment.
- `__pycache__`, `**/__pycache__` — host bytecode caches, stale by
  construction; the image's own are handled by the reproducibility
  exclusion below.
- `generated/kpv-manifest.json` — the tool's generation manifest, which
  the image does not run and which would only tie the image to a host-side
  bookkeeping file.

## Building and running

From the pipeline directory (the tag is #32's to choose; this slice chooses
no tag and no deployment wiring beyond this path and command):

```sh
docker build -f generated/Dockerfile -t <tag> .
docker run --rm --entrypoint id <tag>   # prints uid=10001 gid=10001
docker run --rm <tag>                   # no KPV_* set: exit 78 naming KPV_SOURCE_BOOTSTRAP_SERVERS
```

Checked 2026-12-13 with Docker 29.1.3 (client and server), BuildKit
v0.26.2 (buildx v0.23.0), by hand per language and then by
`docker_test.go` with `KPV_TEST_DOCKER` set (below). Recorded compressed
sizes (`docker image inspect --format '{{.Size}}'` of the test fixtures,
held by the test at +20%):

| Language   | Size      |
| ---------- | --------- |
| Python     | 171602415 |
| TypeScript | 265924920 |
| Go         | 89437677  |

Reproducibility: two `docker build --no-cache` runs of one context export
final filesystems whose sorted path/mode/owner/SHA-256 lists are identical,
excluding `**/__pycache__/**` and `*.pyc` — Python bytecode headers embed
the writing build's source timestamps, so they differ build to build while
every other file (6854 of 7917 in the Python check) is byte-identical.

## The tests

- `image_test.go` (always run, no Docker): the emitted set and name;
  byte-identity per language across models varying id, topics, steps and
  connections; the unknown-language error, through `Generate` and through
  `Run` with nothing written; through `pipeline.Parse` and `codegen.Run`
  beside the real runtime generator for one fixture per language —
  `written`, then `unchanged`, nothing outside `generated/` changed (the
  user's manifest included), plus every valid document in
  `schema/fixtures/pipelines.json` through `Parse` and `Run` with the image
  generator; the duplicate-`Dockerfile` refusal through `Run` with a fake
  second emitter, nothing written; and the text proofs: every `FROM` exact
  tag plus digest and never `latest`, tags agreeing with
  `runtimecontract.LowestPython`, `.nvmrc` and `agent/go.mod`, exec-form
  #89 `CMD` per language, no credential-bearing `ARG`/`ENV`/`LABEL`, secret
  mount or `.env` step, manifest-only installs in the build stage, the
  fixed numeric final-stage `USER`, and the required dockerignore patterns.
- `docker_test.go` (gated on `KPV_TEST_DOCKER`; with it unset the test
  skips naming the variable, and a missing `docker` or unreachable daemon
  skips naming that; registry pulls and dependency network are named in
  the skip and build errors; not wired into CI — #93 owns CI image tests):
  per language, generate runtime+image into a scratch pipeline with a
  custom-code step and `src/` file, write a known canary password into a
  root `.env`, build twice with `--no-cache` and compare the exported
  filesystems as above; `--entrypoint id` prints `uid=10001`; a no-variable
  start exits 78 logging `KPV_SOURCE_BOOTSTRAP_SERVERS` (past loading the
  custom code); the canary is in neither `docker save` output nor
  `docker history --no-trunc`; the size holds within +20% of the recorded
  value; the same fixture with its `src/` file missing exits 78 naming the
  step (`customCodeMissing`, `enrich`) for Python and TypeScript, and for
  Go fails the build naming the missing `kpv.local/user/src` package — the
  compile-time equivalent, stated as such; a bad declared dependency fails
  the build non-zero with no tagged image and output naming it (Python: a
  nonexistent pin in the user's `requirements.txt`; Go: `src/` importing
  `example.com/undeclared/pkg`); and a pipeline with no user dependency
  manifest builds (Python: custom code only, no root `requirements.txt`;
  TypeScript: custom code with the `"type": "module"` marker and no
  lockfile; Go: a plain pipeline with no custom code and no user module —
  Go custom code requires `go.mod` declaring `module kpv.local/user` by
  #89's table, joined to the runtime by `generated/go.work`).

Run once with the variable set, per language the outcome above:

```sh
cd agent && KPV_TEST_DOCKER=1 go test ./internal/codegen/image/ \
  -run TestDockerImagesBuildRunAndStayClean -count=1 -v
```

Unreachable here, named: broker behaviour of the built image (the
no-variable start proves startup and configuration only; a live message
through the image belongs to deploy #32/#68 end-to-end), multi-arch and
release publishing, and Compose rendering (#21, whose `generated/Dockerfile`
path and pipeline-directory context this slice fixes).
