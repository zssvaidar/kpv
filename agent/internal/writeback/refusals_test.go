// Refusals, each checked for its reason, and the rest of the contract: the
// topic rule is the schema's, nothing changes for the same topic, a canceled
// context or a parser that cannot run is an error and not a refusal.

package writeback

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

const (
	pyEscaped    = "from confluent_kafka import Producer\np = Producer({})\np.produce(\"pa\\x69d\")\n"
	pyComment2   = "from confluent_kafka import Producer\np = Producer({})\np.produce('paid')  # a note\n"
	pyOnlyBody   = "from confluent_kafka import Producer\np = Producer({})\ndef send():\n    p.produce('paid')\n"
	pyOnlyIf     = "from confluent_kafka import Producer\np = Producer({})\nif True:\n    p.produce('paid')\n"
	pyBroken     = "from confluent_kafka import Producer\np = Producer({}\n"
	tsEscaped    = tsHeader + "await producer.send({ topic: \"pa\\u0069d\", messages: [] });\n"
	tsForBody    = tsHeader + "async function run() {\n  for (;;)\n    await producer.send({ topic: \"out\", messages: [] });\n}\n"
	tsElseBody   = tsHeader + "async function run(x) {\n  if (x) {\n  } else\n    await producer.send({ topic: \"out\", messages: [] });\n}\n"
	tsLabel      = tsHeader + "async function run() {\n  done:\n    await producer.send({ topic: \"out\", messages: [] });\n}\n"
	tsJoinParen  = tsHeader + "const x = String(1)\nawait producer.send({ topic: \"out\", messages: [] });\n(async () => {})();\n"
	tsJoinArray  = tsHeader + "const y = String(1)\nawait producer.send({ topic: \"out\", messages: [] });\n// a comment between\n[1, 2].forEach(() => {});\n"
	tsTwoOnLine  = tsHeader + "await producer.send({ topic: \"a\", messages: [] }); await producer.send({ topic: \"b\", messages: [] });\n"
	goEscaped    = goImports + "func main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(context.TODO(), &kgo.Record{Topic: \"pa\\x69d\"}, nil)\n}\n"
	goImportUse  = goImports + "func main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tdefer client.Close()\n\tclient.Produce(context.TODO(), &kgo.Record{Topic: \"out\"}, nil)\n}\n"
	goOneLine    = goImports + "func main() {\n\tctx := context.Background()\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(ctx, &kgo.Record{Topic: \"a\"}, nil); client.Produce(ctx, &kgo.Record{Topic: \"b\"}, nil)\n}\n"
	goSourceOnly = goRaw
	goVarUse     = goImports + "func main() {\n\tctx := context.Background()\n\tdefer ctx.Done()\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(ctx, &kgo.Record{Topic: \"out\"}, nil)\n}\n"
)

