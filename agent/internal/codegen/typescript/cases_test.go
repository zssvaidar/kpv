// Every #89 runtime case and generation refusal and every #90 evaluate case
// for typescript, through casetest: each case is generated with codegen.Run
// into its own scratch pipeline directory and its broker-free core run on
// the real node with a fake consumer and producer (testdata/driver.mjs).

package typescript

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/codegen/casetest"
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
	s, err := casetest.New(t, "typescript", runtimeCases, expressionCases)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestEveryCasePasses is one test, so one Suite sees every case judged and
// fails it for any that was not.
func TestEveryCasePasses(t *testing.T) {
	t.Parallel()
	node := nodeBinary(t)
	s := suite(t)
	t.Run("runtime", func(t *testing.T) { t.Parallel(); runtimeCases(t, s, node) })
	t.Run("refusal", func(t *testing.T) { t.Parallel(); refusals(t, s) })
	t.Run("evaluate", func(t *testing.T) { t.Parallel(); evaluations(t, s, node) })
}

func runtimeCases(t *testing.T, s *casetest.Suite, node string) {
	driver := testdataPath(t, "driver.mjs")
	for _, c := range s.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, c.Pipeline, c.Files)
			p.generateOK(t, parse(t, c.Pipeline))
			scratch := t.TempDir()
			input, err := c.DriverInput()
			if err != nil {
				t.Fatal(err)
			}
			inputPath := filepath.Join(scratch, "input.json")
			reportPath := filepath.Join(scratch, "report.json")
			writeFile(t, inputPath, string(input))
			// The working directory is elsewhere: custom code is found
			// from the pipeline directory, not from here.
			result := runNode(t, node, scratch, c.Environment, driver, p.pipe, inputPath, reportPath)
			report, _ := os.ReadFile(reportPath)
			if err := s.Judge(c, casetest.Result{Report: report, ExitCode: result.exitCode, Stdout: result.stdout}); err != nil {
				t.Errorf("%v\nstdout:\n%s\nstderr:\n%s", err, result.stdout, result.stderr)
			}
		})
	}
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

// evaluations renders every #90 evaluate case's tree with Render into one
// module and runs it against runtime.ts on node.
func evaluations(t *testing.T, s *casetest.Suite, node string) {
	document := []byte(`{"id": "evaluate", "language": "typescript",
		"source": {"id": "in", "type": "kafkaSource", "topic": "in"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	p := newProject(t, document, nil)
	p.generateOK(t, parse(t, document))

	runtimeURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(p.pipe, "generated", "runtime.ts"))}).String()
	var module strings.Builder
	fmt.Fprintf(&module, "import * as _r from %s;\n", tsString(runtimeURL))
	type evaluateInput struct {
		Name     string `json:"name"`
		Function string `json:"function"`
		Format   string `json:"format"`
		Payload  string `json:"payload"`
	}
	var inputs []evaluateInput
	for i, e := range s.Evaluations {
		function := fmt.Sprintf("case_%d", i)
		fmt.Fprintf(&module, "\nexport function %s(payload: unknown): unknown {\n  return %s;\n}\n", function, Render(e.Tree, "payload"))
		inputs = append(inputs, evaluateInput{e.Name, function, e.MessageFormat, base64.StdEncoding.EncodeToString(e.Payload)})
	}
	scratch := t.TempDir()
	modulePath := filepath.Join(scratch, "rendered.mts")
	casesPath := filepath.Join(scratch, "cases.json")
	writeFile(t, modulePath, module.String())
	writeFile(t, casesPath, string(mustJSON(t, inputs)))
	result := runNode(t, node, scratch, nil, testdataPath(t, "evaluate.mjs"), p.pipe, modulePath, casesPath)
	if result.exitCode != 0 {
		t.Fatalf("evaluate.mjs exited %d:\n%s", result.exitCode, result.stderr)
	}
	outcomes := map[string][]byte{}
	for _, line := range bytes.Split(bytes.TrimSpace(result.stdout), []byte("\n")) {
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
