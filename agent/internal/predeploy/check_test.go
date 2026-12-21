// The pre-deploy validation (#36, slice 1) at the Check surface: the
// schema category (which the deploy route cannot reach, because the
// catalog refuses a schema-invalid pipeline.yaml at open) and each
// required-configuration case, against crafted pipeline JSON documents.

package predeploy

import (
	"context"
	"strings"
	"testing"
)

const cleanPipeline = `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "runtimeConfiguration": { "networkMode": "docker" }
}`

func check(t *testing.T, document string) []Finding {
	t.Helper()
	return Check(context.Background(), Input{JSON: []byte(document)})
}

func blockName(finding Finding) string {
	if finding.BlockID == nil {
		return ""
	}
	return *finding.BlockID
}

func TestACleanPipelineHasNoFindings(t *testing.T) {
	t.Parallel()
	if findings := check(t, cleanPipeline); len(findings) != 0 {
		t.Fatalf("a clean pipeline reported %d findings: %+v", len(findings), findings)
	}
}

func TestAnEmptyDocumentHasNoFindings(t *testing.T) {
	t.Parallel()
	if findings := Check(context.Background(), Input{}); len(findings) != 0 {
		t.Fatalf("an empty document reported %d findings: %+v", len(findings), findings)
	}
}

func TestDuplicateStepIdentifiersAreSchemaErrorsOnThatStep(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "enrich" }, "customCode": { "path": "src/steps.py" } },
    { "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "mark" }, "customCode": { "path": "src/steps.py" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) != 1 {
		t.Fatalf("want one schema finding for the duplicate id, got %d: %+v", len(findings), findings)
	}
	finding := findings[0]
	if finding.Level != LevelError || finding.Kind != KindSchema {
		t.Errorf("want an error schema finding, got %s %s", finding.Level, finding.Kind)
	}
	if got := blockName(finding); got != "enrich" {
		t.Errorf("the duplicate id finding names block %q, want the offending step %q", got, "enrich")
	}
	if finding.Message != messageUniqueBy {
		t.Errorf("message is %q, want %q", finding.Message, messageUniqueBy)
	}
}

func TestAMissingStepFieldIsAttributedToThatStep(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "customCode", "customCode": { "path": "src/steps.py" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) == 0 {
		t.Fatal("a step missing its required configuration reported no findings")
	}
	for _, finding := range findings {
		if finding.Kind != KindSchema || finding.Level != LevelError {
			t.Errorf("want error schema findings only, got %+v", finding)
		}
		if got := blockName(finding); got != "enrich" {
			t.Errorf("step-level schema finding names block %q, want %q", got, "enrich")
		}
	}
	foundRequired := false
	for _, finding := range findings {
		if finding.Message == messageRequired {
			foundRequired = true
		}
	}
	if !foundRequired {
		t.Errorf("no finding carries the required-field sentence: %+v", findings)
	}
}

func TestAMissingRootFieldIsAPipelineLevelFinding(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) == 0 {
		t.Fatal("a pipeline missing its language reported no findings")
	}
	for _, finding := range findings {
		if finding.Kind != KindSchema || finding.Level != LevelError {
			t.Errorf("want error schema findings only, got %+v", finding)
		}
		if finding.BlockID != nil {
			t.Errorf("a root-level schema finding names block %q, want no block id", *finding.BlockID)
		}
	}
}