func TestEveryRefusalSaysWhy(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		language pipeline.Language
		source   string
		edit     Edit
		want     Reason
	}{
		{"a file that does not parse", python, pyBroken, edit("kafkaDestination-1", "x"), ReasonUnparseable},
		{"a block that is not there", python, pyModule, edit("kafkaDestination-9", "x"), ReasonUnknownBlock},
		{"a delete of no block", typescript, tsModule, remove(""), ReasonUnknownBlock},
		{"an opaque block edited", python, pyModule, edit("unsupportedCode-1", "x"), ReasonOpaqueBlock},
		{"an opaque block deleted", golang, goLoop, remove("unsupportedCode-2"), ReasonOpaqueBlock},
		{"another setting changed", python, pyModule, Edit{Action: ActionEdit, BlockID: "kafkaDestination-1", Wanted: map[string]any{"topic": "x", "partition": 1}}, ReasonSetting},
		{"another setting with the topic unchanged", golang, goLoop, Edit{Action: ActionEdit, BlockID: "kafkaSource-1", Wanted: map[string]any{"topic": "orders", "group": "kpv"}}, ReasonSetting},
		{"an insert with another setting", typescript, tsModule, Edit{Action: ActionInsert, Type: kafkaDestination, Wanted: map[string]any{"topic": "x", "key": "k"}}, ReasonSetting},
		{"a topic Kafka refuses", python, pyModule, edit("kafkaDestination-1", "bad topic!"), ReasonTopic},
		{"a topic over 249 characters", golang, goLoop, edit("kafkaDestination-1", strings.Repeat("a", 250)), ReasonTopic},
		{"an empty topic", typescript, tsModule, edit("kafkaSource-1", ""), ReasonTopic},
		{"a topic that is not text", python, pyModule, Edit{Action: ActionEdit, BlockID: "kafkaDestination-1", Wanted: map[string]any{"topic": 5}}, ReasonTopic},
		{"an insert with a slash in the topic", golang, goLoop, insert("a/b"), ReasonTopic},
		{"an escaped literal in Python", python, pyEscaped, edit("kafkaDestination-1", "x"), ReasonLiteral},
		{"an escaped literal in TypeScript", typescript, tsEscaped, edit("kafkaDestination-1", "x"), ReasonLiteral},
		{"an escaped literal in Go", golang, goEscaped, edit("kafkaDestination-1", "x"), ReasonLiteral},
		{"an escaped literal copied", python, pyEscaped, insert("x"), ReasonLiteral},
		{"an insert of a source", python, pyModule, Edit{Action: ActionInsert, Type: kafkaSource, Wanted: topic("x")}, ReasonStepType},
		{"an insert of a filter", typescript, tsModule, Edit{Action: ActionInsert, Type: "filter", Wanted: topic("x")}, ReasonStepType},
		{"an insert with no destination in Python", python, pyBefore, insert("x"), ReasonNothingToCopy},
		{"an insert with no destination in Go", golang, goSourceOnly, insert("x"), ReasonNothingToCopy},
		{"two statements on one line, Python", python, pyOneLine, insert("x"), ReasonPlacement},
		{"two statements on one line, TypeScript", typescript, tsTwoOnLine, insert("x"), ReasonPlacement},
		{"two statements on one line, Go", golang, goOneLine, insert("x"), ReasonPlacement},
		{"a comment after the statement", python, pyComment2, insert("x"), ReasonPlacement},
		{"a for body without braces, insert", typescript, tsForBody, insert("x"), ReasonPlacement},
		{"a for body without braces, delete", typescript, tsForBody, remove("kafkaDestination-1"), ReasonPlacement},
		{"an else body without braces, insert", typescript, tsElseBody, insert("x"), ReasonPlacement},
		{"an else body without braces, delete", typescript, tsElseBody, remove("kafkaDestination-1"), ReasonPlacement},
		{"a labeled statement, delete", typescript, tsLabel, remove("kafkaDestination-1"), ReasonPlacement},
		{"a delete that joins a parenthesis", typescript, tsJoinParen, remove("kafkaDestination-1"), ReasonPlacement},
		{"a delete that joins a bracket after a comment", typescript, tsJoinArray, remove("kafkaDestination-1"), ReasonPlacement},
		{"a Go source deleted", golang, goLoop, remove("kafkaSource-1"), ReasonGoSource},
		{"a Go delete that leaves a variable unused", golang, goVarUse, remove("kafkaDestination-1"), ReasonUnused},
		{"a Go delete that leaves a variable and an import unused", golang, goSync, remove("kafkaDestination-1"), ReasonUnused},
		{"a Go delete that leaves an import unused", golang, goImportUse, remove("kafkaDestination-1"), ReasonUnused},
		{"a Go delete that leaves the context unused", golang, goInside, remove("kafkaDestination-1"), ReasonUnused},
		{"a Python function whose only statement is the stage", python, pyOnlyBody, remove("kafkaDestination-1"), ReasonMapsBack},
		{"a Python if whose only statement is the stage", python, pyOnlyIf, remove("kafkaDestination-1"), ReasonMapsBack},
	}
	seen := map[Reason]bool{}
	for _, test := range cases {
		seen[test.want] = true
		t.Run(string(test.language)+"/"+test.name, func(t *testing.T) {
			t.Parallel()
			result, err := apply(t, test.language, test.source, test.edit)
			if result != nil {
				t.Fatalf("written back as %q", result.Source)
			}
			refusal := refusalOf(t, err)
			if refusal.Reason != test.want {
				t.Fatalf("refused as %s (%s), want %s", refusal.Reason, refusal.Message, test.want)
			}
			if refusal.Message == "" || strings.Contains(refusal.Message, "\n") || !strings.HasSuffix(refusal.Message, ".") {
				t.Fatalf("the message %q is not one sentence", refusal.Message)
			}
			for _, line := range strings.Split(test.source, "\n") {
				if line = strings.TrimSpace(line); len(line) > 3 && strings.Contains(refusal.Message, line) {
					t.Fatalf("the message %q names a line of the file", refusal.Message)
				}
			}
			if test.want == ReasonMapsBack && refusal.Mapped == nil {
				t.Fatal("a text that did not map back carries no mapping")
			}
		})
	}
	for _, reason := range []Reason{ReasonUnparseable, ReasonUnknownBlock, ReasonOpaqueBlock, ReasonSetting, ReasonTopic,
		ReasonLiteral, ReasonStepType, ReasonNothingToCopy, ReasonPlacement, ReasonGoSource, ReasonUnused, ReasonMapsBack} {
		if !seen[reason] {
			t.Errorf("no case is refused as %s", reason)
		}
	}
}

