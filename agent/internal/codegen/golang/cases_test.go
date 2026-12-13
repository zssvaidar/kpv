// Every #89 runtime case and generation refusal and every #90 evaluate
// case for go, through casetest: each case is generated with codegen.Run
// into its own scratch pipeline directory and its broker-free core run
// through the Go case driver (testdata/casedriver/main.go.txt, written into
// the scratch as its own module) with a fake consumer and producer.

package golang

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/codegen/casetest"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

func suite(t *testing.T) *casetest.Suite {
	t.Helper()
	runtimeCases, err := os.ReadFile("../../runtimecontract/testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	expressionCases, err := os.ReadFile("../../expression/testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := casetest.New(t, "go", runtimeCases, expressionCases)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestEveryCasePasses is one test, so one Suite sees every case judged and
// fails it for any that was not.
func TestEveryCasePasses(t *testing.T) {
	t.Parallel()
	goBin := goToolchain(t)
	s := suite(t)
	t.Run("runtime", func(t *testing.T) { t.Parallel(); runtimeCases(t, s, goBin) })
	t.Run("refusal", func(t *testing.T) { t.Parallel(); refusals(t, s) })
	t.Run("evaluate", func(t *testing.T) { t.Parallel(); evaluations(t, s, goBin) })
}

// hasCustomCode reports whether the pipeline holds a custom-code step (a
// customCode reference on another step type is neither loaded nor
// called, and joins no user module).
func hasCustomCode(t *testing.T, model *pipeline.Pipeline) bool {
	t.Helper()
	steps, err := pipeline.TypedSteps(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range steps {
		if _, ok := step.(*pipeline.CustomCodeStep); ok {
			return true
		}
	}
	return false
}

// driverEnv is the case environment plus what the go tool itself needs to
// run, with GOPROXY=off and GOWORK=off: the broker-free core and the
// driver build with no network and no Kafka client.
func driverEnv(environment map[string]string) []string {
	base := map[string]string{}
	for _, name := range []string{"PATH", "HOME", "GOPATH", "GOMODCACHE", "GOCACHE", "GOTOOLCHAIN", "GOENV", "TMPDIR", "XDG_CACHE_HOME"} {
		if value, ok := os.LookupEnv(name); ok {
			base[name] = value
		}
	}
	base["GOPROXY"] = "off"
	base["GOWORK"] = "off"
	for name, value := range environment {
		base[name] = value
	}
	names := make([]string, 0, len(base))
	for name := range base {
		names = append(names, name)
	}
	sort.Strings(names)
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+base[name])
	}
	return env
}

// writeCaseDriver writes the test-written driver module into the pipeline
// directory: casedriver/main.go from testdata/casedriver/main.go.txt, and its go.mod, replacing
// the runtime with ../generated and, only when the pipeline has custom
// code, the user's module with ..
func writeCaseDriver(t *testing.T, p *project, custom bool) string {
	t.Helper()
	source, err := os.ReadFile(testdataPath(t, "casedriver/main.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.pipe, "casedriver")
	writeFile(t, filepath.Join(dir, "main.go"), string(source))
	mod := "module kpv.local/casedriver\n\ngo " + GoVersion + "\n\nrequire kpv.local/runtime v0.0.0\n"
	if custom {
		mod += "require kpv.local/user v0.0.0\n"
	}
	mod += "\nreplace kpv.local/runtime => ../generated\n"
	if custom {
		mod += "replace kpv.local/user => ..\n"
	}
	writeFile(t, filepath.Join(dir, "go.mod"), mod)
	return dir
}

type ran struct {
	stdout, stderr []byte
	exitCode       int
	report         []byte
}

var exitStatusLine = regexp.MustCompile(`exit status ([0-9]+)`)

// runGo runs the go tool in directory with a deadline. `go run` masks a
// non-zero program exit as its own exit 1 and names the program's code on
// stderr (`exit status 70`); that line is the code the driver reports.
func runGo(t *testing.T, goBin, directory string, env []string, args ...string) ran {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, goBin, args...)
	command.Dir = directory
	command.Env = env
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code := exit.ExitCode()
		if code == 1 {
			if matches := exitStatusLine.FindAllSubmatch(stderr.Bytes(), -1); len(matches) > 0 {
				if parsed, err := strconv.Atoi(string(matches[len(matches)-1][1])); err == nil {
					code = parsed
				}
			}
		}
		return ran{stdout: stdout.Bytes(), stderr: stderr.Bytes(), exitCode: code}
	case err != nil:
		t.Fatalf("go %s: %v\nstderr:\n%s", strings.Join(args, " "), err, stderr.Bytes())
	}
	return ran{stdout: stdout.Bytes(), stderr: stderr.Bytes()}
}

// runDriverCase generates nothing itself: it writes the driver into p (the
// pipeline already generated), runs it with input as its fake consumer's
// records, and answers what ran.
func runDriverCase(t *testing.T, goBin string, p *project, custom bool, environment map[string]string, input []byte) ran {
	t.Helper()
	return runDriverCaseWithEnv(t, goBin, p, custom, driverEnv(environment), input)
}

func runtimeCases(t *testing.T, s *casetest.Suite, goBin string) {
	for _, c := range s.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, c.Pipeline, c.Files)
			model := parse(t, c.Pipeline)
			p.generateOK(t, model)
			input, err := c.DriverInput()
			if err != nil {
				t.Fatal(err)
			}
			result := runDriverCase(t, goBin, p, hasCustomCode(t, model), c.Environment, input)
			if err := s.Judge(c, casetest.Result{Report: result.report, ExitCode: result.exitCode, Stdout: result.stdout}); err != nil {
				t.Errorf("%v\nstdout:\n%s\nstderr:\n%s", err, result.stdout, result.stderr)
			}
		})
	}
}

