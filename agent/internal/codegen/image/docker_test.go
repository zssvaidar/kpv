// Docker tests for the emitted images (#20). They build and run real
// images from generated pipelines and need a Docker daemon, registry pulls
// of the pinned bases in the Dockerfiles and, for the dependency installs,
// network. With KPV_TEST_DOCKER unset they skip naming the variable; these
// tests are not wired into CI (#93 owns CI image tests). The exact hand-run
// commands, Docker/BuildKit versions, recorded sizes and outcomes per
// language are recorded in CLAUDE.md.

package image

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recordedSizes is the compressed size (docker image inspect {{.Size}})
// recorded in CLAUDE.md per language; a build growing more than 20% past it
// fails below.
var recordedSizes = map[string]int64{
	"python":     171602415,
	"typescript": 265924920,
	"go":         89437677,
}

const canaryPassword = "kpv20-canary-password-do-not-leak"

func dockerPath(t *testing.T) string {
	t.Helper()
	if os.Getenv("KPV_TEST_DOCKER") == "" {
		t.Skip("KPV_TEST_DOCKER is not set; the image docker tests skip (with it set they need a Docker daemon, registry pulls and dependency network)")
	}
	path, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker is not on PATH; the image docker tests need it")
	}
	_, code := runDocker(t, "", 30*time.Second, "info", "--format", "{{.ServerVersion}}")
	if code != 0 {
		t.Skip("the Docker daemon is unreachable (docker info failed); the image docker tests need it")
	}
	return path
}

func runDocker(t *testing.T, dir string, timeout time.Duration, args ...string) ([]byte, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, "docker", args...)
	command.Dir = dir
	var out bytes.Buffer
	command.Stdout = &out
	command.Stderr = &out
	err := command.Run()
	if err == nil {
		return out.Bytes(), 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), exit.ExitCode()
	}
	t.Fatalf("docker %v: %v", args, err)
	return out.Bytes(), -1
}

func tail(data []byte, n int) string {
	text := string(data)
	if len(text) > n {
		return text[len(text)-n:]
	}
	return text
}

// buildImage runs docker build -f generated/Dockerfile -t tag . from the
// pipeline directory, with extra args (for example --no-cache) before -f.
func buildImage(t *testing.T, dir, tag string, extra ...string) ([]byte, int) {
	t.Helper()
	args := append([]string{"build"}, extra...)
	args = append(args, "-f", "generated/Dockerfile", "-t", tag, ".")
	return runDocker(t, dir, 10*time.Minute, args...)
}

func uniqueTag(t *testing.T, language, what string) string {
	t.Helper()
	tag := fmt.Sprintf("kpv-image-test-%s-%s-%s", language, what, strconv.FormatInt(time.Now().UnixNano(), 36))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = exec.CommandContext(ctx, "docker", "rmi", "-f", tag).Run()
	})
	return tag
}

type logLine struct {
	Event    string `json:"event"`
	Failure  string `json:"failure"`
	Variable string `json:"variable"`
	BlockID  string `json:"blockId"`
}

// runNoEnv runs the image with no environment and returns its log lines and
// exit code.
func runNoEnv(t *testing.T, tag string) ([]logLine, int) {
	t.Helper()
	out, code := runDocker(t, "", time.Minute, "run", "--rm", tag)
	var lines []logLine
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var parsed logLine
		if err := json.Unmarshal([]byte(line), &parsed); err == nil {
			lines = append(lines, parsed)
		}
	}
	return lines, code
}

func findLine(lines []logLine, event string) *logLine {
	for i := range lines {
		if lines[i].Event == event {
			return &lines[i]
		}
	}
	return nil
}

// exportList streams docker export of a created container and lists every
// regular file as path, mode, owner and SHA-256, excluding the paths named
// in CLAUDE.md: Python's __pycache__ bytecode, whose headers embed the
// source timestamps of the build that wrote them.
func exportList(t *testing.T, tag string) []string {
	t.Helper()
	created, code := runDocker(t, "", time.Minute, "create", tag)
	if code != 0 {
		t.Fatalf("docker create %s: %s", tag, tail(created, 2000))
	}
	container := strings.TrimSpace(string(created))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = exec.CommandContext(ctx, "docker", "rm", container).Run()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "docker", "export", container)
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	var list []string
	reader := tar.NewReader(stdout)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("reading the export of %s: %v", tag, err)
		}
		if !header.FileInfo().Mode().IsRegular() {
			continue
		}
		name := strings.TrimPrefix(header.Name, "./")
		if excludedFromRepro(name) {
			continue
		}
		hash := sha256.New()
		if _, err := io.Copy(hash, reader); err != nil {
			t.Fatal(err)
		}
		list = append(list, fmt.Sprintf("%s %o %d:%d %s", name, header.FileInfo().Mode().Perm(), header.Uid, header.Gid, hex.EncodeToString(hash.Sum(nil))))
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("docker export %s: %v", tag, err)
	}
	sort.Strings(list)
	return list
}

func excludedFromRepro(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "__pycache__" {
			return true
		}
	}
	return strings.HasSuffix(path, ".pyc")
}