func TestTheTopicRuleIsTheSchemas(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../schema/pipeline.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Pattern   string `json:"pattern"`
			MinLength int    `json:"minLength"`
			MaxLength int    `json:"maxLength"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	rule, ok := schema.Defs["kafkaTopic"]
	if !ok || rule.Pattern != topicPattern || rule.MinLength != topicMinLength || rule.MaxLength != topicMaxLength {
		t.Fatalf("the schema's kafkaTopic is %+v, the write-back's %q %d..%d", rule, topicPattern, topicMinLength, topicMaxLength)
	}
}

func TestTheSameTopicChangesNothing(t *testing.T) {
	t.Parallel()
	for language, source := range map[pipeline.Language]string{python: pyModule, typescript: tsModule, golang: goLoop} {
		t.Run(string(language), func(t *testing.T) {
			t.Parallel()
			result, err := apply(t, language, source, edit("kafkaSource-1", "orders"))
			if err != nil {
				t.Fatal(err)
			}
			if result.Changed || string(result.Source) != source || result.Mapped == nil {
				t.Fatalf("the same topic answered %+v", result)
			}
			// The answer shares no memory with the input.
			input := []byte(source)
			again, err := Apply(context.Background(), parserFor(t, language), language, input, edit("kafkaSource-1", "orders"))
			if err != nil {
				t.Fatal(err)
			}
			again.Source[0] = '#'
			if string(input) != source {
				t.Fatal("the answer is the input slice")
			}
		})
	}
}

func TestACanceledContextEndsIt(t *testing.T) {
	t.Parallel()
	for language, source := range map[pipeline.Language]string{python: pyModule, typescript: tsModule, golang: goLoop} {
		t.Run(string(language), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			result, err := Apply(ctx, parserFor(t, language), language, []byte(source), insert("audit"))
			var refusal *Refusal
			if result != nil || err == nil || errors.As(err, &refusal) || !errors.Is(err, context.Canceled) {
				t.Fatalf("a canceled context answered %v, %v", result, err)
			}
		})
	}
}

func TestAParserThatCannotRunIsAnErrorNotARefusal(t *testing.T) {
	t.Parallel()
	failing := parser.InProcess(func(context.Context, []byte) ([]byte, error) {
		return nil, errors.New("the parser broke")
	}, parser.Options{})
	for name, test := range map[string]struct {
		parser *parser.Parser
		kind   parser.Kind
	}{
		"no parser":                {nil, parser.KindUnavailable},
		"a parser with no program": {&parser.Parser{}, parser.KindUnavailable},
		"a parser that fails":      {failing, parser.KindCrashed},
	} {
		result, err := Apply(context.Background(), test.parser, python, []byte(pyModule), edit("kafkaSource-1", "x"))
		var refusal *Refusal
		if result != nil || err == nil || errors.As(err, &refusal) {
			t.Fatalf("%s answered %v, %v; want an error that is not a refusal", name, result, err)
		}
		if test.kind != parser.KindCrashed && parser.KindOf(err) != test.kind {
			t.Fatalf("%s answered %v, want %s", name, err, test.kind)
		}
	}
	// An action or a language this package does not know is an error too.
	if _, err := Apply(context.Background(), nil, "cobol", []byte(pyModule), edit("kafkaSource-1", "x")); err == nil {
		t.Fatal("an unknown language was written back")
	}
	if _, err := apply(t, golang, goLoop, Edit{Action: "rename", BlockID: "kafkaSource-1"}); err == nil || errors.As(err, new(*Refusal)) {
		t.Fatalf("an unknown action answered %v", err)
	}
}
