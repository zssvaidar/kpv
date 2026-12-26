// The Go half of the shared deploy fixtures (#32). The TypeScript half
// is packages/schema/src/deploy-fixtures.test.ts and reads the same
// file, so what the agent sends and takes and what the browser parses
// and sends are held to the same cases.

package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// deployFixtures is the one set of fixtures, outside the Go module.
	deployFixtures = "../../../schema/fixtures/deploy-responses.json"
	// deploySchemaCopy is the copy of schema/deploy.schema.json
	// generation writes beside the generated structs, for these tests only.
	deploySchemaCopy = "deploy.schema.json"
	deploySchemaID   = "https://github.com/zssvaidar/kpv/schema/deploy.schema.json"
)

type deployFixtureFile struct {
	Requests          directoryFixtureSet `json:"requests"`
	Reports           directoryFixtureSet `json:"reports"`
	Errors            directoryFixtureSet `json:"errors"`
	Statuses          directoryFixtureSet `json:"statuses"`
	Logs              directoryFixtureSet `json:"logs"`
	PairingViolations struct {
		Reports  []directoryFixtureCase `json:"reports"`
		Errors   []directoryFixtureCase `json:"errors"`
		Statuses []directoryFixtureCase `json:"statuses"`
		Logs     []directoryFixtureCase `json:"logs"`
	} `json:"pairingViolations"`
}

// deploySchemaSet is every shape in the deploy schema, compiled.
type deploySchemaSet struct {
	request, report, failure, status, logs *jsonschema.Schema
}

func deploySchemas(t *testing.T) deploySchemaSet {
	t.Helper()
	raw, err := os.ReadFile(deploySchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(deploySchemaID, document); err != nil {
		t.Fatalf("add the generated schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(deploySchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	return deploySchemaSet{
		request: compile(""),
		report:  compile("#/$defs/deployReport"),
		failure: compile("#/$defs/deployError"),
		status:  compile("#/$defs/deployStatus"),
		logs:    compile("#/$defs/deployLogs"),
	}
}

func loadDeployFixtures(t *testing.T) deployFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(deployFixtures))
	if err != nil {
		t.Fatalf("read the shared deploy fixtures: %v", err)
	}
	var loaded deployFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared deploy fixtures: %v", err)
	}
	for name, set := range map[string]directoryFixtureSet{
		"requests": loaded.Requests, "reports": loaded.Reports, "errors": loaded.Errors, "statuses": loaded.Statuses, "logs": loaded.Logs,
	} {
		if len(set.Valid) == 0 || len(set.Invalid) == 0 {
			t.Fatalf("the %s fixtures have %d valid and %d invalid cases, want some of each", name, len(set.Valid), len(set.Invalid))
		}
	}
	if len(loaded.PairingViolations.Reports) == 0 || len(loaded.PairingViolations.Errors) == 0 || len(loaded.PairingViolations.Statuses) == 0 || len(loaded.PairingViolations.Logs) == 0 {
		t.Fatal("there are no pairing violations, so the pairings are not tested")
	}
	return loaded
}

// deployStepOrders are the step lists a report may follow: deploy,
// stop and recreate, in order.
var deployStepOrders = [][]DeployStepName{
	{
		DeployStepNamePrerequisites, DeployStepNameValidation, DeployStepNameEnvironment,
		DeployStepNameGenerate, DeployStepNameUp, DeployStepNameCleanup,
	},
	{DeployStepNameDown},
	{
		DeployStepNamePrerequisites, DeployStepNameValidation, DeployStepNameEnvironment,
		DeployStepNameGenerate, DeployStepNameDown, DeployStepNameUp, DeployStepNameCleanup,
	},
}

func deployStepOrderMatches(steps []DeployStep) ([]DeployStepName, bool) {
	for _, order := range deployStepOrders {
		if len(steps) != len(order) {
			continue
		}
		match := true
		for i := range order {
			if steps[i].Step != order[i] {
				match = false
				break
			}
		}
		if match {
			return order, true
		}
	}
	return nil, false
}

