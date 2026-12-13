// Package image is the runtime container image generator (#20): a
// codegen.Generator that turns a pipeline's language into the Dockerfile
// and Dockerfile.dockerignore under generated/ that build the small,
// reproducible, non-root image running #89's start command for that
// language, with the pipeline directory as the build context. CLAUDE.md
// lists what each stage does, the pinned bases and the recorded checks.
//
// The generator is pure and a function of the model's language only: two
// pipelines of one language differing in id, topics, steps or connections
// generate byte-identical files, which is what one image per language means.
// It never reads the filesystem and never emits kpv-manifest.json (codegen.Run
// refuses that path to every generator). codegen.Run decides where its files
// go.
package image

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

//go:embed templates/*.tmpl
var templateFiles embed.FS

// The fixed numeric UID:GID the final stage of every image runs as, written
// in CLAUDE.md. Copies in are root-owned and world-readable, so they are
// readable but not writable by this user.
const userIDGID = "10001:10001"

// The pinned bases. Every FROM is an exact tag plus a @sha256: digest, never
// latest. The language version in each tag is #89's: Python's tag carries
// runtimecontract.LowestPython, Node's the major of .nvmrc and Go's build
// stage the go directive of agent/go.mod; image_test.go holds each tag
// against its source. Digests are the registry index digests read at build
// time (CLAUDE.md records them with the Docker and BuildKit versions).
const (
	pythonPatchSuffix = ".22-slim-bookworm"
	pythonDigest      = "sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370"

	nodeTag    = "24.22.1-bookworm-slim"
	nodeDigest = "sha256:be8204d4bd327363357f532187b752ff62759c31bedf98e9e18fc08c9cbd605c"

	goTag    = "1.27.3-bookworm"
	goDigest = "sha256:dc0963f32053e4bc451d24d87e3892d42d01021b61f093e98eb95c0352bb84b0"

	debianTag    = "12.12-slim"
	debianDigest = "sha256:d5d3f9c23164ea16f31852f95bd5959aad1c5e854332fe00f7b3a20fcc9f635c"
)

// New returns the image generator.
func New() codegen.Generator {
	return codegen.GeneratorFunc("image", generate)
}

type data struct {
	PythonFrom string
	NodeFrom   string
	GoFrom     string
	DebianFrom string
	UserIDGID  string
}

func generate(model *pipeline.Pipeline) ([]codegen.File, error) {
	var dockerfileTemplate string
	switch model.Language {
	case pipeline.LanguagePython:
		dockerfileTemplate = "python.tmpl"
	case pipeline.LanguageTypescript:
		dockerfileTemplate = "typescript.tmpl"
	case pipeline.LanguageGo:
		dockerfileTemplate = "go.tmpl"
	default:
		return nil, fmt.Errorf("image generator: the pipeline's language is %q, not python, typescript or go", model.Language)
	}
	d := data{
		PythonFrom: "python:" + rc.LowestPython + pythonPatchSuffix + "@" + pythonDigest,
		NodeFrom:   "node:" + nodeTag + "@" + nodeDigest,
		GoFrom:     "golang:" + goTag + "@" + goDigest,
		DebianFrom: "debian:" + debianTag + "@" + debianDigest,
		UserIDGID:  userIDGID,
	}
	templates := template.Must(template.New("image").ParseFS(templateFiles, "templates/*.tmpl"))
	render := func(name string) ([]byte, error) {
		var out bytes.Buffer
		if err := templates.ExecuteTemplate(&out, name, d); err != nil {
			return nil, fmt.Errorf("image generator: %s: %w", name, err)
		}
		return out.Bytes(), nil
	}
	dockerfile, err := render(dockerfileTemplate)
	if err != nil {
		return nil, err
	}
	ignore, err := render("dockerignore.tmpl")
	if err != nil {
		return nil, err
	}
	return []codegen.File{
		{Path: "Dockerfile", Content: dockerfile},
		{Path: "Dockerfile.dockerignore", Content: ignore},
	}, nil
}
