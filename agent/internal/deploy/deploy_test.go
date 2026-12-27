// Deploy's orchestration, through its real surfaces with a fake docker
// on PATH: the real prereq probes, the real process template entry point
// (recording its exact argv), the real connectionenv write, the real
// codegen.Run, and the real compose generator — beside fixture runtime
// and image generators, where a deliberate tiny Dockerfile is the point
// (#20's real image generator is wired in cmd/agent and exercised by
// the broker e2e; see CLAUDE.md).
// The docker itself is the gated suite in docker_test.go. These tests
// set HOME and PATH for the whole process, so none of them is parallel.

package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	composepkg "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// fixtureRuntime emits one plain file, so a hand edit of it is a
// generation conflict a test can plant.
func fixtureRuntime() codegen.Generator {
	return codegen.GeneratorFunc("fixture-runtime", func(model *pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{{Path: "runtime.txt", Content: []byte("runtime for " + string(model.ID) + "\n")}}, nil
	})
}

// fixtureImage emits the two files #20's generator emits, with the
// Dockerfile text the test chose: beside the real compose generator in
// the always-on factory, in the shape cmd/agent wires the real pair.
func fixtureImage(dockerfile string) codegen.Generator {
	return codegen.GeneratorFunc("fixture-image", func(_ *pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{
			{Path: "Dockerfile", Content: []byte(dockerfile)},
			{Path: "Dockerfile.dockerignore", Content: []byte(".env\n")},
		}, nil
	})
}

const fakeDockerfile = "FROM fake\nCMD [\"sleep\", \"3600\"]\n"

type deployTree struct {
	home, root string
	pipe       string
	guard      *projectfs.Guard
	pipelines  *catalog.Catalog
	store      *connections.Store
	mapping    *connectionenv.Mapping
	deploy     *Store
	logs       *sourcetest.LockedBuffer
}

func newDeployTree(t *testing.T, dockerfile string) *deployTree {
	t.Helper()
	return newDeployTreeWith(t, fixtureRuntime(), fixtureImage(dockerfile))
}

func newDeployTreeWith(t *testing.T, runtime, image codegen.Generator) *deployTree {
	t.Helper()
	return newDeployTreeParsing(t, runtime, image, pythonparser.New(parser.Options{}))
}

// newDeployTreeParsing is newDeployTreeWith with the Python parser the
// test chose wired for validation.
func newDeployTreeParsing(t *testing.T, runtime, image codegen.Generator, python *parser.Parser) *deployTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &deployTree{home: filepath.Join(base, "home"), logs: &sourcetest.LockedBuffer{}}
	tree.root = filepath.Join(tree.home, "code")
	tree.pipe = filepath.Join(tree.root, "orders")
	if err := os.MkdirAll(tree.pipe, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tree.home)
	logger := slog.New(slog.NewTextHandler(tree.logs, nil))

	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, tree.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), logger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(tree.root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, logger)
	if err != nil {
		t.Fatal(err)
	}
	store := connections.Open(nil, nil, logger)
	mapping := connectionenv.New(store, secrets.New(guard, logger))
	tree.guard, tree.pipelines, tree.store, tree.mapping = guard, pipelines, store, mapping
	tree.deploy = newStoreParsing(t, pipelines, guard, mapping, logger, runtime, image, python)
	t.Cleanup(tree.deploy.Close)
	return tree
}

// newStore wires a Store the way the test's tree needs it; TestNewRefuses
// builds its own variants around the same pieces.
func newStore(t *testing.T, pipelines *catalog.Catalog, guard *projectfs.Guard, mapping *connectionenv.Mapping, logger *slog.Logger, runtime, image codegen.Generator) *Store {
	t.Helper()
	return newStoreParsing(t, pipelines, guard, mapping, logger, runtime, image, pythonparser.New(parser.Options{}))
}

// newStoreParsing is newStore with the Python parser the test chose.
func newStoreParsing(t *testing.T, pipelines *catalog.Catalog, guard *projectfs.Guard, mapping *connectionenv.Mapping, logger *slog.Logger, runtime, image codegen.Generator, python *parser.Parser) *Store {
	t.Helper()
	store, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: runtime},
	}, []LanguageParser{
		{Language: pipeline.LanguagePython, Parser: python},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{image, composepkg.NewFor(location.Root, location.Directory)}
	}, composepkg.ProjectName, mapping, logger)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func draftOf(fields map[string]any) connections.Draft {
	draft := connections.Draft{Document: map[string]any{}, Credentials: map[string]secrets.Secret{}}
	for key, value := range fields {
		if connections.IsCredential(key) {
			secret, problems := connections.Credential(key, value.(string))
			draft.Credentials[key] = secret
			draft.Problems = append(draft.Problems, problems...)
			continue
		}
		if list, ok := value.([]string); ok {
			items := make([]any, len(list))
			for i, item := range list {
				items[i] = item
			}
			value = items
		}
		draft.Document[key] = value
	}
	return draft
}

func (tree *deployTree) createConnection(t *testing.T, fields map[string]any) {
	t.Helper()
	if _, err := tree.store.Create(draftOf(fields)); err != nil {
		t.Fatalf("storing %v: %v", fields["name"], err)
	}
}

