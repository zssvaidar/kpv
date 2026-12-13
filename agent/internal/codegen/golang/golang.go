// Package golang is the Go runtime generator (#19): a codegen.Generator
// that turns a pipeline whose language is go into the project under
// generated/ that `go run -C generated .` builds and starts, following
// #89's runtime contract (internal/runtimecontract/CLAUDE.md). Expressions
// and field paths reach the code only as #90's parsed tree (render.go);
// every variable name, exit code and the default consumer group come from
// runtimecontract.
//
// The generator is pure: it reads nothing and writes nothing, and
// codegen.Run decides where its files go. Emitted .go files are formatted
// with go/format as they are generated, so they are gofmt-clean by
// construction. CLAUDE.md lists the files it emits.
package golang

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/expression"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

// FranzGoVersion is the client version #89 names for the Go runtime, the
// one require of generated/go.mod.
const FranzGoVersion = "v1.22.3"

// GoVersion is the go directive of generated/go.mod and go.work: the go
// directive of agent/go.mod at the time of writing, held against that file
// by a test.
const GoVersion = "1.27.3"

// The emitted files, relative to generated/, each from templates/<name>.tmpl.
var emitted = []string{
	"go.mod", "go.sum", "go.work", "main.go",
	"kpv/kpv.go", "kpv/config.go", "kpv/expr.go", "kpv/run.go",
	"pipeline/pipeline.go", "adapter/adapter.go",
}

var templates = template.Must(template.New("golang").Funcs(template.FuncMap{"quote": goString}).
	ParseFS(templateFiles, "templates/*.tmpl"))

// New returns the Go generator.
func New() codegen.Generator {
	return codegen.GeneratorFunc("go", generate)
}

type customImport struct {
	Alias string
	Path  string
}

type data struct {
	ID       string
	LogLevel string

	SourceID, SourceTopic, SourceFormat, ConsumerGroup, AutoOffsetReset string

	DestinationID, DestinationTopic, DestinationFormat, Acks string
	PreserveKey                                              bool

	HasCustomCode bool
	CustomImports []customImport
	Expressions   []renderedExpression
	Steps         []string

	ExitStopped, ExitKafkaFailure, ExitStepFailure, ExitConfiguration int

	SourceVariables, DestinationVariables       []string
	DeadLetterStepHeader, DeadLetterFieldHeader string

	FranzVersion string
	GoVersion    string
}

type renderedExpression struct {
	Name string
	Code string
}

func generate(model *pipeline.Pipeline) ([]codegen.File, error) {
	if model.Language != pipeline.LanguageGo {
		return nil, fmt.Errorf("golang generator: the pipeline's language is %q, not go", model.Language)
	}
	steps, err := pipeline.TypedSteps(model)
	if err != nil {
		return nil, fmt.Errorf("golang generator: %w", err)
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
		FranzVersion:          FranzGoVersion,
		GoVersion:             GoVersion,
	}
	if d.LogLevel == "" {
		d.LogLevel = "info"
	}
	if model.Source.MessageFormat != nil {
		d.SourceFormat = string(*model.Source.MessageFormat)
	}
	if model.Source.ConsumerGroupID != nil {
		d.ConsumerGroup = *model.Source.ConsumerGroupID
	}
	if d.AutoOffsetReset == "" {
		d.AutoOffsetReset = "latest"
	}
	if d.DestinationFormat == "" {
		d.DestinationFormat = "json"
	}
	if d.Acks == "" {
		d.Acks = "all"
	}
	imports := map[string]string{}
	for _, step := range steps {
		code, err := d.step(step, imports)
		if err != nil {
			return nil, fmt.Errorf("golang generator: step %s: %w", step.StepID(), err)
		}
		d.Steps = append(d.Steps, code)
	}
	// CustomImports were appended in first-use order by step.
	files := make([]codegen.File, 0, len(emitted))
	for _, name := range emitted {
		var out bytes.Buffer
		if err := templates.ExecuteTemplate(&out, path.Base(name)+".tmpl", d); err != nil {
			return nil, fmt.Errorf("golang generator: %s: %w", name, err)
		}
		content := out.Bytes()
		if strings.HasSuffix(name, ".go") {
			formatted, err := format.Source(content)
			if err != nil {
				return nil, fmt.Errorf("golang generator: %s does not format: %w", name, err)
			}
			content = formatted
		}
		files = append(files, codegen.File{Path: name, Content: content})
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
	case path.Ext(ref.Path) != ".go":
		return fmt.Errorf("customCode.path %q does not end in .go", ref.Path)
	}
	return nil
}