func TestSchemaMessagesNeverQuoteTheOffendingValue(t *testing.T) {
	t.Parallel()
	const sentinel = "SENTINEL_secret_value_9f3a"
	findings := check(t, `{
  "id": "orders",
  "language": "`+sentinel+`",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "`+sentinel+`", "configuration": { } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) < 2 {
		t.Fatalf("want a finding for the bad language and the bad step type, got %d: %+v", len(findings), findings)
	}
	for _, finding := range findings {
		if strings.Contains(finding.Message, sentinel) {
			t.Errorf("finding message quotes the document's value: %q", finding.Message)
		}
	}
}

func TestRequiredConfigWithoutCustomCodeIsAnErrorOnThatStep(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "enrich" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) != 1 || findings[0].Kind != KindRequiredConfig || findings[0].Level != LevelError ||
		blockName(findings[0]) != "enrich" || findings[0].Message != messageNoCustomCode {
		t.Fatalf("want one requiredConfig error on enrich naming the missing custom code, got %+v", findings)
	}
}

func TestRequiredConfigWithEmptyEntrypointIsAnErrorOnThatStep(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "" }, "customCode": { "path": "src/steps.py" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	required := 0
	for _, finding := range findings {
		switch finding.Kind {
		case KindRequiredConfig:
			required++
			if finding.Level != LevelError || blockName(finding) != "enrich" || finding.Message != messageNoEntrypoint {
				t.Errorf("want the empty-entrypoint error on enrich, got %+v", finding)
			}
		case KindSchema:
			// The pipeline schema itself rejects an empty entrypoint
			// (minLength 1 and the identifier pattern), so the schema
			// category reports it too; the required-config check is the
			// generators' own refusal kept in finding form. The catalog
			// refuses such a document at open, so this is reachable at
			// Check only.
		default:
			t.Errorf("unexpected finding kind %s: %+v", finding.Kind, finding)
		}
	}
	if required != 1 {
		t.Fatalf("want one requiredConfig finding for the empty entrypoint, got %d: %+v", required, findings)
	}
}

func TestRequiredConfigDeadLetterWithoutTopicIsAnErrorOnThatStep(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "check", "type": "validate", "configuration": { "rules": [ { "field": "order.id" } ], "onInvalid": "deadLetter" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) != 1 || findings[0].Kind != KindRequiredConfig || findings[0].Level != LevelError ||
		blockName(findings[0]) != "check" || findings[0].Message != messageNoDeadLetterTopic {
		t.Fatalf("want one requiredConfig error on check naming the missing dead-letter topic, got %+v", findings)
	}
}

func TestAValidateStepWithItsDeadLetterTopicHasNoFindings(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "check", "type": "validate", "configuration": { "rules": [ { "field": "order.id" } ], "onInvalid": "deadLetter", "deadLetterTopic": "orders.dead" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) != 0 {
		t.Fatalf("a validate step naming its dead-letter topic reported findings: %+v", findings)
	}
}

func TestFindingsAreDeterministicAndInOrder(t *testing.T) {
	t.Parallel()
	document := `{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "first", "type": "customCode", "configuration": { "entrypoint": "first" } },
    { "id": "second", "type": "validate", "configuration": { "rules": [ { "field": "order.id" } ], "onInvalid": "deadLetter" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`
	first := check(t, document)
	second := check(t, document)
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("want two required-config findings, got %d and %d: %+v", len(first), len(second), first)
	}
	for i := range first {
		if first[i].Message != second[i].Message || blockName(first[i]) != blockName(second[i]) {
			t.Fatalf("repeated checks disagree at %d: %+v vs %+v", i, first[i], second[i])
		}
	}
	if blockName(first[0]) != "first" || blockName(first[1]) != "second" {
		t.Errorf("required-config findings are not in step order: %+v", first)
	}
}

func TestCheckDoesNotMutateItsInput(t *testing.T) {
	t.Parallel()
	document := []byte(`{
  "id": "orders",
  "language": "python",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "enrich", "type": "customCode", "configuration": { "entrypoint": "enrich" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	unchanged := append([]byte(nil), document...)
	findings := Check(context.Background(), Input{JSON: document})
	if len(findings) == 0 {
		t.Fatal("the blocked document reported no findings")
	}
	if string(document) != string(unchanged) {
		t.Errorf("Check changed its input bytes:\nbefore %s\nafter %s", unchanged, document)
	}
}

func TestSchemaFindingsComeBeforeRequiredConfigFindingsInLocationOrder(t *testing.T) {
	t.Parallel()
	findings := check(t, `{
  "language": "not-a-language",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    { "id": "first", "type": "customCode", "configuration": { "entrypoint": "first" } },
    { "id": "second", "type": "validate", "configuration": { "rules": [ { "field": "order.id" } ], "onInvalid": "deadLetter" } }
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`)
	if len(findings) != 4 {
		t.Fatalf("want two schema findings then two required-config findings, got %d: %+v", len(findings), findings)
	}
	for i, kind := range []Kind{KindSchema, KindSchema, KindRequiredConfig, KindRequiredConfig} {
		if findings[i].Kind != kind || findings[i].Level != LevelError {
			t.Errorf("finding %d is %s %s, want error %s: %+v", i, findings[i].Level, findings[i].Kind, kind, findings[i])
		}
	}
	if findings[0].BlockID != nil || findings[0].Message != messageRequired {
		t.Errorf("the root-level missing field is %+v, want required with no block", findings[0])
	}
	if got := blockName(findings[1]); got != "" {
		t.Errorf("the bad language finding names block %q, want no block", got)
	}
	if findings[1].Message != messageEnum {
		t.Errorf("the bad language finding message is %q, want the enum sentence", findings[1].Message)
	}
	if blockName(findings[2]) != "first" || findings[2].Message != messageNoCustomCode {
		t.Errorf("the first required-config finding is %+v, want first's missing custom code", findings[2])
	}
	if blockName(findings[3]) != "second" || findings[3].Message != messageNoDeadLetterTopic {
		t.Errorf("the second required-config finding is %+v, want second's missing topic", findings[3])
	}
}