func (tree *deployTree) plaintextConnections(t *testing.T) {
	t.Helper()
	tree.createConnection(t, map[string]any{"name": "src-conn", "bootstrapServers": []string{"src-broker:9092"}, "securityProtocol": "PLAINTEXT"})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{"dst-broker:9092"}, "securityProtocol": "PLAINTEXT"})
}

func deployPipelineYAML(sourceConnection, destConnection string) string {
	return deployPipelineYAMLIn("docker", sourceConnection, destConnection)
}

// deployPipelineYAMLIn is deployPipelineYAML with the pipeline's
// networkMode, docker or host.
func deployPipelineYAMLIn(networkMode, sourceConnection, destConnection string) string {
	line := func(indent, connection string) string {
		if connection == "" {
			return ""
		}
		return indent + "connection: " + connection + "\n"
	}
	return "id: orders\nlanguage: python\n" +
		"source:\n  id: source\n  type: kafkaSource\n  topic: orders.in\n" + line("  ", sourceConnection) +
		"destination:\n  id: destination\n  type: kafkaDestination\n  topic: orders.out\n" + line("  ", destConnection) +
		"runtimeConfiguration:\n  networkMode: " + networkMode + "\n"
}

func (tree *deployTree) writePipeline(t *testing.T, sourceConnection, destConnection string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(deployPipelineYAML(sourceConnection, destConnection)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) location() catalog.Location {
	return catalog.Location{Root: tree.root, Directory: "orders"}
}

func (tree *deployTree) project() string {
	return composepkg.ProjectName(tree.root, "orders", "orders")
}

// fakeDockerOnPath writes the stand-in docker into a scratch bin and
// puts that bin first on PATH (the real system dirs follow, for the
// script's own cat/sleep). The stand-in records every call's argv to
// $HOME/docker-calls, answers the prereq probes, and behaves by the mode
// in $HOME/fake-mode: ok (default), fail, echoenv (cat the .env it runs
// beside), echopem (cat $HOME/pem-canary), sleep (30s), faildown (down fails), faildownup (up and down
// both fail), sleepdown (down sleeps 30s), echoenvdown (down cats the
// .env it runs beside, then succeeds), straddle (up writes MaxStderr-10 padding bytes and then
// $HOME/straddle-canary to stderr, then fails), straddledown (up fails
// plainly and down does the straddle), and for #35's compose ps:
// psdaemon/pspermission/psfail (ps fails with a recognized daemon,
// permission or generic error), prereqdaemon/allfail (ps fails generically
// and the prereq probes report Docker daemonUnreachable/failed). A ps
// success prints $HOME/fake-ps when present, empty otherwise. A
// `compose ... logs` call is the #34 follower: it prints $HOME/logs-lines
// when that file exists, then sleeps (hold, default) or exits 0/1
// according to $HOME/fake-logs-mode (exit, fail; hold otherwise). A
// `network rm -f <name>` (#45) exits 0, or fails with planted text on
// stderr in mode failnetwork.
func (tree *deployTree) fakeDockerOnPath(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"$HOME/docker-calls\"\n" +
		"mode=ok; if [ -f \"$HOME/fake-mode\" ]; then read mode < \"$HOME/fake-mode\"; fi\n" +
		"if [ \"$1\" = info ]; then\n" +
		"  if [ \"$mode\" = allfail ]; then echo 'info failed: planted' >&2; exit 1; fi\n" +
		"  if [ \"$mode\" = prereqdaemon ]; then echo 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock.' >&2; exit 1; fi\n" +
		"  echo 29.0; exit 0;\n" +
		"fi\n" +
		"if [ \"$1 $2\" = 'compose version' ]; then\n" +
		"  if [ \"$mode\" = allfail ] || [ \"$mode\" = prereqdaemon ]; then echo 'compose version failed: planted' >&2; exit 1; fi\n" +
		"  echo 'Docker Compose version v5.0'; exit 0;\n" +
		"fi\n" +
		"case \"$*\" in\n" +
		"  *' ps -a --format json'*)\n" +
		"    case \"$mode\" in\n" +
		"      psdaemon) echo 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock.' >&2; exit 1;;\n" +
		"      pspermission) echo 'permission denied while trying to connect to the docker daemon socket at unix:///var/run/docker.sock' >&2; exit 1;;\n" +
		"      psfail|allfail|prereqdaemon) echo 'compose ps failed: planted' >&2; exit 1;;\n" +
		"    esac\n" +
		"    if [ -f \"$HOME/fake-ps\" ]; then cat \"$HOME/fake-ps\"; fi\n" +
		"    exit 0;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  'network rm -f '*)\n" +
		"    if [ \"$mode\" = failnetwork ]; then echo 'network failed: planted-network-boom' >&2; exit 1; fi\n" +
		"    exit 0;;\n" +
		"  *' logs '*)\n" +
		"    if [ -f \"$HOME/logs-lines\" ]; then cat \"$HOME/logs-lines\"; fi\n" +
		"    lm=hold; if [ -f \"$HOME/fake-logs-mode\" ]; then read lm < \"$HOME/fake-logs-mode\"; fi\n" +
		"    case \"$lm\" in\n" +
		"      exit) exit 0;;\n" +
		"      fail) echo 'planted-logs-fail' >&2; exit 1;;\n" +
		"      *) sleep 30; exit 0;;\n" +
		"    esac;;\n" +
		"  *' up -d --build'*) up=1;;\n" +
		"  *' down'*) up=0;;\n" +
		"  *) echo \"unexpected docker argv: $*\" >&2; exit 9;;\n" +
		"esac\n" +
		"if [ \"$up\" = 1 ]; then\n" +
		"  if [ \"$mode\" = fail ] || [ \"$mode\" = faildownup ] || [ \"$mode\" = straddledown ]; then echo 'build failed: planted-boom' >&2; exit 1; fi\n" +
		"  if [ \"$mode\" = straddle ]; then head -c 65526 /dev/zero | tr '\\0' 'x' >&2; cat \"$HOME/straddle-canary\" >&2; exit 1; fi\n" +
		"  if [ \"$mode\" = echoenv ]; then cat .env; fi\n" +
		"  if [ \"$mode\" = echopem ]; then cat \"$HOME/pem-canary\"; fi\n" +
		"  if [ \"$mode\" = burst ]; then i=0; while [ $i -lt 500 ]; do echo \"burst-$i\"; i=$((i+1)); done; echo fake-up-ok; exit 0; fi\n" +
		"  if [ \"$mode\" = longline ]; then printf '%s' \"$(cat \"$HOME/straddle-canary\")\"; head -c 3000 /dev/zero | tr '\\0' 'x'; printf '\\nlongline-ok\\n'; exit 0; fi\n" +
		"  if [ \"$mode\" = sleep ]; then sleep 30; fi\n" +
		"  echo fake-up-ok; exit 0\n" +
		"fi\n" +
		"if [ \"$mode\" = faildown ] || [ \"$mode\" = faildownup ]; then echo 'down failed: planted-down-boom' >&2; exit 1; fi\n" +
		"if [ \"$mode\" = straddledown ]; then head -c 65526 /dev/zero | tr '\\0' 'x' >&2; cat \"$HOME/straddle-canary\" >&2; exit 1; fi\n" +
		"if [ \"$mode\" = sleepdown ]; then sleep 30; fi\n" +
		"if [ \"$mode\" = echoenvdown ]; then cat .env; fi\n" +
		"echo fake-down-ok; exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/local/bin:/usr/bin:/bin")
}