// deployPairingsHold reports whether a shape keeps the pairings the
// schema states in words: the steps match one operation's list exactly
// (deploy, stop or recreate) in order, output only on the up, down and
// cleanup steps, findings paired with their levels and kinds
// (syntaxUnchecked only as a warning, the other kinds only as errors, a
// block id never empty and on every finding but a schema finding and the
// connection finding about a reserved environment variable name), the
// validation step failed exactly when an error finding is present (and a
// stop has no findings and no validation step), a problem exactly when a
// step failed with validationFailed only on that validation failure and
// downFailed exactly when the down step failed, each problem field with
// exactly its kind, an error's reason exactly with rootUnavailable and
// its sentences exactly with prerequisites, and networking never on a
// stop's report (#45).
// reservedNameSentence is the one connection sentence about the
// pipeline rather than a block: a KPV_ name its runtime configuration
// lists, which is reserved for its connections.
var reservedNameSentence = regexp.MustCompile(`^the pipeline lists KPV_[A-Z0-9_]+, which is reserved for its connections, as an environment variable$`)

// findingMayOmitBlock reports whether a finding may come without a block
// id: a schema finding about the pipeline, and the reserved-name
// connection finding. Every other finding names its block.
func findingMayOmitBlock(finding DeployFinding) bool {
	switch finding.Kind {
	case DeployFindingKindSchema:
		return true
	case DeployFindingKindConnection:
		return reservedNameSentence.MatchString(finding.Message)
	}
	return false
}

func deployPairingsHold(value any) bool {
	switch typed := value.(type) {
	case *DeployReport:
		order, ok := deployStepOrderMatches(typed.Steps)
		if !ok {
			return false
		}
		if len(order) == 1 && order[0] == DeployStepNameDown && typed.Networking != nil {
			return false
		}
		failed := false
		downFailed := false
		validationIndex := -1
		for i, step := range typed.Steps {
			if step.Output != nil && step.Step != DeployStepNameUp && step.Step != DeployStepNameDown && step.Step != DeployStepNameCleanup {
				return false
			}
			if step.Step == DeployStepNameValidation {
				validationIndex = i
			}
			if step.Status == DeployStepStatusFailed {
				failed = true
				if step.Step == DeployStepNameDown {
					downFailed = true
				}
			}
		}
		validationFailed := validationIndex >= 0 && typed.Steps[validationIndex].Status == DeployStepStatusFailed
		hasError := false
		for _, finding := range typed.Findings {
			if (finding.Kind == DeployFindingKindSyntaxUnchecked) != (finding.Level == DeployFindingLevelWarning) {
				return false
			}
			if finding.BlockID != nil && *finding.BlockID == "" {
				return false
			}
			if finding.BlockID == nil && !findingMayOmitBlock(finding) {
				return false
			}
			if finding.Level == DeployFindingLevelError {
				hasError = true
			}
		}
		if validationIndex < 0 {
			if len(typed.Findings) != 0 || validationFailed {
				return false
			}
		} else if hasError != validationFailed {
			return false
		}
		if validationFailed {
			if typed.Problem == nil || typed.Problem.Kind != DeployProblemKindValidationFailed {
				return false
			}
		} else if typed.Problem != nil && typed.Problem.Kind == DeployProblemKindValidationFailed {
			return false
		}
		if (typed.Problem != nil && typed.Problem.Kind == DeployProblemKindDownFailed) != downFailed {
			return false
		}
		if (typed.Problem != nil) != failed {
			return false
		}
		return typed.Problem == nil || deployProblemPaired(typed.Problem)
	case *DeployError:
		return (typed.Error == DeployErrorKindRootUnavailable) == (typed.Reason != nil) &&
			(typed.Error == DeployErrorKindPrerequisites) == (typed.Sentences != nil)
	case *DeployStatus:
		// The step is present exactly while running, a running deploy
		// has an id and no report, and a finished report carries its id.
		if typed.Running != (typed.Step != nil) {
			return false
		}
		if typed.Running && (typed.DeployID == nil || typed.Report != nil) {
			return false
		}
		if typed.Report != nil && typed.DeployID == nil {
			return false
		}
		switch typed.State {
		case DeployRuntimeStateFailed:
			if typed.ExitCode == nil {
				return false
			}
		case DeployRuntimeStateStopped:
			if typed.ExitCode != nil && *typed.ExitCode != 0 {
				return false
			}
		default:
			if typed.ExitCode != nil {
				return false
			}
		}
		return typed.Reason == nil || typed.State == DeployRuntimeStateUnknown
	case *DeployLogs:
		// Before any follower: no generation, following false, no ended,
		// no seqs or dropped lines, empty lines. With a generation:
		// following true exactly without ended, false exactly with ended.
		// firstSeq rides exactly with non-empty lines and names the first
		// retained seq; droppedBefore is firstSeq - 1; retained seqs are
		// contiguous and lastSeq is the last of them. Empty lines means
		// lastSeq and droppedBefore are 0 and firstSeq is absent.
		if typed.Generation == nil {
			return !typed.Following && typed.Ended == nil && typed.FirstSeq == nil &&
				typed.LastSeq == 0 && typed.DroppedBefore == 0 && len(typed.Lines) == 0
		}
		if typed.Following && typed.Ended != nil {
			return false
		}
		if !typed.Following && typed.Ended == nil {
			return false
		}
		if len(typed.Lines) == 0 {
			return typed.FirstSeq == nil && typed.LastSeq == 0 && typed.DroppedBefore == 0
		}
		if typed.FirstSeq == nil || *typed.FirstSeq != typed.Lines[0].Seq {
			return false
		}
		if typed.LastSeq != typed.Lines[len(typed.Lines)-1].Seq {
			return false
		}
		if typed.DroppedBefore != *typed.FirstSeq-1 {
			return false
		}
		for i := range typed.Lines {
			if typed.Lines[i].Seq != *typed.FirstSeq+i {
				return false
			}
		}
		return true
	}
	return true
}