func (d *data) expression(text string) (string, error) {
	tree, err := expression.ParseExpression(text)
	if err != nil {
		return "", fmt.Errorf("the expression does not parse: %w", err)
	}
	name := fmt.Sprintf("expression%d", len(d.Expressions))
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

// customImportFor returns the alias under which the user's package holding
// customCodePath is imported, recording the import on first use. The
// alias is the generator's, never the declared package name's, because the
// generator is pure and reads no user file.
func (d *data) customImportFor(imports map[string]string, customCodePath string) string {
	dir := path.Dir(customCodePath)
	importPath := "kpv.local/user"
	if dir != "." {
		importPath += "/" + dir
	}
	if alias, ok := imports[importPath]; ok {
		return alias
	}
	alias := fmt.Sprintf("userstep%d", len(d.CustomImports))
	imports[importPath] = alias
	d.CustomImports = append(d.CustomImports, customImport{Alias: alias, Path: importPath})
	return alias
}

func goStringList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = strconv.Quote(item)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}

func (d *data) step(step pipeline.Step, imports map[string]string) (string, error) {
	if ref := step.CustomCodeRef(); ref != nil {
		if err := checkReference(ref); err != nil {
			return "", err
		}
	}
	id := strconv.Quote(string(step.StepID()))
	switch s := step.(type) {
	case *pipeline.FilterStep:
		name, err := d.expression(string(s.Configuration.Expression))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("kpv.Filter(%s, %s, %s)", id, name, strconv.FormatBool(s.Configuration.KeepOnMatch)), nil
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
			mappings = append(mappings, fmt.Sprintf("{Target: %s, Expression: %s}", goStringList(target), name))
		}
		return fmt.Sprintf("kpv.Transform(%s, []kpv.Mapping{%s}, %s)", id,
			strings.Join(mappings, ", "), strconv.FormatBool(s.Configuration.DropUnmappedFields)), nil
	case *pipeline.ValidateStep:
		var rules []string
		for _, rule := range s.Configuration.Rules {
			segments, err := fieldPath(string(rule.Field))
			if err != nil {
				return "", err
			}
			fieldType := ""
			if rule.FieldType != nil {
				fieldType = string(*rule.FieldType)
			}
			rules = append(rules, fmt.Sprintf("{Segments: %s, Field: %s, Required: %s, FieldType: %s}",
				goStringList(segments), strconv.Quote(strings.Join(segments, ".")),
				strconv.FormatBool(rule.Required), strconv.Quote(fieldType)))
		}
		topic := ""
		if s.Configuration.OnInvalid == pipeline.ValidateStepConfigurationOnInvalidDeadLetter {
			if s.Configuration.DeadLetterTopic == nil {
				return "", fmt.Errorf("onInvalid is deadLetter and there is no deadLetterTopic")
			}
			topic = string(*s.Configuration.DeadLetterTopic)
		}
		return fmt.Sprintf("kpv.Validate(%s, []kpv.Rule{%s}, %s, %s)", id,
			strings.Join(rules, ", "), strconv.Quote(string(s.Configuration.OnInvalid)), strconv.Quote(topic)), nil
	case *pipeline.CustomCodeStep:
		if s.CustomCode == nil {
			return "", fmt.Errorf("a custom-code step with no customCode")
		}
		entrypoint := s.Configuration.Entrypoint
		if entrypoint == "" || !unicode.IsUpper(rune(entrypoint[0])) {
			return "", fmt.Errorf("the entrypoint %q does not start with an upper-case letter", entrypoint)
		}
		alias := d.customImportFor(imports, s.CustomCode.Path)
		d.HasCustomCode = true
		timeout := 0
		if s.Configuration.TimeoutMs != nil {
			timeout = *s.Configuration.TimeoutMs
		}
		return fmt.Sprintf("kpv.CustomCode(%s, %s.%s, %d)", id, alias, entrypoint, timeout), nil
	}
	return "", fmt.Errorf("an unknown step type %q", step.StepType())
}