func (tree *deployTree) dockerCalls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(tree.home, "docker-calls"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (tree *deployTree) setMode(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.home, "fake-mode"), []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) clearCalls(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.home, "docker-calls"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// setPs sets the fake docker's compose ps stdout. It writes a sibling and
// renames, so a running derivation tick reads either the old or the new
// document, never a truncated one.
func (tree *deployTree) setPs(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(tree.home, "fake-ps")
	temp := filepath.Join(tree.home, "fake-ps.tmp")
	if err := os.WriteFile(temp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, path); err != nil {
		t.Fatal(err)
	}
}

func stepOf(t *testing.T, report *Report, name StepName) Step {
	t.Helper()
	for _, step := range report.Steps {
		if step.Step == name {
			return step
		}
	}
	t.Fatalf("no %s step in %+v", name, report.Steps)
	return Step{}
}

// sameSnapshot compares two sourcetest.Snapshot trees: the
// tree-equality the missing/prerequisite cases are held to.
func sameSnapshot(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s changed the tree:\nbefore %v\nafter %v", what, keysOf(before), keysOf(after))
	}
	for path, text := range before {
		if after[path] != text {
			t.Fatalf("%s changed %s:\nbefore %q\nafter %q", what, path, text, after[path])
		}
	}
}

func keysOf(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestDeployHappyPathWithFakeDocker(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	if err := os.WriteFile(filepath.Join(tree.pipe, ".env"), []byte("USER_LINE=keepme\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		step   StepName
		status StepStatus
	}{
		{StepPrerequisites, StatusOK}, {StepValidation, StatusOK}, {StepEnvironment, StatusOK},
		{StepGenerate, StatusOK}, {StepUp, StatusOK}, {StepCleanup, StatusSkipped},
	} {
		if got := stepOf(t, report, want.step); got.Status != want.status {
			t.Errorf("%s is %s, want %s (report %+v)", want.step, got.Status, want.status, report.Steps)
		}
	}
	if report.Problem != nil {
		t.Errorf("a clean deploy carries a problem: %+v", report.Problem)
	}
	if report.Findings == nil || len(report.Findings) != 0 {
		t.Errorf("a clean deploy's findings are %+v, want an empty list", report.Findings)
	}
	if up := stepOf(t, report, StepUp); !strings.Contains(up.Output, "fake-up-ok") {
		t.Errorf("the up step's output is %q, want the fake's stdout", up.Output)
	}
	// The environment: the user's line stands, the marker block holds
	// both sides' variables.
	envText := readFile(t, filepath.Join(tree.pipe, ".env"))
	for _, want := range []string{
		"USER_LINE=keepme",
		"KPV_SOURCE_BOOTSTRAP_SERVERS=\"src-broker:9092\"",
		"KPV_DESTINATION_BOOTSTRAP_SERVERS=\"dst-broker:9092\"",
		"# >>> kpv managed block",
	} {
		if !strings.Contains(envText, want) {
			t.Errorf(".env does not hold %q:\n%s", want, envText)
		}
	}
	// Generation: runtime fixture, image fixture, and the real compose
	// file naming this pipeline's project.
	for _, path := range []string{"runtime.txt", "Dockerfile", "Dockerfile.dockerignore", "compose.yaml"} {
		if _, err := os.Lstat(filepath.Join(tree.pipe, "generated", path)); err != nil {
			t.Errorf("generated/%s missing: %v", path, err)
		}
	}
	composeText := readFile(t, filepath.Join(tree.pipe, "generated", "compose.yaml"))
	if !strings.Contains(composeText, "name: "+tree.project()) {
		t.Errorf("compose.yaml does not name the project:\n%s", composeText)
	}
	// The one docker invocation that matters, with the validated slot
	// filled by the namer and nothing else: probes first, then up.
	calls := tree.dockerCalls(t)
	wantUp := "compose -f generated/compose.yaml -p " + tree.project() + " up -d --build"
	if !strings.Contains(calls, wantUp) {
		t.Errorf("docker calls do not hold %q:\n%s", wantUp, calls)
	}
	if strings.Count(calls, " up -d --build") != 1 {
		t.Errorf("up ran %d times:\n%s", strings.Count(calls, " up -d --build"), calls)
	}
}

func TestDeployBuildFailureReportsAndCleansUp(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "fail")
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	up := stepOf(t, report, StepUp)
	if up.Status != StatusFailed || !strings.Contains(up.Output, "planted-boom") {
		t.Errorf("up is %+v, want failed with the planted build output", up)
	}
	if got := stepOf(t, report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok (the down ran)", got.Status)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed || report.Problem.ProcessKind != "exited" {
		t.Errorf("problem is %+v, want upFailed/exited", report.Problem)
	}
	calls := tree.dockerCalls(t)
	wantDown := "compose -f generated/compose.yaml -p " + tree.project() + " down"
	if !strings.Contains(calls, wantDown) {
		t.Errorf("no cleanup down with the same project:\n%s", calls)
	}
}

func TestDeployWithNoDockerAnswersPrerequisitesAndWritesNothing(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	// A PATH with no docker in it: the real missing-Docker condition,
	// reached through the real prereq probes.
	t.Setenv("PATH", t.TempDir())
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	before := sourcetest.Snapshot(t, tree.pipe)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if report != nil {
		t.Fatalf("a prerequisites refusal answered a report: %+v", report)
	}
	var fault *Error
	if !errors.As(err, &fault) || fault.Kind != KindPrerequisites {
		t.Fatalf("err is %v, want kind prerequisites", err)
	}
	if len(fault.Sentences) != 2 ||
		fault.Sentences[0] != "Docker is not installed." ||
		fault.Sentences[1] != "Compose is not installed, because Docker is not installed." {
		t.Errorf("sentences are %q, want Docker's then Compose's", fault.Sentences)
	}
	sameSnapshot(t, "a prerequisites refusal", before, sourcetest.Snapshot(t, tree.pipe))
	if _, err := os.Lstat(filepath.Join(tree.pipe, ".env")); !os.IsNotExist(err) {
		t.Error("a prerequisites refusal wrote a .env")
	}
	if _, err := os.Lstat(filepath.Join(tree.pipe, "generated")); !os.IsNotExist(err) {
		t.Error("a prerequisites refusal generated files")
	}
}

func TestDeployValidationBlocksBeforeWriting(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	blocked := deployPipelineYAML("src-conn", "dst-conn") + `processingSteps:
  - id: enrich
    type: customCode
    configuration:
      entrypoint: enrich
`
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(blocked), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, tree.pipe)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		step   StepName
		status StepStatus
	}{
		{StepPrerequisites, StatusOK},
		{StepValidation, StatusFailed},
		{StepEnvironment, StatusSkipped},
		{StepGenerate, StatusSkipped},
		{StepUp, StatusSkipped},
		{StepCleanup, StatusSkipped},
	} {
		if got := report.Steps[i]; got.Step != want.step || got.Status != want.status {
			t.Errorf("step %d is %+v, want %s %s", i, got, want.step, want.status)
		}
	}
	if report.Problem == nil || report.Problem.Kind != ProblemValidationFailed {
		t.Errorf("problem is %+v, want validationFailed", report.Problem)
	}
	if len(report.Findings) != 1 {
		t.Fatalf("findings are %+v, want one requiredConfig error for enrich", report.Findings)
	}
	finding := report.Findings[0]
	if finding.Level != "error" || finding.Kind != "requiredConfig" ||
		finding.BlockID == nil || *finding.BlockID != "enrich" ||
		finding.Message != "this custom-code step names no custom code file" {
		t.Errorf("finding is %+v, want the fixed requiredConfig error on enrich", finding)
	}
	sameSnapshot(t, "a validation failure", before, sourcetest.Snapshot(t, tree.pipe))
	if _, err := os.Lstat(filepath.Join(tree.pipe, ".env")); !os.IsNotExist(err) {
		t.Error("a validation failure wrote a .env")
	}
	if _, err := os.Lstat(filepath.Join(tree.pipe, "generated")); !os.IsNotExist(err) {
		t.Error("a validation failure generated files")
	}
	calls := tree.dockerCalls(t)
	if len(calls) == 0 {
		t.Error("no prerequisite probe ran before validation")
	}
	if strings.Contains(calls, "compose -f") || strings.Contains(calls, " up ") {
		t.Errorf("a validation failure ran compose:\n%s", calls)
	}

	// The validation failure released the single-flight slot: the same
	// deploy runs again and stops at validation again, not busy.
	again, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatalf("a second blocked deploy answered %v, want a validation report not busy", err)
	}
	if again.Problem == nil || again.Problem.Kind != ProblemValidationFailed {
		t.Errorf("a second blocked deploy answered %+v, want validationFailed", again)
	}
}

