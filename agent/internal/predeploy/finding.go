// Package predeploy runs the pre-deploy validation (#36, slice 1): the
// pipeline schema's validation and the required-configuration checks the
// generators would otherwise refuse later during generation, reported as
// structured findings before a deploy writes the environment or
// generates anything. It reads no file, starts nothing, builds nothing
// and writes nothing.
//
// The wire shape is schema/deploy.schema.json's DeployFinding, whose
// level and kind words this package mirrors as its own types so the
// deploy service can carry findings without importing httpapi.
package predeploy

// Level says what a finding does to deployment. The values are
// schema/deploy.schema.json's DeployFindingLevel.
type Level string

// The finding levels.
const (
	// LevelError blocks the deploy at the validation step. Nothing is
	// written, generated or built.
	LevelError Level = "error"
	// LevelWarning is reported and the deploy proceeds.
	LevelWarning Level = "warning"
)

// Kind names the check a finding came from. The values are
// schema/deploy.schema.json's DeployFindingKind. Slice 1 emits
// KindSchema and KindRequiredConfig only; the others arrive with slice 2.
type Kind string

// The finding kinds.
const (
	// KindSchema is pipeline schema validation, duplicate step
	// identifiers included.
	KindSchema Kind = "schema"
	// KindRequiredConfig is a required configuration the schema does not
	// state itself.
	KindRequiredConfig Kind = "requiredConfig"
	// KindConnection is a connection reference that does not resolve to a
	// usable connection (slice 2).
	KindConnection Kind = "connection"
	// KindSyntax is custom-code text that does not parse (slice 2).
	KindSyntax Kind = "syntax"
	// KindSyntaxUnchecked is a syntax check that could not run because
	// its language toolchain is absent; a warning only (slice 2).
	KindSyntaxUnchecked Kind = "syntaxUnchecked"
	// KindSource is a custom-code file the agent could not read
	// (slice 2).
	KindSource Kind = "source"
)

// Finding is one pre-deploy validation finding: structured data, never
// a formatted string, quoting no credential value, file content or
// absolute path. BlockID names the block the finding belongs to; it is
// nil for a pipeline-level finding and never points at an arbitrary
// block.
type Finding struct {
	Level   Level
	Kind    Kind
	BlockID *string
	Message string
}