// TestACustomStepThatPanicsIsRecoveredAsRaised is #89's panic beside
// custom-code-raises: a step that panics is a stepFailure with raised,
// exit 70, and never a stack trace (or the panic's text) on stdout.
func TestACustomStepThatPanicsIsRecoveredAsRaised(t *testing.T) {
	t.Parallel()
	goBin := goToolchain(t)
	document := []byte(`{
		"id": "orders", "language": "go",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"},
		"processingSteps": [
			{"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich"}, "customCode": {"path": "src/steps.go"}}
		]}`)
	files := map[string]string{
		"src/steps.go": "package src\n\nimport (\n\t\"context\"\n\n\t\"kpv.local/runtime/kpv\"\n)\n\nfunc Enrich(ctx context.Context, m *kpv.Message) (*kpv.Message, error) {\n\tpanic(\"boom: refused the secret value\")\n}\n",
		"go.mod":       "module kpv.local/user\n\ngo 1.27.3\n",
	}
	p := newProject(t, document, files)
	p.generateOK(t, parse(t, document))
	input := []byte(`{"records":[{"partition":0,"offset":0,"timestamp":1767225600000,"key":null,"value":"eyJpZCI6MX0=","headers":[]}]}`)
	environment := map[string]string{
		"KPV_SOURCE_BOOTSTRAP_SERVERS":      "localhost:9092",
		"KPV_DESTINATION_BOOTSTRAP_SERVERS": "localhost:9092",
	}
	result := runDriverCase(t, goBin, p, true, environment, input)
	if result.exitCode != 70 {
		t.Fatalf("exit code %d, want 70\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
	}
	stdout := string(result.stdout)
	for _, leak := range []string{"panic", "goroutine", "boom", "secret"} {
		if strings.Contains(stdout, leak) {
			t.Errorf("stdout holds %q:\n%s", leak, stdout)
		}
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 {
		t.Fatalf("stdout has %d lines, want startup, stepFailure, stopped:\n%s", len(lines), stdout)
	}
	var failure struct {
		Event   string `json:"event"`
		Failure string `json:"failure"`
		BlockID string `json:"blockId"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Event != "stepFailure" || failure.Failure != "raised" || failure.BlockID != "enrich" {
		t.Errorf("the failure line is %s, want stepFailure/raised/enrich", lines[1])
	}
}

// TestBrokerFreeCoreBuildsOnAColdModuleCache is the offline proof (#19):
// with an emptied module cache and GOPROXY=off, the broker-free core and
// the case driver still build and run, because the module graph is
// pruned to the packages imported and no franz-go module file is fetched
// for a package that imports none. The go binary is the toolchain that
// built this test (GOTOOLCHAIN=local): the go on PATH may be an older
// release that would fetch this toolchain by module, which the emptied
// cache refuses. CLAUDE.md records the command.
func TestBrokerFreeCoreBuildsOnAColdModuleCache(t *testing.T) {
	t.Parallel()
	goBin := toolchainGo(t)
	p := newProject(t, []byte(noCustomPipeline), nil)
	p.generateOK(t, parse(t, []byte(noCustomPipeline)))
	environment := map[string]string{
		"KPV_SOURCE_BOOTSTRAP_SERVERS":      "localhost:9092",
		"KPV_DESTINATION_BOOTSTRAP_SERVERS": "localhost:9092",
	}
	for name, value := range map[string]string{
		"GOMODCACHE":  t.TempDir(),
		"GOCACHE":     t.TempDir(),
		"GOTOOLCHAIN": "local",
		"GOPROXY":     "off",
		"GOFLAGS":     "-mod=readonly",
	} {
		environment[name] = value
	}
	input := []byte(`{"records":[{"partition":0,"offset":0,"timestamp":1767225600000,"key":"aw==","value":"eyJzdGF0dXMiOiJwYWlkIn0=","headers":[]}]}`)
	// driverEnv adds the go tool's own needs and GOPROXY=off/GOWORK=off;
	// the cold-cache keys in environment override the inherited caches.
	env := driverEnv(environment)
	result := runDriverCaseWithEnv(t, goBin, p, false, env, input)
	if result.exitCode != 0 {
		t.Fatalf("the cold-cache driver exited %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
	}
	var report struct {
		Produced []json.RawMessage `json:"produced"`
	}
	if err := json.Unmarshal(result.report, &report); err != nil || len(report.Produced) != 1 {
		t.Fatalf("the report is %s (%v), want one produced record", result.report, err)
	}
}

// runDriverCaseWithEnv is runDriverCase with a ready environment, for the
// cold-cache build whose module and build caches are emptied.
func runDriverCaseWithEnv(t *testing.T, goBin string, p *project, custom bool, env []string, input []byte) ran {
	t.Helper()
	driverDir := writeCaseDriver(t, p, custom)
	scratch := t.TempDir()
	inputPath := filepath.Join(scratch, "input.json")
	reportPath := filepath.Join(scratch, "report.json")
	writeFile(t, inputPath, string(input))
	result := runGo(t, goBin, scratch, env, "run", "-C", driverDir, ".", p.pipe, inputPath, reportPath)
	if report, err := os.ReadFile(reportPath); err == nil {
		result.report = report
	}
	return result
}

func refusals(t *testing.T, s *casetest.Suite) {
	for _, r := range s.Refusals {
		t.Run(r.Name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, r.Pipeline, nil)
			before := sourcetest.Snapshot(t, p.root)
			report, err := p.generate(parse(t, r.Pipeline))
			if err := s.JudgeRefusal(r, err); err != nil {
				t.Error(err)
			}
			if report.Problem == nil || report.Problem.Kind != codegen.ProblemGeneratorFailed {
				t.Errorf("the report's problem is %+v, want generatorFailed", report.Problem)
			}
			sameSnapshot(t, "the project", before, sourcetest.Snapshot(t, p.root))
		})
	}
}

// evaluations renders every #90 evaluate case's tree with Render into a
// small scratch program in the driver module and runs it against the
// core's expression helpers.
func evaluations(t *testing.T, s *casetest.Suite, goBin string) {
	document := []byte(`{"id": "evaluate", "language": "go",
		"source": {"id": "in", "type": "kafkaSource", "topic": "in"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	p := newProject(t, document, nil)
	p.generateOK(t, parse(t, document))
	driverDir := writeCaseDriver(t, p, false)

	var rendered strings.Builder
	rendered.WriteString("package main\n\nimport \"kpv.local/runtime/kpv\"\n\nvar renderedCases = []func(any) (any, error){\n")
	type evaluateInput struct {
		Name    string `json:"name"`
		Format  string `json:"format"`
		Payload string `json:"payload"`
	}
	var inputs []evaluateInput
	for _, e := range s.Evaluations {
		fmt.Fprintf(&rendered, "\tfunc(payload any) (any, error) { return kpv.Evaluate(func() any { return %s }) },\n", Render(e.Tree, "payload"))
		inputs = append(inputs, evaluateInput{e.Name, e.MessageFormat, base64.StdEncoding.EncodeToString(e.Payload)})
	}
	rendered.WriteString("}\n")
	evaluateDir := filepath.Join(driverDir, "evaluate")
	source, err := os.ReadFile(testdataPath(t, "evaluate/main.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(evaluateDir, "main.go"), string(source))
	writeFile(t, filepath.Join(evaluateDir, "cases_gen.go"), rendered.String())
	scratch := t.TempDir()
	casesPath := filepath.Join(scratch, "cases.json")
	writeFile(t, casesPath, string(mustJSON(t, inputs)))
	result := runGo(t, goBin, scratch, driverEnv(nil), "run", "-C", driverDir, "./evaluate", casesPath)
	if result.exitCode != 0 {
		t.Fatalf("the evaluate driver exited %d:\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
	}
	outcomes := map[string][]byte{}
	for _, line := range bytes.Split(bytes.TrimSpace(result.stdout), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var named struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(line, &named); err != nil {
			t.Fatalf("an outcome line is not JSON: %q", line)
		}
		outcomes[named.Name] = line
	}
	for _, e := range s.Evaluations {
		outcome, ok := outcomes[e.Name]
		if !ok {
			t.Errorf("evaluate case %s has no outcome", e.Name)
			continue
		}
		if err := s.JudgeEvaluation(e, outcome); err != nil {
			t.Error(err)
		}
	}
}