// appendUserLine adds a line of the user's own to the pipeline's .env,
// outside the kpv block, creating the file with mode 0600 when there is
// none.
func appendUserLine(t *testing.T, pipe, line string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(pipe, ".env"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// A user line on a name the kpv block owns needs the .env, so it is
// still the environment step's refusal: validation passes.
func TestDeployEnvRefusalStopsBeforeGeneration(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	appendUserLine(t, tree.pipe, "KPV_SOURCE_BOOTSTRAP_SERVERS=mine")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(t, report, StepEnvironment); got.Status != StatusFailed {
		t.Errorf("environment is %s, want failed (%+v)", got.Status, report.Steps)
	}
	for _, step := range []StepName{StepGenerate, StepUp, StepCleanup} {
		if got := stepOf(t, report, step); got.Status != StatusSkipped {
			t.Errorf("%s is %s, want skipped", step, got.Status)
		}
	}
	if got := stepOf(t, report, StepValidation); got.Status != StatusOK || len(report.Findings) != 0 {
		t.Errorf("validation is %s with %+v, want ok with no finding", got.Status, report.Findings)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemEnvironmentRefused ||
		report.Problem.Variable != "KPV_SOURCE_BOOTSTRAP_SERVERS" ||
		report.Problem.BlockID != "source" || report.Problem.Connection != "src-conn" {
		t.Errorf("problem is %+v, want environmentRefused naming the variable, block and connection", report.Problem)
	}
	if _, err := os.Lstat(filepath.Join(tree.pipe, "generated")); !os.IsNotExist(err) {
		t.Error("an env refusal generated files")
	}
	if strings.Contains(tree.dockerCalls(t), " up ") {
		t.Errorf("an env refusal built something:\n%s", tree.dockerCalls(t))
	}
}

func TestDeployConflictsStopAtGenerateAndTheEnvStands(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	// Hand-edit a generated file, then deploy again.
	generatedPath := filepath.Join(tree.pipe, "generated", "runtime.txt")
	if err := os.WriteFile(generatedPath, []byte("my hand edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree.clearCalls(t)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(t, report, StepGenerate); got.Status != StatusFailed {
		t.Errorf("generate is %s, want failed", got.Status)
	}
	if got := stepOf(t, report, StepEnvironment); got.Status != StatusOK {
		t.Errorf("environment is %s, want ok (its write stands)", got.Status)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemConflicts ||
		len(report.Problem.Paths) != 1 || report.Problem.Paths[0] != "runtime.txt" {
		t.Errorf("problem is %+v, want conflicts listing runtime.txt", report.Problem)
	}
	if strings.Contains(tree.dockerCalls(t), " up ") {
		t.Errorf("a conflicted deploy built something:\n%s", tree.dockerCalls(t))
	}
	if readFile(t, generatedPath) != "my hand edit\n" {
		t.Error("the hand-edited file was overwritten")
	}
	if _, err := os.Lstat(filepath.Join(tree.pipe, ".env")); err != nil {
		t.Errorf("the .env write from the environment step does not stand: %v", err)
	}
}

func TestDeployRedactsCredentialsFromCapturedOutput(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "echoenv")
	const canary = "canary-password-9f27d1"
	tree.createConnection(t, map[string]any{
		"name": "src-conn", "bootstrapServers": []string{"src-broker:9092"},
		"securityProtocol": "SASL_PLAINTEXT", "saslMechanism": "PLAIN",
		"saslUsername": "orders-writer", "saslPassword": canary,
	})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{"dst-broker:9092"}, "securityProtocol": "PLAINTEXT"})
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), canary) {
		t.Errorf("the report carries the password:\n%s", encoded)
	}
	if strings.Contains(tree.logs.String(), canary) {
		t.Errorf("a log line carries the password:\n%s", tree.logs.String())
	}
	if up := stepOf(t, report, StepUp); !strings.Contains(up.Output, "[redacted]") {
		t.Errorf("the up output was not redacted: %q", up.Output)
	}
	// And the password reached the .env the build echoes: the redaction
	// above is what stands between it and the answer.
	if envText := readFile(t, filepath.Join(tree.pipe, ".env")); !strings.Contains(envText, canary) {
		t.Fatalf("the .env does not hold the password, so the echo proved nothing:\n%s", envText)
	}
}

