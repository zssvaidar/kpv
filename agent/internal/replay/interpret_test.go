package replay

import (
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// A transform with no mappings evaluates no expression, so a replay of a
// pipeline holding only that step lists no expressionEvaluation. The
// schema refuses an empty mappings list (minItems 1), so no pipeline the
// catalog opens reaches this; it is held here, below the catalog.
func TestATransformWithNoMappingsEvaluatesNoExpression(t *testing.T) {
	t.Parallel()
	model := &pipeline.Pipeline{}
	step := &pipeline.TransformStep{ID: "empty", Configuration: pipeline.TransformConfiguration{Mappings: []pipeline.FieldMapping{}}}
	built := compile(model, []pipeline.Step{step})
	if built.steps[0].expressionBearing() {
		t.Fatal("a transform with no mappings is expression-bearing")
	}
	inputs := []decodedMessage{{message: Message{Timestamp: "2026-12-17T09:00:00.000Z"}, payload: []byte(`{}`)}}
	results := []MessageResult{{Stages: []Stage{{StepID: "empty", StepType: StepTransform, Status: StatusOK}}, Outcome: OutcomeOK}}
	for _, divergence := range divergencesFor(built, inputs, results) {
		if divergence.Kind == DivergenceExpressionEvaluation {
			t.Errorf("a transform with no mappings is reported as evaluating an expression")
		}
	}
}
