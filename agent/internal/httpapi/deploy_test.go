// The deploy endpoint (#32, slice 1): POST /api/pipelines/deploy through
// a real server, a real catalog, the real deploy service over fixture
// runtime and image generators and the real compose generator, the real
// connection environment, and a fake docker on PATH recording through
// the real process entry point. The rejection matrix is this route's
// own; the checks every route inherits are held in guard_test.go.

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	composepkg "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const deployPipelineYAML = `id: orders
language: python
source:
  id: source
  type: kafkaSource
  topic: orders.in
  connection: src-conn
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
  connection: dst-conn
runtimeConfiguration:
  networkMode: docker
`

// deployTree is a scratch home with one authorized root, served by a
// server whose deploy service runs fixture generators beside the real
// compose one, over a fake docker on PATH.
type deployTree struct {
	home, root string
	base       string
	server     *testServer
	store      *connections.Store
	deploy     *deploy.Store
	callsFile  string
	modeFile   string
	bin        string
}

func fixtureRuntimeGenerator() codegen.Generator {
	return codegen.GeneratorFunc("fixture-runtime", func(model *pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{{Path: "runtime.txt", Content: []byte("runtime for " + string(model.ID) + "\n")}}, nil
	})
}

func fixtureImageGenerator() codegen.Generator {
	return codegen.GeneratorFunc("fixture-image", func(_ *pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{
			{Path: "Dockerfile", Content: []byte("FROM fake\nCMD [\"sleep\", \"3600\"]\n")},
			{Path: "Dockerfile.dockerignore", Content: []byte(".env\n")},
		}, nil
	})
}

func newDeployTree(t *testing.T) *deployTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &deployTree{base: base, home: filepath.Join(base, "home")}
	tree.root = filepath.Join(tree.home, "code")
	mustMkdir(t, tree.root)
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
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(tree.root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	store := connections.Open(nil, nil, discardLogger())
	tree.store = store
	mapping := connectionenv.New(store, secrets.New(guard, discardLogger()))
	deployer, err := deploy.New(pipelines, guard, []deploy.LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: fixtureRuntimeGenerator()},
	}, []deploy.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{fixtureImageGenerator(), composepkg.NewFor(location.Root, location.Directory)}
	}, composepkg.ProjectName, mapping, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.deploy = deployer
	tree.server = startServer(t, Options{Browser: browser, Roots: roots, Pipelines: pipelines, Deploy: deployer})
	tree.putFakeDocker(t, base)
	tree.bin = filepath.Join(base, "bin")
	return tree
}

// putFakeDocker writes the stand-in docker beside the tree and puts its
// directory first on PATH. The stand-in records argv to callsFile and
// behaves by modeFile (ok, fail; faildown and sleepdown for a compose down
// that fails or takes 30 s; for #35's compose ps: running, exit7,
// daemon, and any other mode prints an empty ps).
func (tree *deployTree) putFakeDocker(t *testing.T, base string) {
	t.Helper()
	bin := filepath.Join(base, "bin")
	mustMkdir(t, bin)
	tree.callsFile = filepath.Join(base, "docker-calls")
	tree.modeFile = filepath.Join(base, "docker-mode")
	logsLines := filepath.Join(base, "logs-lines")
	logsMode := filepath.Join(base, "logs-mode")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + strconv.Quote(tree.callsFile) + "\n" +
		"mode=ok; if [ -f " + strconv.Quote(tree.modeFile) + " ]; then read mode < " + strconv.Quote(tree.modeFile) + "; fi\n" +
		"if [ \"$1\" = info ]; then echo 29.0; exit 0; fi\n" +
		"if [ \"$1 $2\" = 'compose version' ]; then echo 'Docker Compose version v5.0'; exit 0; fi\n" +
		"case \"$*\" in\n" +
		"  *' logs '*)\n" +
		"    if [ -f " + strconv.Quote(logsLines) + " ]; then cat " + strconv.Quote(logsLines) + "; fi\n" +
		"    lm=exit; if [ -f " + strconv.Quote(logsMode) + " ]; then read lm < " + strconv.Quote(logsMode) + "; fi\n" +
		"    if [ \"$lm\" = hold ]; then sleep 30; fi\n" +
		"    exit 0;;\n" +
		"esac\n" +
		"case \"$mode:$*\" in\n" +
		"  fail:*' up -d --build'*) echo 'build failed: planted-boom' >&2; exit 1;;\n" +
		"  faildown:*' down'*) echo 'down failed: planted-down-boom' >&2; exit 1;;\n" +
		"  sleepdown:*' down'*) sleep 30;;\n" +
		"  *:*' ps -a --format json'*)\n" +
		"    case \"$mode\" in\n" +
		"      running) echo '{\"Name\":\"orders-up-1\",\"State\":\"running\",\"ExitCode\":0}';;\n" +
		"      exit7) echo '{\"Name\":\"orders-up-1\",\"State\":\"exited\",\"ExitCode\":7}';;\n" +
		"      daemon) echo 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock.' >&2; exit 1;;\n" +
		"    esac\n" +
		"    exit 0;;\n" +
		"esac\n" +
		"echo fake-ok; exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/local/bin:/usr/bin:/bin")
}

func (tree *deployTree) setMode(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(tree.modeFile, []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) createConnection(t *testing.T, name, bootstrap string) {
	t.Helper()
	draft := connections.Draft{
		Document: map[string]any{
			"name": name, "bootstrapServers": []any{bootstrap}, "securityProtocol": "PLAINTEXT",
		},
		Credentials: map[string]secrets.Secret{},
	}
	if _, err := tree.store.Create(draft); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) writePipeline(t *testing.T, directory, yaml string) string {
	t.Helper()
	pipe := filepath.Join(tree.root, directory)
	mustMkdir(t, pipe)
	if err := os.WriteFile(filepath.Join(pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return pipe
}

func (tree *deployTree) plantOrders(t *testing.T) string {
	t.Helper()
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	return tree.writePipeline(t, "orders", deployPipelineYAML)
}

func (tree *deployTree) post(t *testing.T, body, contentType string) response {
	t.Helper()
	return tree.postTo(t, "/api/pipelines/deploy", body, contentType)
}

func (tree *deployTree) postTo(t *testing.T, path, body, contentType string) response {
	t.Helper()
	want := tree.server.allowed(path)
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {contentType}}
	return tree.server.do(t, want)
}

func (tree *deployTree) deployBody(directory string) string {
	body, err := json.Marshal(map[string]any{"root": tree.root, "directory": directory})
	if err != nil {
		panic(err)
	}
	return string(body)
}

func deployReportAnswer(t *testing.T, answer response) DeployReport {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 deploy report, got %s", answer)
	}
	if err := deploySchemas(t).report.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the report is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var report DeployReport
	if err := json.Unmarshal([]byte(answer.Body), &report); err != nil {
		t.Fatal(err)
	}
	if !deployPairingsHold(&report) {
		t.Fatalf("the report breaks a pairing the schema states: %+v", report)
	}
	return report
}

func deployFailureOf(t *testing.T, answer response, kind DeployErrorKind) DeployError {
	t.Helper()
	want := deployFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	if err := deploySchemas(t).failure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure DeployError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message || !deployPairingsHold(&failure) {
		t.Fatalf("want a %s error with its fixed message, got %+v", kind, failure)
	}
	return failure
}

func deployStepOf(t *testing.T, report DeployReport, name DeployStepName) DeployStep {
	t.Helper()
	for _, step := range report.Steps {
		if step.Step == name {
			return step
		}
	}
	t.Fatalf("no %s step in %+v", name, report.Steps)
	return DeployStep{}
}

func TestDeployRouteEndToEnd(t *testing.T) {
	tree := newDeployTree(t)
	pipe := tree.plantOrders(t)

	report := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	for _, want := range []struct {
		step   DeployStepName
		status DeployStepStatus
	}{
		{DeployStepNamePrerequisites, DeployStepStatusOk},
		{DeployStepNameValidation, DeployStepStatusOk},
		{DeployStepNameEnvironment, DeployStepStatusOk},
		{DeployStepNameGenerate, DeployStepStatusOk},
		{DeployStepNameUp, DeployStepStatusOk},
		{DeployStepNameCleanup, DeployStepStatusSkipped},
	} {
		if got := deployStepOf(t, report, want.step); got.Status != want.status {
			t.Errorf("%s is %s, want %s (%+v)", want.step, got.Status, want.status, report.Steps)
		}
	}
	if report.Problem != nil {
		t.Errorf("a clean deploy carries a problem: %+v", report.Problem)
	}
	if report.Findings == nil || len(report.Findings) != 0 {
		t.Errorf("a clean deploy's findings are %+v, want an empty list", report.Findings)
	}
	up := deployStepOf(t, report, DeployStepNameUp)
	if up.Output == nil || !strings.Contains(*up.Output, "fake-ok") {
		t.Errorf("the up output is %v, want the fake docker's stdout", up.Output)
	}
	if _, err := os.Lstat(filepath.Join(pipe, ".env")); err != nil {
		t.Errorf("the environment step wrote no .env: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(pipe, "generated", "compose.yaml")); err != nil {
		t.Errorf("generation wrote no compose.yaml: %v", err)
	}

	// A deliberate build failure through the route: up failed with its
	// output, cleanup ran, problem upFailed.
	tree.setMode(t, "fail")
	failed := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if got := deployStepOf(t, failed, DeployStepNameUp); got.Status != DeployStepStatusFailed ||
		got.Output == nil || !strings.Contains(*got.Output, "planted-boom") {
		t.Errorf("the failed up is %+v", got)
	}
	if got := deployStepOf(t, failed, DeployStepNameCleanup); got.Status != DeployStepStatusOk {
		t.Errorf("cleanup is %s, want ok", got.Status)
	}
	if failed.Problem == nil || failed.Problem.Kind != DeployProblemKindUpFailed ||
		failed.Problem.ProcessKind == nil || *failed.Problem.ProcessKind != "exited" {
		t.Errorf("problem is %+v, want upFailed/exited", failed.Problem)
	}
}

func TestDeployEnvRefusalAndConflictsThroughTheRoute(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	// A second pipeline whose .env holds a line of the user's own on a
	// name the kpv block owns: that needs the .env, so validation passes
	// and the environment step refuses.
	refusedDir := tree.writePipeline(t, "refused", deployPipelineYAML)
	if err := os.WriteFile(filepath.Join(refusedDir, ".env"), []byte("KPV_SOURCE_BOOTSTRAP_SERVERS=mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	refused := deployReportAnswer(t, tree.post(t, tree.deployBody("refused"), "application/json"))
	if got := deployStepOf(t, refused, DeployStepNameValidation); got.Status != DeployStepStatusOk || len(refused.Findings) != 0 {
		t.Errorf("validation is %s with %+v, want ok with no finding", got.Status, refused.Findings)
	}
	if got := deployStepOf(t, refused, DeployStepNameEnvironment); got.Status != DeployStepStatusFailed {
		t.Errorf("environment is %s, want failed", got.Status)
	}
	if refused.Problem == nil || refused.Problem.Kind != DeployProblemKindEnvironmentRefused ||
		refused.Problem.Variable == nil || *refused.Problem.Variable != "KPV_SOURCE_BOOTSTRAP_SERVERS" ||
		refused.Problem.BlockID == nil || *refused.Problem.BlockID != "source" ||
		refused.Problem.Connection == nil || *refused.Problem.Connection != "src-conn" {
		t.Errorf("problem is %+v", refused.Problem)
	}

	// Deploy orders cleanly, hand-edit a generated file, deploy again:
	// conflicts at generate, paths listed, nothing built.
	deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	generatedPath := filepath.Join(tree.root, "orders", "generated", "runtime.txt")
	if err := os.WriteFile(generatedPath, []byte("my hand edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conflicted := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if conflicted.Problem == nil || conflicted.Problem.Kind != DeployProblemKindConflicts ||
		len(conflicted.Problem.Paths) != 1 || conflicted.Problem.Paths[0] != "runtime.txt" {
		t.Errorf("problem is %+v, want conflicts listing runtime.txt", conflicted.Problem)
	}
}

func TestTheDeployRouteIsBehindTheChecks(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	server := tree.server
	body := tree.deployBody("orders")

	for name, want := range map[string]request{
		"deploy with no token":     {method: http.MethodPost, path: "/api/pipelines/deploy", origins: []string{server.URL()}, body: body},
		"deploy with a bad token":  {method: http.MethodPost, path: "/api/pipelines/deploy", token: "wrong", origins: []string{server.URL()}, body: body},
		"deploy with no origin":    {method: http.MethodPost, path: "/api/pipelines/deploy", token: server.Token().Secret(), body: body},
		"deploy with a bad origin": {method: http.MethodPost, path: "/api/pipelines/deploy", token: server.Token().Secret(), origins: []string{"https://evil.example"}, body: body},
	} {
		answer := server.do(t, want)
		if answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("%s was not rejected: %s", name, answer)
		}
	}
	// The page's own fetch answers. Since slice 2 GET on this path is
	// the status route: the page fetch carries the token, so it passes
	// the guard and reaches the handler, which answers invalid for the
	// missing root — it is no longer the mux's 405 slice 1 saw.
	deployFailureOf(t, server.do(t, server.pageFetch("/api/pipelines/deploy")), DeployErrorKindInvalid)
	// A nil service is the uniform rejection.
	bare := startServer(t, Options{})
	want := bare.allowed("/api/pipelines/deploy")
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {"application/json"}}
	if answer := bare.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a server with no deploy service answered %s", answer)
	}
}

func TestDeployBodiesItWillNotReasonAboutAreInvalid(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	bodiesAreReadStrictly(t, tree, "/api/pipelines/deploy")
}

// bodiesAreReadStrictly holds one route to the deploy request's strict
// body, for the pipeline orders of tree. The deploy, down and recreate
// routes share it (deploy_down_test.go).
func bodiesAreReadStrictly(t *testing.T, tree *deployTree, path string) {
	t.Helper()
	valid := tree.deployBody("orders")

	for name, body := range map[string]string{
		"not an object":                    `[]`,
		"trailing data":                    valid + `{}`,
		"a duplicate key":                  `{"root":"` + tree.root + `","root":"` + tree.root + `","directory":"orders"}`,
		"a case-folded key":                `{"Root":"` + tree.root + `","directory":"orders"}`,
		"an unknown key":                   `{"root":"` + tree.root + `","directory":"orders","force":true}`,
		"no root":                          `{"directory":"orders"}`,
		"an empty root":                    `{"root":"","directory":"orders"}`,
		"a root that is not a string":      `{"root":3,"directory":"orders"}`,
		"an empty directory":               `{"root":"` + tree.root + `","directory":""}`,
		"a directory that is not a string": `{"root":"` + tree.root + `","directory":3}`,
		"a lone surrogate directory":       `{"root":"` + tree.root + `","directory":"\ud800"}`,
		"malformed json":                   `{"root":`,
	} {
		t.Run(name, func(t *testing.T) {
			deployFailureOf(t, tree.postTo(t, path, body, "application/json"), DeployErrorKindInvalid)
		})
	}
	deployFailureOf(t, tree.postTo(t, path, valid, "text/plain"), DeployErrorKindInvalid)
	deployFailureOf(t, tree.postTo(t, path, valid, "application/json; charset=latin1"), DeployErrorKindInvalid)

	// Over the cap is invalid without being read further; exactly at it
	// still reads cleanly (spaces after the object are JSON whitespace),
	// and the operation runs.
	padded := valid + strings.Repeat(" ", maxDeployRequestBytes+1-len(valid))
	deployFailureOf(t, tree.postTo(t, path, padded, "application/json"), DeployErrorKindInvalid)
	exact := valid + strings.Repeat(" ", maxDeployRequestBytes-len(valid))
	deployReportAnswer(t, tree.postTo(t, path, exact, "application/json"))
}

func TestDeployValidationBlocksBeforeWritingThroughTheRoute(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	tree.writePipeline(t, "orders", deployPipelineYAML+`processingSteps:
  - id: enrich
    type: customCode
    configuration:
      entrypoint: enrich
`)
	before := sourcetest.Snapshot(t, tree.root)

	report := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	for i, want := range []struct {
		step   DeployStepName
		status DeployStepStatus
	}{
		{DeployStepNamePrerequisites, DeployStepStatusOk},
		{DeployStepNameValidation, DeployStepStatusFailed},
		{DeployStepNameEnvironment, DeployStepStatusSkipped},
		{DeployStepNameGenerate, DeployStepStatusSkipped},
		{DeployStepNameUp, DeployStepStatusSkipped},
		{DeployStepNameCleanup, DeployStepStatusSkipped},
	} {
		if got := report.Steps[i]; got.Step != want.step || got.Status != want.status {
			t.Errorf("step %d is %+v, want %s %s", i, got, want.step, want.status)
		}
	}
	if report.Problem == nil || report.Problem.Kind != DeployProblemKindValidationFailed {
		t.Errorf("problem is %+v, want validationFailed", report.Problem)
	}
	if len(report.Findings) != 1 {
		t.Fatalf("findings are %+v, want one requiredConfig error for enrich", report.Findings)
	}
	finding := report.Findings[0]
	if finding.Level != DeployFindingLevelError || finding.Kind != DeployFindingKindRequiredConfig ||
		finding.BlockID == nil || *finding.BlockID != "enrich" ||
		finding.Message != "this custom-code step names no custom code file" {
		t.Errorf("finding is %+v, want the fixed requiredConfig error on enrich", finding)
	}
	sameTreeText(t, "a validation failure", before, sourcetest.Snapshot(t, tree.root))
	if _, err := os.Lstat(filepath.Join(tree.root, "orders", ".env")); !os.IsNotExist(err) {
		t.Error("a validation failure wrote a .env")
	}
	if _, err := os.Lstat(filepath.Join(tree.root, "orders", "generated")); !os.IsNotExist(err) {
		t.Error("a validation failure generated files")
	}
	calls, err := os.ReadFile(tree.callsFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) == 0 {
		t.Error("no prerequisite probe ran before validation")
	}
	if strings.Contains(string(calls), "compose -f") || strings.Contains(string(calls), " up ") {
		t.Errorf("a validation failure ran compose:\n%s", calls)
	}

	// The validation failure released the single-flight slot: the same
	// deploy can run again and is stopped at validation again, not busy.
	again := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if again.Problem == nil || again.Problem.Kind != DeployProblemKindValidationFailed {
		t.Errorf("a second blocked deploy answered %+v, want validationFailed not busy", again)
	}
}

func TestDeployValidationBlocksDeadLetterWithoutTopicThroughTheRoute(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	tree.writePipeline(t, "orders", deployPipelineYAML+`processingSteps:
  - id: check
    type: validate
    configuration:
      rules:
        - field: order.id
      onInvalid: deadLetter
`)
	before := sourcetest.Snapshot(t, tree.root)

	report := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if got := deployStepOf(t, report, DeployStepNameValidation); got.Status != DeployStepStatusFailed {
		t.Errorf("validation is %s, want failed", got.Status)
	}
	if report.Problem == nil || report.Problem.Kind != DeployProblemKindValidationFailed {
		t.Errorf("problem is %+v, want validationFailed", report.Problem)
	}
	if len(report.Findings) != 1 || report.Findings[0].Kind != DeployFindingKindRequiredConfig ||
		report.Findings[0].BlockID == nil || *report.Findings[0].BlockID != "check" ||
		report.Findings[0].Message != "this validate step routes invalid messages to a dead-letter topic but names none" {
		t.Errorf("findings are %+v, want the fixed requiredConfig error on check", report.Findings)
	}
	sameTreeText(t, "a dead-letter validation failure", before, sourcetest.Snapshot(t, tree.root))
}

func TestDeployLocationFailuresAreTheirKinds(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)

	outside := filepath.Join(tree.home, "outside")
	body, _ := json.Marshal(map[string]any{"root": outside, "directory": "orders"})
	deployFailureOf(t, tree.post(t, string(body), "application/json"), DeployErrorKindNotAuthorized)

	deployFailureOf(t, tree.post(t, tree.deployBody("gone"), "application/json"), DeployErrorKindNotFound)

	tree.writePipeline(t, "broken", "id: [}\n")
	deployFailureOf(t, tree.post(t, tree.deployBody("broken"), "application/json"), DeployErrorKindUnreadable)

	// No TypeScript pair is wired in this tree.
	tree.writePipeline(t, "typed", strings.Replace(deployPipelineYAML, "language: python", "language: typescript", 1))
	deployFailureOf(t, tree.post(t, tree.deployBody("typed"), "application/json"), DeployErrorKindUnavailable)
}

func TestDeployPrerequisitesFailureThroughTheRoute(t *testing.T) {
	tree := newDeployTree(t)
	pipe := tree.plantOrders(t)
	// No docker on PATH: the real missing-Docker condition.
	t.Setenv("PATH", t.TempDir())

	failure := deployFailureOf(t, tree.post(t, tree.deployBody("orders"), "application/json"), DeployErrorKindPrerequisites)
	if len(failure.Sentences) != 2 ||
		failure.Sentences[0] != "Docker is not installed." ||
		failure.Sentences[1] != "Compose is not installed, because Docker is not installed." {
		t.Errorf("sentences are %q, want Docker's then Compose's fixed sentences", failure.Sentences)
	}
	if _, err := os.Lstat(filepath.Join(pipe, ".env")); !os.IsNotExist(err) {
		t.Error("a prerequisites refusal wrote a .env")
	}
	if _, err := os.Lstat(filepath.Join(pipe, "generated")); !os.IsNotExist(err) {
		t.Error("a prerequisites refusal generated files")
	}
}

func TestEveryDeployErrorTheRouteSendsIsValidAndFixed(t *testing.T) {
	t.Parallel()
	schemas := deploySchemas(t)
	for kind, failure := range deployFailures {
		recorded := httptest.NewRecorder()
		writeDeployError(recorded, &deploy.Error{
			Kind: deploy.ErrorKind(kind), Reason: projectfs.KindChanged,
			Sentences: []string{"Docker is not installed."},
		})
		if recorded.Code != failure.status {
			t.Errorf("%s answered %d, want %d", kind, recorded.Code, failure.status)
		}
		if err := schemas.failure.Validate(decodeDocument(t, recorded.Body.Bytes())); err != nil {
			t.Errorf("the %s error is not valid: %v", kind, err)
		}
		var answer DeployError
		if err := json.Unmarshal(recorded.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Message != failure.message || !deployPairingsHold(&answer) {
			t.Errorf("%s answered %+v", kind, answer)
		}
	}
	if len(deployFailures) != len(enumValues_DeployErrorKind) {
		t.Errorf("there are %d error kinds with an answer, want the schema's %d", len(deployFailures), len(enumValues_DeployErrorKind))
	}
	for _, kind := range enumValues_DeployErrorKind {
		if _, ok := deployFailures[DeployErrorKind(kind.(string))]; !ok {
			t.Errorf("the schema's %s has no answer", kind)
		}
	}
	recorded := httptest.NewRecorder()
	writeDeployError(recorded, os.ErrPermission)
	if recorded.Code != http.StatusInternalServerError || strings.Contains(recorded.Body.String(), "permission") {
		t.Errorf("a foreign error answered %d %s", recorded.Code, recorded.Body.String())
	}
}

// writeSource writes one custom-code file into a pipeline directory.
func writeSource(t *testing.T, pipe, path, text string) {
	t.Helper()
	full := filepath.Join(pipe, filepath.FromSlash(path))
	mustMkdir(t, filepath.Dir(full))
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// customCodeStep is a processingSteps list of one custom-code step,
// enrich, naming path.
func customCodeStep(path string) string {
	return "processingSteps:\n  - id: enrich\n    type: customCode\n    configuration:\n      entrypoint: run\n" +
		"    customCode:\n      path: " + path + "\n"
}

func (tree *deployTree) calls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(tree.callsFile)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// lineFeedPassword is a SASL password with a line feed in it: the store
// keeps it, and it cannot be written as one .env variable.
const lineFeedPassword = "canary-before\ncanary-after"

// Each pipeline below is refused by one finding of validation, through
// the route: nothing is written, compose never runs, and the slot is
// free for the next post.
func TestDeployValidationFindingsThroughTheRoute(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	cases := []struct {
		name    string
		plant   func(t *testing.T, tree *deployTree)
		kind    DeployFindingKind
		block   *string
		message string
		secrets []string
	}{
		{
			name: "an unknown source connection",
			plant: func(t *testing.T, tree *deployTree) {
				tree.writePipeline(t, "orders", strings.Replace(deployPipelineYAML, "src-conn", "no-such-connection", 1))
			},
			kind: DeployFindingKindConnection, block: strPtr("source"),
			message: "this block names a connection the agent does not have",
		},
		{
			name: "a password with a line feed",
			plant: func(t *testing.T, tree *deployTree) {
				secret, problems := connections.Credential("saslPassword", lineFeedPassword)
				if len(problems) != 0 {
					t.Fatalf("the password was refused: %v", problems)
				}
				draft := connections.Draft{
					Document: map[string]any{
						"name": "sasl-conn", "bootstrapServers": []any{"src-broker:9092"},
						"securityProtocol": "SASL_PLAINTEXT", "saslMechanism": "PLAIN", "saslUsername": "orders-writer",
					},
					Credentials: map[string]secrets.Secret{"saslPassword": secret},
				}
				if _, err := tree.store.Create(draft); err != nil {
					t.Fatal(err)
				}
				tree.writePipeline(t, "orders", strings.Replace(deployPipelineYAML, "src-conn", "sasl-conn", 1))
			},
			kind: DeployFindingKindConnection, block: strPtr("source"),
			message: "the connection this block names holds a value that cannot be used for KPV_SOURCE_SASL_PASSWORD",
			secrets: []string{"canary-before", "canary-after"},
		},
		{
			name: "a reserved name in the pipeline",
			plant: func(t *testing.T, tree *deployTree) {
				tree.writePipeline(t, "orders", deployPipelineYAML+"  environmentVariableNames:\n    - KPV_SOURCE_BOOTSTRAP_SERVERS\n")
			},
			kind:    DeployFindingKindConnection,
			message: "the pipeline lists KPV_SOURCE_BOOTSTRAP_SERVERS, which is reserved for its connections, as an environment variable",
		},
		{
			name: "a Python syntax error",
			plant: func(t *testing.T, tree *deployTree) {
				pipe := tree.writePipeline(t, "orders", deployPipelineYAML+customCodeStep("src/enrich.py"))
				writeSource(t, pipe, "src/enrich.py", "def run(message:\n    return message\n")
			},
			kind: DeployFindingKindSyntax, block: strPtr("enrich"),
			message: "this step's custom code does not parse",
		},
		{
			name: "a custom-code file that does not exist",
			plant: func(t *testing.T, tree *deployTree) {
				tree.writePipeline(t, "orders", deployPipelineYAML+customCodeStep("src/missing.py"))
			},
			kind: DeployFindingKindSource, block: strPtr("enrich"),
			message: "the custom code file this step names does not exist",
		},
		{
			name: "a filter expression that does not parse",
			plant: func(t *testing.T, tree *deployTree) {
				tree.writePipeline(t, "orders", deployPipelineYAML+"processingSteps:\n  - id: keep\n    type: filter\n    configuration:\n      expression: \"amount >\"\n")
			},
			kind: DeployFindingKindRequiredConfig, block: strPtr("keep"),
			message: "an expression in this step does not parse",
		},
		{
			name: "a custom-code file under generated",
			plant: func(t *testing.T, tree *deployTree) {
				tree.writePipeline(t, "orders", deployPipelineYAML+customCodeStep("generated/enrich.py"))
			},
			kind: DeployFindingKindRequiredConfig, block: strPtr("enrich"),
			message: "the custom code file this step names is under generated/, which belongs to the tool",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := newDeployTree(t)
			tree.createConnection(t, "src-conn", "src-broker:9092")
			tree.createConnection(t, "dst-conn", "dst-broker:9092")
			c.plant(t, tree)
			before := sourcetest.Snapshot(t, tree.root)

			answer := tree.post(t, tree.deployBody("orders"), "application/json")
			report := deployReportAnswer(t, answer)
			for i, want := range []DeployStepStatus{
				DeployStepStatusOk, DeployStepStatusFailed, DeployStepStatusSkipped,
				DeployStepStatusSkipped, DeployStepStatusSkipped, DeployStepStatusSkipped,
			} {
				if report.Steps[i].Status != want {
					t.Errorf("step %s is %s, want %s", report.Steps[i].Step, report.Steps[i].Status, want)
				}
			}
			if report.Problem == nil || report.Problem.Kind != DeployProblemKindValidationFailed {
				t.Errorf("problem is %+v, want validationFailed", report.Problem)
			}
			if len(report.Findings) != 1 {
				t.Fatalf("findings are %+v, want exactly one", report.Findings)
			}
			finding := report.Findings[0]
			if finding.Level != DeployFindingLevelError || finding.Kind != c.kind || finding.Message != c.message ||
				(finding.BlockID == nil) != (c.block == nil) || (c.block != nil && *finding.BlockID != *c.block) {
				t.Errorf("finding is %+v (block %v), want %s on %v: %q", finding, finding.BlockID, c.kind, c.block, c.message)
			}
			if c.block == nil && strings.Contains(answer.Body, `"blockId"`) {
				t.Errorf("the answer carries a blockId for a pipeline-level finding:\n%s", answer.Body)
			}
			for _, secret := range c.secrets {
				if strings.Contains(answer.Body, secret) {
					t.Errorf("the answer carries %q of the password:\n%s", secret, answer.Body)
				}
			}
			sameTreeText(t, c.name, before, sourcetest.Snapshot(t, tree.root))
			for _, path := range []string{".env", "generated"} {
				if _, err := os.Lstat(filepath.Join(tree.root, "orders", path)); !os.IsNotExist(err) {
					t.Errorf("a validation failure left %s behind", path)
				}
			}
			if calls := tree.calls(t); strings.Contains(calls, "compose -f") {
				t.Errorf("a validation failure ran compose:\n%s", calls)
			}
			again := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
			if again.Problem == nil || again.Problem.Kind != DeployProblemKindValidationFailed {
				t.Errorf("a second post answered %+v, want validationFailed not busy", again)
			}
		})
	}
}

// Valid Python custom code is parsed, never run: its top-level code
// would create a file beside the tree, and that file is not there after a
// deploy that ran every step.
func TestDeployWithValidCustomCodeParsesItAndNeverRunsIt(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	witness := filepath.Join(tree.base, "custom-code-ran")
	pipe := tree.writePipeline(t, "orders", deployPipelineYAML+customCodeStep("src/enrich.py"))
	writeSource(t, pipe, "src/enrich.py", "open("+strconv.Quote(witness)+", \"w\").write(\"ran\")\n\ndef run(message):\n    return message\n")

	report := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if len(report.Findings) != 0 || report.Problem != nil {
		t.Errorf("findings %+v and problem %+v, want neither", report.Findings, report.Problem)
	}
	for _, step := range report.Steps {
		want := DeployStepStatusOk
		if step.Step == DeployStepNameCleanup {
			want = DeployStepStatusSkipped
		}
		if step.Status != want {
			t.Errorf("%s is %s, want %s", step.Step, step.Status, want)
		}
	}
	if !strings.Contains(tree.calls(t), " up -d --build") {
		t.Errorf("up did not run:\n%s", tree.calls(t))
	}
	if _, err := os.Lstat(witness); !os.IsNotExist(err) {
		t.Errorf("the custom code ran: %s exists (%v)", witness, err)
	}
}

// With no python3 on PATH the syntax check cannot run: one warning on the
// step, and the deploy goes on through its up.
func TestDeployWithNoPythonWarnsAndProceeds(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	pipe := tree.writePipeline(t, "orders", deployPipelineYAML+customCodeStep("src/enrich.py"))
	writeSource(t, pipe, "src/enrich.py", "def run(message):\n    return message\n")
	t.Setenv("PATH", tree.bin)

	report := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	if len(report.Findings) != 1 {
		t.Fatalf("findings are %+v, want one warning", report.Findings)
	}
	finding := report.Findings[0]
	if finding.Level != DeployFindingLevelWarning || finding.Kind != DeployFindingKindSyntaxUnchecked ||
		finding.BlockID == nil || *finding.BlockID != "enrich" ||
		finding.Message != "this step's custom code was not checked, because its syntax check could not run" {
		t.Errorf("finding is %+v, want the syntaxUnchecked warning on enrich", finding)
	}
	if got := deployStepOf(t, report, DeployStepNameValidation); got.Status != DeployStepStatusOk {
		t.Errorf("validation is %s, want ok", got.Status)
	}
	if got := deployStepOf(t, report, DeployStepNameUp); got.Status != DeployStepStatusOk {
		t.Errorf("up is %s, want ok", got.Status)
	}
	if report.Problem != nil {
		t.Errorf("problem is %+v, want none", report.Problem)
	}
}

// A recreate validates too: an unknown connection stops it before its
// down, so neither down nor up runs.
func TestRecreateValidationBlocksBeforeTheDownThroughTheRoute(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "src-conn", "src-broker:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	tree.writePipeline(t, "orders", strings.Replace(deployPipelineYAML, "src-conn", "no-such-connection", 1))

	report := deployReportAnswer(t, tree.postTo(t, "/api/pipelines/recreate", tree.deployBody("orders"), "application/json"))
	if got := deployStepOf(t, report, DeployStepNameValidation); got.Status != DeployStepStatusFailed {
		t.Errorf("validation is %s, want failed", got.Status)
	}
	if report.Problem == nil || report.Problem.Kind != DeployProblemKindValidationFailed {
		t.Errorf("problem is %+v, want validationFailed", report.Problem)
	}
	for _, name := range []DeployStepName{DeployStepNameDown, DeployStepNameUp} {
		if got := deployStepOf(t, report, name); got.Status != DeployStepStatusSkipped {
			t.Errorf("%s is %s, want skipped", name, got.Status)
		}
	}
	if calls := tree.calls(t); strings.Contains(calls, " down") || strings.Contains(calls, " up -d") {
		t.Errorf("a blocked recreate ran a down or an up:\n%s", calls)
	}
}
