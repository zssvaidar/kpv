// Package compose is the Compose file generator (#21): a codegen.Generator
// that emits exactly generated/compose.yaml, one deterministic
// single-service Compose v2 definition per pipeline, beside the runtime
// generator #17-#19 and the image generator #20 supply. It only names the
// service and points it at the Dockerfile #20 emits and the pipeline-root
// .env #23 writes; bringing the project up is deploy's (#32).
//
// Generate receives only the model, so where the pipeline lives is bound at
// construction: NewFor captures a catalog location (root, directory) and the
// returned generator is pure per instance. Its output is a function of the
// captured pair plus model.ID and runtimeConfiguration.networkMode, and of
// nothing else — language, topics, steps and connections change no byte,
// which the tests hold. In docker mode the service joins its own bridge
// network and reaches the host as host.docker.internal (extra_hosts); in
// host mode it shares the host's network and names no network at all. ProjectName is the
// exported naming helper deploy consumes for its compose -p argument; it
// never re-derives or re-sanitizes a name itself (#32).
//
// The generator is pure: it reads nothing and writes nothing, and codegen.Run
// decides where its file goes. CLAUDE.md lists the naming algorithm, the
// emitted shape and what may and may not influence a byte.
package compose

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
	"text/template"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

var templates = template.Must(template.New("compose").ParseFS(templateFiles, "templates/*.tmpl"))

// maxPrefixLength caps the sanitized form of the pipeline ID in a project
// name. Builder-pinned (<= 24, #21): with the separator and the 12 hex of
// hash below, a project name is at most 37 bytes however long the ID is.
const maxPrefixLength = 24

// hashHexLength is how many hex digits of the SHA-256 join the prefix.
// Builder-pinned (#21): collisions also differ in their prefix unless the
// IDs sanitize alike, and those differ in the raw ID the hash covers.
const hashHexLength = 12

// fallbackPrefix starts the name when the ID sanitizes to nothing that can
// start a Compose project name — an empty ID, or one of only separators and
// characters outside the set. A pipeline parsed through internal/pipeline
// never does this (its ID pattern starts with a letter); the helper is
// deploy's surface for any inputs, so it still answers a legal name.
const fallbackPrefix = "kpv"

// ProjectName is the Compose project name for the pipeline pipelineID living
// at (root, directory): the catalog Location fields as listed (root the real
// path string, directory "" when the root is itself the pipeline) plus the
// model ID, exactly what #32 passes to compose -p. It is
//
//	sanitize(pipelineID) + "-" + 12 hex of sha256(root ‖ NUL ‖ directory ‖ NUL ‖ pipelineID)
//
// where sanitize lowercases the ID, maps every character outside
// [a-z0-9_-] to "-", caps the result at 24 characters, and drops leading
// separators, answering fallbackPrefix when nothing usable is left. The raw
// ID is hashed, so IDs that sanitize alike (Foo and foo) still differ,
// as do the same ID in two directories. The result always matches
// ^[a-z0-9][a-z0-9_-]*$ and is at most 37 bytes, stable across runs and
// machines: no hostname, time, map order or filesystem state enters it.
func ProjectName(root, directory, pipelineID string) string {
	sum := sha256.Sum256([]byte(root + "\x00" + directory + "\x00" + pipelineID))
	return sanitizePrefix(pipelineID) + "-" + hex.EncodeToString(sum[:])[:hashHexLength]
}

// sanitizePrefix is ProjectName's first half, above.
func sanitizePrefix(pipelineID string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(pipelineID) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	prefix := b.String()
	if len(prefix) > maxPrefixLength {
		prefix = prefix[:maxPrefixLength]
	}
	prefix = strings.TrimLeft(prefix, "-_")
	if prefix == "" {
		return fallbackPrefix
	}
	return prefix
}

// NewFor returns the compose generator bound to one pipeline location: root
// is the catalog Location's Root (the authorized root's real path) and
// directory its Directory ("" when the root is itself the pipeline). The
// returned generator's Name is "compose".
func NewFor(root, directory string) codegen.Generator {
	return codegen.GeneratorFunc("compose", func(model *pipeline.Pipeline) ([]codegen.File, error) {
		if model == nil {
			return nil, fmt.Errorf("compose generator: no pipeline model")
		}
		var host bool
		switch mode := model.RuntimeConfiguration.NetworkMode; mode {
		case pipeline.RuntimeConfigurationNetworkModeDocker:
		case pipeline.RuntimeConfigurationNetworkModeHost:
			host = true
		default:
			return nil, fmt.Errorf("compose generator: unknown network mode %q", mode)
		}
		project := ProjectName(root, directory, string(model.ID))
		var out bytes.Buffer
		if err := templates.ExecuteTemplate(&out, "compose.yaml.tmpl", struct {
			Project string
			Host    bool
		}{Project: project, Host: host}); err != nil {
			return nil, fmt.Errorf("compose generator: compose.yaml: %w", err)
		}
		return []codegen.File{{Path: "compose.yaml", Content: out.Bytes()}}, nil
	})
}
