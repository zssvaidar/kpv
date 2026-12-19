# internal/prereq

The prerequisite check (#51): whether Docker is installed and its daemon
answers, whether Compose v2 is available, and whether `python3` and `node` are
present. Deploy (#32), the connectivity probe (#25), replay (#29), status
(#35) and pre-deploy validation (#36) call `Check(ctx) Report` in process
rather than running `docker` their own way. No route serves the report yet;
the route, its schema and the status view are #111.

- `Check` runs every probe on every call, with no cache, so a toolchain
  installed after the agent started is seen without a restart. Docker and
  then Compose run one after the other, beside `python3` and `node`. Compose is
  not run when there is no `docker` on `PATH`; it is run when the daemon is
  down, since `docker compose version` does not need it
- the report is four `Entry` values, in the order Docker, Compose, `python3`,
  `node`, each a `Tool`, a `Kind` and that kind's fixed sentence. Nothing a
  probe writes and no environment value reaches it, and the package logs
  nothing
- detection only: it never installs, upgrades or changes a toolchain
- it imports `internal/process` and nothing else in the agent, nor `os` or
  `path/filepath`; `internal/httpapi` and `internal/channel` do not import it
  (`source_test.go`). It is on `processImporters` in
  `internal/projectfs/boundary_test.go`

## Programs

From `internal/process/programs.go`, nothing else:

| Name                   | Runs                                      | Timeout | Passes through                                           |
| ---------------------- | ----------------------------------------- | ------- | -------------------------------------------------------- |
| `DockerInfo`           | `docker info --format {{.ServerVersion}}` | 5 s     | `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_CONTEXT` |
| `DockerComposeVersion` | `docker compose version`                  | 5 s     | `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_CONTEXT` |
| `Python3Version`       | `python3 --version`                       | 3 s     | nothing                                                  |
| `NodeVersion`          | `node --version`                          | 3 s     | nothing                                                  |

Each stdout cap is 4 KiB. Stdout is never read.

## Kinds and sentences

`DockerFailure(err)` exposes that same Docker mapping for another bounded
Docker CLI entry (#35's `compose ps`): a nil error is `available`, and a
failure maps by `process`'s kind and Docker's recognized stderr exactly as
the `DockerInfo` probe does. Deploy's runtime-status derivation uses it to
decide when `unknown` carries a reason.

The process outcome maps the same way for every tool: exit 0 is `available`,
`notFound` is `notInstalled`, `timedOut` and `canceled` (the caller's context
ended) are `timedOut`, `unsupported` (off unix, until #95) is `unsupported`.
An exit with a non-zero code is matched on its stderr, lower-cased, for
Docker and Compose only; anything not matched, and every other outcome
(`signaled`, `outputTooLarge`, `startFailed`), is `failed`, never
`available`.

| Tool      | Kind                | Sentence                                                   |
| --------- | ------------------- | ---------------------------------------------------------- |
| Docker    | `available`         | Docker is installed and its daemon is answering.           |
| Docker    | `notInstalled`      | Docker is not installed.                                   |
| Docker    | `daemonUnreachable` | Docker is installed but its daemon is not answering.       |
| Docker    | `permissionDenied`  | This user may not use Docker's socket.                     |
| Docker    | `timedOut`          | Docker did not answer in time.                             |
| Docker    | `unsupported`       | Checking Docker is not supported on this system.           |
| Docker    | `failed`            | Docker could not be checked.                               |
| Compose   | `available`         | Compose v2 is available.                                   |
| Compose   | `missing`           | Docker is installed but Compose v2 is not available.       |
| Compose   | `notInstalled`      | Compose is not installed, because Docker is not installed. |
| Compose   | `timedOut`          | Compose did not answer in time.                            |
| Compose   | `unsupported`       | Checking Compose is not supported on this system.          |
| Compose   | `failed`            | Compose could not be checked.                              |
| `python3` | `available`         | python3 is installed.                                      |
| `python3` | `notInstalled`      | python3 is not installed.                                  |
| `python3` | `timedOut`          | python3 did not answer in time.                            |
| `python3` | `unsupported`       | Checking python3 is not supported on this system.          |
| `python3` | `failed`            | python3 could not be checked.                              |
| `node`    | the same five       | the same, naming node                                      |

The recorded stderr matched (older CLIs, then Docker 28 and later):

- `daemonUnreachable`: `Cannot connect to the Docker daemon`, `failed to
connect to the docker API`
- `permissionDenied` (checked first): `permission denied while trying to
connect to the Docker daemon socket`, `... to the docker API`
- Compose `missing`: `'compose' is not a docker command`, `unknown command:
docker compose`

## Tests

The fakes (`fake_test.go`) are this test binary hard linked into a scratch
directory as `docker`, `python3` and `node`, with that directory as the whole
`PATH`; `TestMain` recognizes the name in `argv[0]`, reads what to do from
`behaviours.json` beside it and records each run's argv and environment. None
needs Docker, `python3` or `node`. The fake exits through `syscall.Exit`, since
under `-race` `os.Exit` waits a second per run.

`TestQAReport` prints the report for the machine, skipped unless
`KPV_QA_PREREQ` is set:

```sh
cd agent && KPV_QA_PREREQ=1 go test -count=1 -v -run '^TestQAReport$' ./internal/prereq
# all four notInstalled: build first, since go itself is not on an empty PATH
go test -c -o /tmp/prereq.test ./internal/prereq
mkdir -p /tmp/empty && PATH=/tmp/empty KPV_QA_PREREQ=1 /tmp/prereq.test -test.run '^TestQAReport$' -test.v
```