func imageExists(tag string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return exec.CommandContext(ctx, "docker", "image", "inspect", tag).Run() == nil
}

// generateInto generates the runtime and image files for document with
// files into a fresh scratch pipeline.
func generateInto(t *testing.T, language, document string, files map[string]string) *project {
	t.Helper()
	p := newProject(t, []byte(document), files)
	p.runOK(t, parse(t, []byte(document)), runtimeGenerator(language), New())
	return p
}

func withoutKeys(files map[string]string, drop ...string) map[string]string {
	out := map[string]string{}
	for name, content := range files {
		skip := false
		for _, dropped := range drop {
			if name == dropped {
				skip = true
			}
		}
		if !skip {
			out[name] = content
		}
	}
	return out
}

func TestDockerImagesBuildRunAndStayClean(t *testing.T) {
	dockerPath(t)
	for _, language := range []string{"python", "typescript", "go"} {
		t.Run(language, func(t *testing.T) {
			document := languageDocuments[language]
			files := languageUserFiles[language]
			p := generateInto(t, language, document, files)
			// The credential file sits at the pipeline root before the
			// builds; the ignore file beside the Dockerfile must keep it
			// out of every layer.
			if err := os.WriteFile(filepath.Join(p.pipe, ".env"), []byte("PASSWORD="+canaryPassword+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			tagA := uniqueTag(t, language, "a")
			tagB := uniqueTag(t, language, "b")
			if out, code := buildImage(t, p.pipe, tagA, "--no-cache"); code != 0 {
				t.Fatalf("first --no-cache build: exit %d\n%s", code, tail(out, 4000))
			}
			if out, code := buildImage(t, p.pipe, tagB, "--no-cache"); code != 0 {
				t.Fatalf("second --no-cache build: exit %d\n%s", code, tail(out, 4000))
			}

			// Reproducible contents, the named bytecode exclusion aside.
			listA, listB := exportList(t, tagA), exportList(t, tagB)
			if strings.Join(listA, "\n") != strings.Join(listB, "\n") {
				setA := map[string]bool{}
				for _, line := range listA {
					setA[line] = true
				}
				var diffs []string
				for _, line := range listB {
					if !setA[line] {
						diffs = append(diffs, "only in second: "+line)
					}
				}
				setB := map[string]bool{}
				for _, line := range listB {
					setB[line] = true
				}
				for _, line := range listA {
					if !setB[line] {
						diffs = append(diffs, "only in first: "+line)
					}
				}
				sort.Strings(diffs)
				if len(diffs) > 20 {
					diffs = diffs[:20]
				}
				t.Fatalf("two --no-cache builds export different filesystems (%d vs %d files):\n%s", len(listA), len(listB), strings.Join(diffs, "\n"))
			}

			// The fixed numeric user, not root.
			idOut, code := runDocker(t, "", time.Minute, "run", "--rm", "--entrypoint", "id", tagA)
			if code != 0 || !strings.Contains(string(idOut), "uid=10001") {
				t.Fatalf("id in the image: exit %d out %q, want uid=10001", code, tail(idOut, 1000))
			}

			// Started with no variable: past loading custom code, then the
			// configuration error naming the first missing variable.
			lines, code := runNoEnv(t, tagA)
			problem := findLine(lines, "configurationError")
			if code != 78 || problem == nil || problem.Variable != "KPV_SOURCE_BOOTSTRAP_SERVERS" {
				t.Fatalf("a no-variable start: exit %d lines %+v, want 78 naming KPV_SOURCE_BOOTSTRAP_SERVERS", code, lines)
			}

			// Recorded size, +20% bound.
			sizeOut, code := runDocker(t, "", time.Minute, "image", "inspect", "--format", "{{.Size}}", tagA)
			if code != 0 {
				t.Fatalf("image inspect: %s", tail(sizeOut, 1000))
			}
			size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
			if err != nil {
				t.Fatalf("image size %q: %v", sizeOut, err)
			}
			if limit := recordedSizes[language] * 120 / 100; size > limit {
				t.Errorf("image size %d is more than 20%% past the recorded %d (limit %d); update CLAUDE.md and recordedSizes together if the growth is intended", size, recordedSizes[language], limit)
			} else {
				t.Logf("image size %d (recorded %d)", size, recordedSizes[language])
			}

			// The credential is in neither the saved image tar nor its
			// history.
			history, _ := runDocker(t, "", time.Minute, "history", "--no-trunc", tagA)
			if bytes.Contains(history, []byte(canaryPassword)) {
				t.Error("docker history --no-trunc contains the .env canary password")
			}
			saved, code := runDocker(t, "", 5*time.Minute, "save", tagA)
			if code != 0 {
				t.Fatalf("docker save: %s", tail(saved, 1000))
			}
			if bytes.Contains(saved, []byte(canaryPassword)) {
				t.Error("docker save output contains the .env canary password")
			}

			// The same fixture with its custom-code file missing from src/.
			srcName := map[string]string{"python": "src/steps.py", "typescript": "src/steps.ts", "go": "src/steps.go"}[language]
			missing := generateInto(t, language, document, withoutKeys(files, srcName))
			missingTag := uniqueTag(t, language, "missing")
			out, code := buildImage(t, missing.pipe, missingTag)
			if language == "go" {
				// Go compiles custom code in: the missing file is a
				// build-time failure naming the missing package, the
				// compile-time equivalent of the runtime's exit 78.
				if code == 0 {
					t.Errorf("go build with the custom-code file missing succeeded, want a compile-time failure")
				}
				if !strings.Contains(string(out), "kpv.local/user/src") {
					t.Errorf("go build output does not name the missing package:\n%s", tail(out, 2000))
				}
				if imageExists(missingTag) {
					t.Errorf("go build with the custom-code file missing tagged %s", missingTag)
				}
			} else {
				if code != 0 {
					t.Fatalf("build with the custom-code file missing: exit %d\n%s", code, tail(out, 4000))
				}
				lines, code := runNoEnv(t, missingTag)
				problem := findLine(lines, "configurationError")
				if code != 78 || problem == nil || problem.Failure != "customCodeMissing" || problem.BlockID != "enrich" {
					t.Fatalf("a missing-custom-code start: exit %d lines %+v, want 78 customCodeMissing naming enrich", code, lines)
				}
			}

			// A declared dependency that cannot be installed fails the
			// build naming it, with no tagged image.
			switch language {
			case "python":
				bad := map[string]string{
					"src/steps.py":     files["src/steps.py"],
					"requirements.txt": "kpv-nonexistent-dep==9.9.9\n",
				}
				badProject := generateInto(t, language, document, bad)
				badTag := uniqueTag(t, language, "baddep")
				out, code := buildImage(t, badProject.pipe, badTag)
				if code == 0 || !strings.Contains(string(out), "kpv-nonexistent-dep") {
					t.Errorf("build with a nonexistent pinned user dependency: exit %d, want non-zero naming it:\n%s", code, tail(out, 3000))
				}
				if imageExists(badTag) {
					t.Errorf("the bad-dependency build tagged %s", badTag)
				}
			case "go":
				bad := map[string]string{
					"src/steps.go": files["src/steps.go"],
					"src/bad.go":   "package src\n\nimport _ \"example.com/undeclared/pkg\"\n",
					"go.mod":       files["go.mod"],
				}
				badProject := generateInto(t, language, document, bad)
				badTag := uniqueTag(t, language, "baddep")
				out, code := buildImage(t, badProject.pipe, badTag)
				if code == 0 || !strings.Contains(string(out), "example.com/undeclared/pkg") {
					t.Errorf("build with an undeclared Go import: exit %d, want non-zero naming it:\n%s", code, tail(out, 3000))
				}
				if imageExists(badTag) {
					t.Errorf("the bad-dependency build tagged %s", badTag)
				}
			}

			// No user-owned dependency manifest builds: Python and
			// TypeScript with only their custom-code file (the TypeScript
			// fixture's package.json is the module marker of #89, with no
			// lockfile and no user dependencies), Go with a plain pipeline
			// and no user module — Go custom code itself requires the
			// user's kpv.local/user module (#89's table, joined by
			// go.work), so the no-manifest Go build has no custom code.
			switch language {
			case "python":
				plain := generateInto(t, language, document, map[string]string{"src/steps.py": files["src/steps.py"]})
				tag := uniqueTag(t, language, "nomanifest")
				if out, code := buildImage(t, plain.pipe, tag); code != 0 {
					t.Fatalf("a no-user-manifest build: exit %d\n%s", code, tail(out, 4000))
				}
				if lines, code := runNoEnv(t, tag); code != 78 || findLine(lines, "configurationError") == nil {
					t.Fatalf("a no-user-manifest start: exit %d lines %+v, want 78", code, lines)
				}
			case "typescript":
				plain := generateInto(t, language, document, map[string]string{
					"src/steps.ts": files["src/steps.ts"],
					"package.json": files["package.json"],
				})
				tag := uniqueTag(t, language, "nomanifest")
				if out, code := buildImage(t, plain.pipe, tag); code != 0 {
					t.Fatalf("a no-user-lockfile build: exit %d\n%s", code, tail(out, 4000))
				}
				if lines, code := runNoEnv(t, tag); code != 78 || findLine(lines, "configurationError") == nil {
					t.Fatalf("a no-user-lockfile start: exit %d lines %+v, want 78", code, lines)
				}
			case "go":
				plainDocument := `{"id": "orders", "language": "go", "source": {"id": "in", "type": "kafkaSource", "topic": "orders"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}]}`
				plain := generateInto(t, language, plainDocument, map[string]string{})
				tag := uniqueTag(t, language, "nomanifest")
				if out, code := buildImage(t, plain.pipe, tag); code != 0 {
					t.Fatalf("a no-user-manifest build: exit %d\n%s", code, tail(out, 4000))
				}
				if lines, code := runNoEnv(t, tag); code != 78 || findLine(lines, "configurationError") == nil {
					t.Fatalf("a no-user-manifest start: exit %d lines %+v, want 78", code, lines)
				}
			}
		})
	}
}
