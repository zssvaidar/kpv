// Package python is the Python runtime generator (#17): a codegen.Generator
// that turns a pipeline whose language is python into the project under
// generated/ that python3 -m generated starts, following #89's runtime
// contract (internal/runtimecontract/CLAUDE.md). Expressions and field paths
// reach the code only as #90's parsed tree (render.go); every variable name,
// exit code and the default consumer group come from runtimecontract.
//
// The generator is pure: it reads nothing and writes nothing, and codegen.Run
// decides where its files go. CLAUDE.md lists the files it emits.
package python

import (
	"bytes"
	"embed"
	"fmt"
	"path"
	"strings"
	"text/template"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/expression"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

// ConfluentKafkaVersion is the client version #89 names for the Python
// runtime, pinned with == in generated/requirements.txt.
const ConfluentKafkaVersion = "2.16.2"

// The emitted files, relative to generated/, each from templates/<name>.tmpl.
var emitted = []string{"__init__.py", "__main__.py", "kafka_adapter.py", "pipeline.py", "requirements.txt", "runtime.py"}

var templates = template.Must(template.New("python").Funcs(template.FuncMap{"py": pyString}).
	ParseFS(templateFiles, "templates/*.tmpl"))

// New returns the Python generator.
func New() codegen.Generator {
	return codegen.GeneratorFunc("python", generate)
}

type data struct {
	ID       string
	LogLevel string

	SourceID, SourceTopic, SourceFormat, ConsumerGroup, AutoOffsetReset string

	DestinationID, DestinationTopic, DestinationFormat, Acks string
	PreserveKey                                              bool

	Expressions []renderedExpression
	Steps       []string

	ExitStopped, ExitKafkaFailure, ExitStepFailure, ExitConfiguration int

	SourceVariables, DestinationVariables       []string
	DeadLetterStepHeader, DeadLetterFieldHeader string

	ConfluentKafkaVersion string
}

type renderedExpression struct {
	Name string
	Code string
}

func generate(model *pipeline.Pipeline) ([]codegen.File, error) {
	if model.Language != pipeline.LanguagePython {
		return nil, fmt.Errorf("python generator: the pipeline's language is %q, not python", model.Language)
	}
	steps, err := pipeline.TypedSteps(model)
	if err != nil {
		return nil, fmt.Errorf("python generator: %w", err)
	}
	d := data{
		ID:                    string(model.ID),
		LogLevel:              string(model.RuntimeConfiguration.LogLevel),
		SourceID:              string(model.Source.ID),
		SourceTopic:           string(model.Source.Topic),
		SourceFormat:          string(pipeline.MessageFormatJson),
		ConsumerGroup:         rc.DefaultConsumerGroup(string(model.ID)),
		AutoOffsetReset:       string(model.Source.AutoOffsetReset),
		DestinationID:         string(model.Destination.ID),
		DestinationTopic:      string(model.Destination.Topic),
		DestinationFormat:     string(model.Destination.MessageFormat),
		Acks:                  string(model.Destination.Acks),
		PreserveKey:           model.Destination.PreserveKey,
		ExitStopped:           rc.ExitStopped,
		ExitKafkaFailure:      rc.ExitKafkaFailure,
		ExitStepFailure:       rc.ExitStepFailure,
		ExitConfiguration:     rc.ExitConfiguration,
		SourceVariables:       rc.Names(rc.Source),
		DestinationVariables:  rc.Names(rc.Destination),
		DeadLetterStepHeader:  rc.DeadLetterStepHeader,
		DeadLetterFieldHeader: rc.DeadLetterFieldHeader,
		ConfluentKafkaVersion: ConfluentKafkaVersion,
	}
	if model.Source.MessageFormat != nil {
		d.SourceFormat = string(*model.Source.MessageFormat)
	}
	if model.Source.ConsumerGroupID != nil {
		d.ConsumerGroup = *model.Source.ConsumerGroupID
	}
	for _, step := range steps {
		code, err := d.step(step)
		if err != nil {
			return nil, fmt.Errorf("python generator: step %s: %w", step.StepID(), err)
		}
		d.Steps = append(d.Steps, code)
	}
	files := make([]codegen.File, 0, len(emitted))
	for _, name := range emitted {
		var out bytes.Buffer
		if err := templates.ExecuteTemplate(&out, name+".tmpl", d); err != nil {
			return nil, fmt.Errorf("python generator: %s: %w", name, err)
		}
		files = append(files, codegen.File{Path: name, Content: out.Bytes()})
	}
	return files, nil
}

// checkReference is #89's generation refusals for a customCode reference on
// any step type.
func checkReference(ref *pipeline.CustomCodeReference) error {
	first, _, _ := strings.Cut(ref.Path, "/")
	switch {
	case strings.EqualFold(first, codegen.GeneratedDir):
		return fmt.Errorf("customCode.path %q is under generated/, which is the tool's", ref.Path)
	case strings.EqualFold(ref.Path, "pipeline.yaml"):
		return fmt.Errorf("customCode.path %q is the pipeline file", ref.Path)
	case path.Ext(ref.Path) != ".py":
		return fmt.Errorf("customCode.path %q does not end in .py", ref.Path)
	}
	return nil
}

func (d *data) expression(text string) (string, error) {
	tree, err := expression.ParseExpression(text)
	if err != nil {
		return "", fmt.Errorf("the expression does not parse: %w", err)
	}
	name := fmt.Sprintf("_expression_%d", len(d.Expressions))
	d.Expressions = append(d.Expressions, renderedExpression{Name: name, Code: Render(tree, "payload")})
	return name, nil
}

func fieldPath(text string) ([]string, error) {
	parsed, err := expression.ParseFieldPath(text)
	if err != nil {
		return nil, fmt.Errorf("the field path does not parse: %w", err)
	}
	return parsed.Segments, nil
}

func (d *data) step(step pipeline.Step) (string, error) {
	if ref := step.CustomCodeRef(); ref != nil {
		if err := checkReference(ref); err != nil {
			return "", err
		}
	}
	id := pyString(string(step.StepID()))
	switch s := step.(type) {
	case *pipeline.FilterStep:
		name, err := d.expression(string(s.Configuration.Expression))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_r.Filter(%s, %s, %s)", id, name, pyBool(s.Configuration.KeepOnMatch)), nil
	case *pipeline.TransformStep:
		var mappings []string
		for _, mapping := range s.Configuration.Mappings {
			target, err := fieldPath(string(mapping.TargetField))
			if err != nil {
				return "", err
			}
			name, err := d.expression(string(mapping.Expression))
			if err != nil {
				return "", err
			}
			mappings = append(mappings, fmt.Sprintf("(%s, %s)", pyTuple(target), name))
		}
		return fmt.Sprintf("_r.Transform(%s, (%s), %s)", id, joinTuple(mappings), pyBool(s.Configuration.DropUnmappedFields)), nil
	case *pipeline.ValidateStep:
		var rules []string
		for _, rule := range s.Configuration.Rules {
			segments, err := fieldPath(string(rule.Field))
			if err != nil {
				return "", err
			}
			fieldType := "None"
			if rule.FieldType != nil {
				fieldType = pyString(string(*rule.FieldType))
			}
			rules = append(rules, fmt.Sprintf("(%s, %s, %s, %s)", pyTuple(segments),
				pyString(strings.Join(segments, ".")), pyBool(rule.Required), fieldType))
		}
		topic := "None"
		if s.Configuration.OnInvalid == pipeline.ValidateStepConfigurationOnInvalidDeadLetter {
			if s.Configuration.DeadLetterTopic == nil {
				return "", fmt.Errorf("onInvalid is deadLetter and there is no deadLetterTopic")
			}
			topic = pyString(string(*s.Configuration.DeadLetterTopic))
		}
		return fmt.Sprintf("_r.Validate(%s, (%s), %s, %s)", id, joinTuple(rules),
			pyString(string(s.Configuration.OnInvalid)), topic), nil
	case *pipeline.CustomCodeStep:
		if s.CustomCode == nil {
			return "", fmt.Errorf("a custom-code step with no customCode")
		}
		timeout := "None"
		if s.Configuration.TimeoutMs != nil {
			timeout = fmt.Sprint(*s.Configuration.TimeoutMs)
		}
		return fmt.Sprintf("_r.CustomCode(%s, %s, %s, %s)", id, pyString(s.CustomCode.Path),
			pyString(s.Configuration.Entrypoint), timeout), nil
	}
	return "", fmt.Errorf("an unknown step type %q", step.StepType())
}

func pyBool(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

// pyTuple is a parenthesized tuple of string literals, one element or more.
func pyTuple(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = pyString(item)
	}
	return "(" + joinTuple(quoted) + ")"
}

// joinTuple writes the inside of a tuple: "a," for one element.
func joinTuple(items []string) string {
	if len(items) == 1 {
		return items[0] + ","
	}
	return strings.Join(items, ", ")
}