func deployProblemPaired(problem *DeployProblem) bool {
	if (problem.Kind == DeployProblemKindGeneratorFailed) != (problem.Generator != nil) {
		return false
	}
	if (problem.Kind == DeployProblemKindUpFailed || problem.Kind == DeployProblemKindDownFailed) != (problem.ProcessKind != nil) {
		return false
	}
	if problem.Paths != nil && problem.Kind != DeployProblemKindConflicts && problem.Kind != DeployProblemKindGenerateFailed {
		return false
	}
	if problem.Kind == DeployProblemKindConflicts && len(problem.Paths) == 0 {
		return false
	}
	if problem.Kind != DeployProblemKindEnvironmentRefused &&
		(problem.Variable != nil || problem.BlockID != nil || problem.Connection != nil) {
		return false
	}
	return true
}

func TestTheDeployFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	fixtures := loadDeployFixtures(t)
	schemas := deploySchemas(t)
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
	}{
		{"request", fixtures.Requests, schemas.request, func() any { return &DeployRequest{} }},
		{"report", fixtures.Reports, schemas.report, func() any { return &DeployReport{} }},
		{"error", fixtures.Errors, schemas.failure, func() any { return &DeployError{} }},
		{"status", fixtures.Statuses, schemas.status, func() any { return &DeployStatus{} }},
		{"logs", fixtures.Logs, schemas.logs, func() any { return &DeployLogs{} }},
	} {
		for _, fixture := range group.set.Valid {
			t.Run(group.name+"/"+fixture.Name, func(t *testing.T) {
				if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
					t.Fatalf("should be valid (%s): %v", fixture.Why, err)
				}
				into := group.into()
				if err := json.Unmarshal(fixture.Body, into); err != nil {
					t.Fatalf("does not parse into the generated struct: %v", err)
				}
				again, err := json.Marshal(into)
				if err != nil {
					t.Fatalf("does not marshal back: %v", err)
				}
				if err := group.schema.Validate(decodeDocument(t, again)); err != nil {
					t.Fatalf("not valid after a round trip (%s): %v", again, err)
				}
				if !deployPairingsHold(into) {
					t.Errorf("breaks a pairing the schema states: %s", fixture.Body)
				}
				if failure, ok := into.(*DeployError); ok && deployFailures[failure.Error].message != failure.Message {
					t.Errorf("the %s message is not the handler table's: %q", failure.Error, failure.Message)
				}
			})
		}
		for _, fixture := range group.set.Invalid {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err == nil {
				t.Errorf("%s %s should be invalid (%s), and the schema accepted it", group.name, fixture.Name, fixture.Why)
			}
		}
	}
	for _, group := range []struct {
		cases  []directoryFixtureCase
		schema *jsonschema.Schema
		into   func() any
	}{
		{fixtures.PairingViolations.Reports, schemas.report, func() any { return &DeployReport{} }},
		{fixtures.PairingViolations.Errors, schemas.failure, func() any { return &DeployError{} }},
		{fixtures.PairingViolations.Statuses, schemas.status, func() any { return &DeployStatus{} }},
		{fixtures.PairingViolations.Logs, schemas.logs, func() any { return &DeployLogs{} }},
	} {
		for _, fixture := range group.cases {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("pairing violation %s should pass the schema: %v", fixture.Name, err)
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Fatalf("%s does not parse: %v", fixture.Name, err)
			}
			if deployPairingsHold(into) {
				t.Errorf("pairing violation %s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		}
	}
}
