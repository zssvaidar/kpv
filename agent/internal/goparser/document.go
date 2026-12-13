package goparser

import "fmt"

// The contract document this parser writes (schema/parser.schema.json,
// generated into internal/parser/models_gen.go). It is written out here
// rather than built from the generated structs because a parser's answer is
// JSON bytes, exactly what a sidecar would write to stdout, and the harness
// validates those bytes.
const contractVersion = 1

// The two statuses and the two stage types this parser emits.
const (
	statusParsed      = "parsed"
	statusUnparseable = "unparseable"

	stageKafkaSource      = "kafkaSource"
	stageKafkaDestination = "kafkaDestination"
)

// The sentences this parser answers with. Every warning it writes is one of
// these, so CLAUDE.md can list them all.
const (
	// noClientSentence is the shared no-stage sentence ("Writing a language
	// parser", internal/parser/CLAUDE.md).
	noClientSentence = "No " + coveredName + " consumer or producer was recognized."
	// unsupportedSentence names a client outside the covered set.
	unsupportedSentence = "This file uses %s (%s), which the Go parser does not recognize. It recognizes %s (%s)."
	// constraintSentence is a build-constrained file, which is never read as
	// active code.
	constraintSentence = "A build constraint (%s) may exclude this file, so it was not read as active code."
	// panicSentence is a panic recovered at this package's boundary.
	panicSentence = "Go could not parse this file (%v)."
	// failureSentence is any parse failure that is not a syntax error with a
	// position.
	failureSentence = panicSentence
)

type span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type docStage struct {
	Type          string         `json:"type"`
	Range         span           `json:"range"`
	Configuration map[string]any `json:"configuration"`
}

type docRegion struct {
	Range  span   `json:"range"`
	Reason string `json:"reason,omitempty"`
}

type docWarning struct {
	Message string `json:"message"`
	Range   *span  `json:"range,omitempty"`
}

type document struct {
	Contract     int          `json:"contract"`
	Status       string       `json:"status"`
	Stages       []docStage   `json:"stages"`
	Unrecognized []docRegion  `json:"unrecognized"`
	Warnings     []docWarning `json:"warnings"`
}

// newDocument is an empty parsed document: every list is present and empty,
// because the contract requires all four keys.
func newDocument(status string) document {
	return document{
		Contract:     contractVersion,
		Status:       status,
		Stages:       []docStage{},
		Unrecognized: []docRegion{},
		Warnings:     []docWarning{},
	}
}

// topicStage is a stage whose configuration is the one topic the mapping
// (#42) reads.
func topicStage(stageType string, where span, topic string) docStage {
	return docStage{Type: stageType, Range: where, Configuration: map[string]any{"topic": topic}}
}

// unparseableDocument is what a file this parser could not read answers: no
// stage, the whole file (trimmed) as one region, and the one warning saying
// why.
func unparseableDocument(source []byte, message string) document {
	answer := newDocument(statusUnparseable)
	answer.Unrecognized = regions(source, nil)
	answer.Warnings = append(answer.Warnings, docWarning{Message: message})
	return answer
}

// isSpace is the ASCII whitespace a region is trimmed of, as the other
// parsers trim it.
func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

// regions are the gaps the stages leave: the file's start to the first
// stage, between each two, and after the last, each trimmed of leading and
// trailing ASCII whitespace and dropped when nothing is left. Trimming takes
// ASCII bytes only, so a region never starts or ends inside a character.
func regions(source []byte, stages []docStage) []docRegion {
	found := []docRegion{}
	add := func(start, end int) {
		for start < end && isSpace(source[start]) {
			start++
		}
		for end > start && isSpace(source[end-1]) {
			end--
		}
		if start < end {
			found = append(found, docRegion{Range: span{Start: start, End: end}})
		}
	}
	at := 0
	for _, stage := range stages {
		add(at, stage.Range.Start)
		at = stage.Range.End
	}
	add(at, len(source))
	return found
}

// unsupportedWarning names a client outside the covered set, with the range
// of the import that named it.
func unsupportedWarning(found client, path string, where span) docWarning {
	message := fmt.Sprintf(unsupportedSentence, found.name, path, coveredName, coveredPackage)
	return docWarning{Message: message, Range: &where}
}