// writeStraddleCanary plants the credential the fake's straddle modes
// write to stderr just past the retained-stderr cut, with no trailing
// newline: the file the fake cats to stderr in those modes.
func (tree *deployTree) writeStraddleCanary(t *testing.T, canary string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.home, "straddle-canary"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
}

func saslTree(t *testing.T, canary string) *deployTree {
	t.Helper()
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.createConnection(t, map[string]any{
		"name": "src-conn", "bootstrapServers": []string{"src-broker:9092"},
		"securityProtocol": "SASL_PLAINTEXT", "saslMechanism": "PLAIN",
		"saslUsername": "orders-writer", "saslPassword": canary,
	})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{"dst-broker:9092"}, "securityProtocol": "PLAINTEXT"})
	tree.writePipeline(t, "src-conn", "dst-conn")
	return tree
}

// B1: a credential straddling the 64 KiB retained-stderr cut must not
// leave even its leading bytes in the report. The fake writes
// MaxStderr-10 padding bytes then the whole canary to stderr and
// fails, so the retained stderr ends with the canary's first 10 bytes
// — a prefix whole-value redaction cannot match.
func TestDeployRedactsCredentialStraddlingTheRetainedStderrCut(t *testing.T) {
	const canary = "s3cr3t-canary-5f1a9c8d7e"
	tree := saslTree(t, canary)
	tree.setMode(t, "straddle")
	tree.writeStraddleCanary(t, canary)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	// The credential really was the resolved one: Apply wrote it to
	// the .env the build could echo.
	if envText := readFile(t, filepath.Join(tree.pipe, ".env")); !strings.Contains(envText, canary) {
		t.Fatalf("the .env does not hold the password, so the straddle proved nothing:\n%s", envText)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{canary, canary[:10]} {
		if strings.Contains(string(encoded), leak) {
			t.Errorf("the report carries %q of the credential", leak)
		}
		if strings.Contains(tree.logs.String(), leak) {
			t.Errorf("a log line carries %q of the credential", leak)
		}
	}
	if up := stepOf(t, report, StepUp); up.Status != StatusFailed {
		t.Errorf("up is %s, want failed (%+v)", up.Status, report.Steps)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed {
		t.Errorf("problem is %+v, want upFailed", report.Problem)
	}
}

// The same straddle against the cleanup-down output path: the down's
// retained stderr is cut at the same bound and its output goes through
// the same combined+Redact assembly, so no prefix may survive there
// either, and the cleanup's failure must not mask the up's problem.
func TestDeployCleanupRedactsCredentialStraddlingTheRetainedStderrCut(t *testing.T) {
	const canary = "s3cr3t-canary-5f1a9c8d7e"
	tree := saslTree(t, canary)
	tree.setMode(t, "straddledown")
	tree.writeStraddleCanary(t, canary)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if envText := readFile(t, filepath.Join(tree.pipe, ".env")); !strings.Contains(envText, canary) {
		t.Fatalf("the .env does not hold the password, so the straddle proved nothing:\n%s", envText)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{canary, canary[:10]} {
		if strings.Contains(string(encoded), leak) {
			t.Errorf("the report carries %q of the credential", leak)
		}
		if strings.Contains(tree.logs.String(), leak) {
			t.Errorf("a log line carries %q of the credential", leak)
		}
	}
	cleanup := stepOf(t, report, StepCleanup)
	if cleanup.Status != StatusFailed {
		t.Errorf("cleanup is %s, want failed (the down ran and failed)", cleanup.Status)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed || report.Problem.ProcessKind != "exited" {
		t.Errorf("problem is %+v, want the up's upFailed/exited unmasked by the cleanup", report.Problem)
	}
}

// N4: a cleanup down that itself fails is the cleanup step's failed
// status only — the up's problem remains the answer's reason.
func TestDeployCleanupFailureKeepsTheUpProblem(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "faildownup")
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	up := stepOf(t, report, StepUp)
	if up.Status != StatusFailed || !strings.Contains(up.Output, "planted-boom") {
		t.Errorf("up is %+v, want failed with the planted build output", up)
	}
	cleanup := stepOf(t, report, StepCleanup)
	if cleanup.Status != StatusFailed {
		t.Errorf("cleanup is %s, want failed (the down ran and failed)", cleanup.Status)
	}
	if !strings.Contains(cleanup.Output, "planted-down-boom") {
		t.Errorf("the cleanup output is %q, want the down's planted failure", cleanup.Output)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed || report.Problem.ProcessKind != "exited" {
		t.Errorf("problem is %+v, want the up's upFailed/exited, nothing masked by the cleanup failure", report.Problem)
	}
}

func TestDeployCancelMidUpCleansUp(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "sleep")
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var report *Report
	var err error
	go func() {
		report, err = tree.deploy.Deploy(ctx, tree.location())
		close(done)
	}()
	// Cancel once the up is actually running (the fake recorded it).
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(tree.dockerCalls(t), " up -d --build") {
		if time.Now().After(deadline) {
			t.Fatalf("the up never started; calls:\n%s", tree.dockerCalls(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Deploy did not return after the cancel")
	}
	if err != nil {
		t.Fatalf("a canceled deploy answered an error, want its report: %v", err)
	}
	up := stepOf(t, report, StepUp)
	if up.Status != StatusFailed {
		t.Errorf("up is %s, want failed", up.Status)
	}
	if report.Problem == nil || report.Problem.ProcessKind != "canceled" {
		t.Errorf("problem is %+v, want upFailed/canceled", report.Problem)
	}
	if got := stepOf(t, report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok: the down ran under a fresh context after the cancel (%+v)", got.Status, report.Steps)
	}
	if !strings.Contains(tree.dockerCalls(t), " down") {
		t.Errorf("no cleanup down after the cancel:\n%s", tree.dockerCalls(t))
	}
}

func TestDeployUnavailableLanguageWritesNothing(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	yaml := strings.Replace(deployPipelineYAML("", ""), "language: python", "language: typescript", 1)
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, tree.pipe)
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if report != nil {
		t.Fatalf("an unavailable language answered a report: %+v", report)
	}
	if KindOf(err) != KindUnavailable {
		t.Fatalf("err kind is %s (%v), want unavailable", KindOf(err), err)
	}
	sameSnapshot(t, "an unavailable deploy", before, sourcetest.Snapshot(t, tree.pipe))
}

func TestDeployTwiceRunsUpTwiceWithTheSameProject(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	for i := 0; i < 2; i++ {
		report, err := tree.deploy.Deploy(context.Background(), tree.location())
		if err != nil {
			t.Fatal(err)
		}
		if got := stepOf(t, report, StepUp); got.Status != StatusOK {
			t.Fatalf("deploy %d: up is %s (%+v)", i+1, got.Status, report.Steps)
		}
	}
	calls := tree.dockerCalls(t)
	if n := strings.Count(calls, "compose -f generated/compose.yaml -p "+tree.project()+" up -d --build"); n != 2 {
		t.Errorf("the same project came up %d times, want 2:\n%s", n, calls)
	}
}

func TestNewRefusesBadWiring(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	pairs := []LanguageGenerator{{Language: pipeline.LanguagePython, Generator: fixtureRuntime()}}
	python := pythonparser.New(parser.Options{})
	parsers := []LanguageParser{{Language: pipeline.LanguagePython, Parser: python}}
	factory := func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{composepkg.NewFor(location.Root, location.Directory)}
	}
	cases := []struct {
		name string
		make func() (*Store, error)
	}{
		{"nil catalog", func() (*Store, error) {
			return New(nil, tree.guard, pairs, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"nil guard", func() (*Store, error) {
			return New(tree.pipelines, nil, pairs, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"no pairs", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, nil, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"nil generator", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, []LanguageGenerator{{Language: pipeline.LanguagePython}}, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"empty language", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, []LanguageGenerator{{Generator: fixtureRuntime()}}, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"duplicate language", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, []LanguageGenerator{pairs[0], pairs[0]}, parsers, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"nil factory", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, parsers, nil, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"nil namer", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, parsers, factory, nil, tree.mapping, nil)
		}},
		{"nil parser", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, []LanguageParser{{Language: pipeline.LanguagePython}}, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"empty parser language", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, []LanguageParser{{Parser: python}, parsers[0]}, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"duplicate parser language", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, []LanguageParser{parsers[0], parsers[0]}, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"a generator without a parser", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, []LanguageParser{{Language: pipeline.LanguageGo, Parser: python}}, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"no parsers", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, nil, factory, composepkg.ProjectName, tree.mapping, nil)
		}},
		{"nil mapping", func() (*Store, error) {
			return New(tree.pipelines, tree.guard, pairs, parsers, factory, composepkg.ProjectName, nil, nil)
		}},
	}
	for _, c := range cases {
		if store, err := c.make(); store != nil || KindOf(err) != KindInvalid {
			t.Errorf("%s: New answered (%v, %v), want (nil, invalid)", c.name, store, err)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// customCodeSteps is a processingSteps list of one custom-code step per
// id, each naming the file of the same index.
func customCodeSteps(ids, paths []string) string {
	out := "processingSteps:\n"
	for i, id := range ids {
		out += "  - id: " + id + "\n    type: customCode\n    configuration:\n      entrypoint: run\n" +
			"    customCode:\n      path: " + paths[i] + "\n"
	}
	return out
}

func (tree *deployTree) writeSource(t *testing.T, path, text string) {
	t.Helper()
	full := filepath.Join(tree.pipe, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A cancel while validation parses: the parser that waits for its
// context makes the file a syntaxUnchecked warning, so validation is ok,
// and the run stops at the environment step before the .env is written,
// with no compose call. The parser signals that it has started, so the
// cancel lands inside it without a sleep.
func TestACancelDuringValidationStopsBeforeTheEnvironment(t *testing.T) {
	for _, operation := range []Operation{OperationDeploy, OperationRecreate} {
		t.Run(string(operation), func(t *testing.T) {
			started := make(chan struct{})
			var once sync.Once
			waiting := parser.InProcess(func(ctx context.Context, _ []byte) ([]byte, error) {
				once.Do(func() { close(started) })
				<-ctx.Done()
				return nil, ctx.Err()
			}, parser.Options{})
			tree := newDeployTreeParsing(t, fixtureRuntime(), fixtureImage(fakeDockerfile), waiting)
			tree.fakeDockerOnPath(t)
			tree.plaintextConnections(t)
			tree.writeSource(t, "src/enrich.py", "def run(message):\n    return message\n")
			yaml := deployPipelineYAML("src-conn", "dst-conn") + customCodeSteps([]string{"enrich"}, []string{"src/enrich.py"})
			if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			before := sourcetest.Snapshot(t, tree.pipe)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			var report *Report
			var err error
			go func() {
				defer close(done)
				if operation == OperationRecreate {
					report, err = tree.deploy.Recreate(ctx, tree.location())
				} else {
					report, err = tree.deploy.Deploy(ctx, tree.location())
				}
			}()
			select {
			case <-started:
			case <-done:
				t.Fatalf("the %s returned before the parser started: %+v, %v", operation, report, err)
			}
			cancel()
			<-done
			if err != nil {
				t.Fatalf("a canceled %s answered an error, want its report: %v", operation, err)
			}
			if got := stepOf(t, report, StepValidation); got.Status != StatusOK {
				t.Errorf("validation is %s, want ok (%+v)", got.Status, report.Steps)
			}
			if got := stepOf(t, report, StepEnvironment); got.Status != StatusFailed {
				t.Errorf("environment is %s, want failed (%+v)", got.Status, report.Steps)
			}
			after := false
			for _, step := range report.Steps {
				if after && step.Status != StatusSkipped {
					t.Errorf("%s is %s after the environment, want skipped", step.Step, step.Status)
				}
				after = after || step.Step == StepEnvironment
			}
			if len(report.Findings) != 1 || report.Findings[0].Level != "warning" ||
				report.Findings[0].Kind != "syntaxUnchecked" ||
				report.Findings[0].BlockID == nil || *report.Findings[0].BlockID != "enrich" {
				t.Errorf("findings are %+v, want one syntaxUnchecked warning on enrich", report.Findings)
			}
			if p := report.Problem; p == nil || p.Kind != ProblemEnvironmentRefused || p.Paths != nil || p.Generator != "" ||
				p.Variable != "" || p.BlockID != "" || p.Connection != "" || p.ProcessKind != "" {
				t.Errorf("problem is %+v, want environmentRefused with no other field", report.Problem)
			}
			sameSnapshot(t, "a canceled "+string(operation), before, sourcetest.Snapshot(t, tree.pipe))
			if calls := tree.dockerCalls(t); strings.Contains(calls, "compose -f") {
				t.Errorf("a canceled %s ran compose:\n%s", operation, calls)
			}
		})
	}
}

// One report with two errors and a warning, in Check's order: the
// connection finding, then each custom-code step's in step order.
func TestDeployReportsEveryFindingInOrder(t *testing.T) {
	byContent := parser.InProcess(func(_ context.Context, source []byte) ([]byte, error) {
		if strings.HasPrefix(string(source), "bad") {
			answer, err := json.Marshal(map[string]any{
				"contract": 1, "stages": []any{}, "status": "unparseable",
				"unrecognized": []any{map[string]any{"range": map[string]any{"start": 0, "end": len(source)}}},
				"warnings":     []any{map[string]any{"message": "invalid syntax"}},
			})
			return answer, err
		}
		return nil, errors.New("the parser failed")
	}, parser.Options{})
	tree := newDeployTreeParsing(t, fixtureRuntime(), fixtureImage(fakeDockerfile), byContent)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writeSource(t, "src/one.py", "bad")
	tree.writeSource(t, "src/two.py", "crash")
	yaml := deployPipelineYAML("no-such-connection", "dst-conn") +
		customCodeSteps([]string{"one", "two"}, []string{"src/one.py", "src/two.py"})
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, tree.pipe)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(t, report, StepValidation); got.Status != StatusFailed {
		t.Errorf("validation is %s, want failed", got.Status)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemValidationFailed {
		t.Errorf("problem is %+v, want validationFailed", report.Problem)
	}
	want := []struct {
		level, kind, block, message string
	}{
		{"error", "connection", "source", "this block names a connection the agent does not have"},
		{"error", "syntax", "one", "this step's custom code does not parse"},
		{"warning", "syntaxUnchecked", "two", "this step's custom code was not checked, because its syntax check could not run"},
	}
	if len(report.Findings) != len(want) {
		t.Fatalf("findings are %+v, want %d", report.Findings, len(want))
	}
	for i, w := range want {
		got := report.Findings[i]
		if string(got.Level) != w.level || string(got.Kind) != w.kind ||
			got.BlockID == nil || *got.BlockID != w.block || got.Message != w.message {
			t.Errorf("finding %d is %+v, want %+v", i, got, w)
		}
	}
	sameSnapshot(t, "a validation failure", before, sourcetest.Snapshot(t, tree.pipe))
	if calls := tree.dockerCalls(t); strings.Contains(calls, "compose -f") {
		t.Errorf("a validation failure ran compose:\n%s", calls)
	}
}
