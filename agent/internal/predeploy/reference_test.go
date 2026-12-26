// The custom-code references and entrypoints the generators refuse, held
// against the generators themselves: predeploy writes the rules again
// because it imports no generator.

package predeploy

import (
	"context"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	"github.com/zssvaidar/kpv/agent/internal/codegen/python"
	"github.com/zssvaidar/kpv/agent/internal/codegen/typescript"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// customStepCalling is a customCode step, enrich, naming path and entrypoint.
func customStepCalling(path, entrypoint string) string {
	return `{ "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "` + entrypoint + `" }, "customCode": { "path": "` + path + `" } }`
}

// filterNaming is a filter step, enrich, that also names a custom-code path.
func filterNaming(path string) string {
	return `{ "id": "enrich", "type": "filter", "configuration": { "expression": "status == 'paid'" }, "customCode": { "path": "` + path + `" } }`
}

// Each document is schema-valid. Its generator refuses it exactly when Check
// answers a requiredConfig error, on the step, and a refused file is not
// read.
func TestTheGeneratorsRefuseWhatRequiredConfigReports(t *testing.T) {
	t.Parallel()
	languages := []struct {
		name      string
		extension string
		other     string
		generator codegen.Generator
	}{
		{"python", ".py", ".ts", python.New()},
		{"typescript", ".ts", ".go", typescript.New()},
		{"go", ".go", ".py", golang.New()},
	}
	for _, l := range languages {
		lowerCase := ""
		if l.name == "go" {
			lowerCase = messageGoEntrypoint
		}
		cases := []struct {
			what    string
			step    string
			message string
		}{
			{"a file of the language", customStepCalling("src/steps"+l.extension, "Enrich"), ""},
			{"a file at the top", customStepCalling("steps"+l.extension, "Enrich"), ""},
			{"generated further down", customStepCalling("src/generated/steps"+l.extension, "Enrich"), ""},
			{"a name that starts with generated", customStepCalling("generated-steps/steps"+l.extension, "Enrich"), ""},
			{"under generated", customStepCalling("generated/steps"+l.extension, "Enrich"), messageGeneratedCode},
			{"under generated in capitals", customStepCalling("Generated/steps"+l.extension, "Enrich"), messageGeneratedCode},
			{"generated itself", customStepCalling("generated", "Enrich"), messageGeneratedCode},
			{"the pipeline file", customStepCalling("pipeline.yaml", "Enrich"), messagePipelineFile},
			{"the pipeline file in capitals", customStepCalling("Pipeline.YAML", "Enrich"), messagePipelineFile},
			{"a pipeline.yaml further down", customStepCalling("src/pipeline.yaml", "Enrich"), messageWrongExtension},
			{"another language's file", customStepCalling("src/steps"+l.other, "Enrich"), messageWrongExtension},
			{"no extension", customStepCalling("src/steps", "Enrich"), messageWrongExtension},
			{"the extension in capitals", customStepCalling("src/steps.PY", "Enrich"), messageWrongExtension},
			{"the messages file", customStepCalling("kpv-messages.json", "Enrich"), messageWrongExtension},
			{"a filter naming a file of the language", filterNaming("src/filter" + l.extension), ""},
			{"a filter naming a file under generated", filterNaming("generated/filter" + l.extension), messageGeneratedCode},
			{"a filter naming another language's file", filterNaming("src/filter" + l.other), messageWrongExtension},
			{"a lower-case entrypoint", customStepCalling("src/steps"+l.extension, "enrich"), lowerCase},
			{"an entrypoint that starts with an underscore", customStepCalling("src/steps"+l.extension, "_Enrich"), lowerCase},
		}
		for _, c := range cases {
			t.Run(l.name+"/"+c.what, func(t *testing.T) {
				t.Parallel()
				document := pipelineWith(l.name, c.step)
				model, _, err := pipeline.Parse([]byte(document))
				if err != nil {
					t.Fatalf("the document is not schema-valid: %v", err)
				}
				if _, err := l.generator.Generate(model); (err != nil) != (c.message != "") {
					t.Errorf("the generator answered %v, want a refusal: %t", err, c.message != "")
				}
				files := newSources(nil)
				read := func(string) ([]byte, error) { return files.read("any") }
				files.files = map[string]string{"any": "fine"}
				findings := Check(context.Background(), Input{
					JSON: []byte(document), ReadSource: read,
					Parsers: map[pipeline.Language]*parser.Parser{pipeline.Language(l.name): byContent},
				})
				if c.message == "" {
					if len(findings) != 0 {
						t.Errorf("findings are %+v, want none", findings)
					}
					return
				}
				oneCodeFinding(t, findings, LevelError, KindRequiredConfig, "enrich", c.message)
				if c.message != messageGoEntrypoint && files.total() != 0 {
					t.Errorf("a refused file was read %d times", files.total())
				}
			})
		}
	}
}
