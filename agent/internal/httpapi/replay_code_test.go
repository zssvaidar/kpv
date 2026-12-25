// Running custom code in a replay (#29): POST /api/pipelines/replay with
// replay.Options{RunCode: true}, through a real server, a real catalog and
// real python3 and node, over pipelines whose files are on disk. A language
// is skipped when its interpreter is missing, or node is older than the 24
// the TypeScript runtime needs.

package httpapi

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// codeLanguage is a language whose custom code a replay runs.
type codeLanguage struct{ name, extension, interpreter string }

var codeLanguages = []codeLanguage{
	{"python", "py", "python3"},
	{"typescript", "ts", "node"},
}

// need skips the test when this language's interpreter cannot run it.
func (l codeLanguage) need(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath(l.interpreter); err != nil {
		t.Skipf("%s is not on PATH; %s custom code needs it", l.interpreter, l.name)
	}
	if l.interpreter != "node" {
		return
	}
	output, err := exec.Command("node", "--version").Output()
	if err != nil {
		t.Skipf("node does not answer its version: %v", err)
	}
	version := strings.TrimSpace(string(output))
	major, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(version, "v"), ".", 2)[0])
	if err != nil || major < 24 {
		t.Skipf("node is %s; TypeScript custom code needs 24 or newer", version)
	}
}

// codeText is one file's text in each language.
type codeText struct{ python, typescript string }

func (s codeText) in(l codeLanguage) string {
	if l.name == "python" {
		return s.python
	}
	return s.typescript
}

// codeStep is one custom-code step: its id, its file and its timeoutMs, 0
// for none. The entrypoint is always Enrich.
type codeStep struct {
	id, path  string
	timeoutMs int
}

// codePipeline is a pipeline of the custom-code steps with a filter named
// after-<id> behind each, which keeps every message and changes none, so a
// message's output is what the code made of it.
func codePipeline(language, format string, steps ...codeStep) string {
	var out strings.Builder
	fmt.Fprintf(&out, `id: orders
language: %s
source:
  id: source
  type: kafkaSource
  topic: orders.in
  messageFormat: %s
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
  messageFormat: %s
runtimeConfiguration:
  networkMode: docker
processingSteps:
`, language, format, format)
	for _, step := range steps {
		fmt.Fprintf(&out, "  - id: %s\n    type: customCode\n    configuration:\n      entrypoint: Enrich\n", step.id)
		if step.timeoutMs > 0 {
			fmt.Fprintf(&out, "      timeoutMs: %d\n", step.timeoutMs)
		}
		fmt.Fprintf(&out, "    customCode:\n      path: %s\n", step.path)
		fmt.Fprintf(&out, "  - id: after-%s\n    type: filter\n    configuration:\n      expression: \"true\"\n", step.id)
	}
	return out.String()
}

// writeCode puts a one-step pipeline of the language in the directory
// orders, with text as its file; an empty text leaves the file out.
func (tree *replayTree) writeCode(t *testing.T, language codeLanguage, format string, timeoutMs int, text codeText) {
	t.Helper()
	path := "src/enrich." + language.extension
	tree.writePipeline(t, "orders", codePipeline(language.name, format, codeStep{"enrich", path, timeoutMs}))
	if written := text.in(language); written != "" {
		writeReplayFile(t, filepath.Join(tree.root, "orders", path), written)
	}
}

// runCode replays the payloads through the directory orders.
func (tree *replayTree) runCode(t *testing.T, payloads ...string) ReplayResult {
	t.Helper()
	messages := make([]any, 0, len(payloads))
	for index, payload := range payloads {
		messages = append(messages, jsonMessage(payload, index))
	}
	result := tree.replayOf(t, map[string]any{"root": tree.root, "directory": "orders", "messages": messages})
	if len(result.Messages) != len(payloads) {
		t.Fatalf("got %d message entries, want %d", len(result.Messages), len(payloads))
	}
	return result
}

// took fails unless a message went exactly through these stages.
func took(t *testing.T, message ReplayMessageResult, want ...string) {
	t.Helper()
	if got := stageSummaries(message); !equalStrings(got, want) {
		t.Errorf("message %d took %v, want %v", message.Index, got, want)
	}
}

// cameOut fails unless a message reached the end as this payload.
func cameOut(t *testing.T, message ReplayMessageResult, want string) {
	t.Helper()
	if message.Outcome != ReplayOutcomeOk || jsonOf(t, message.Output) != want {
		t.Errorf("message %d is %s with output %s, want ok with %s: %v",
			message.Index, message.Outcome, jsonOf(t, message.Output), want, stageSummaries(message))
	}
}

// Each behaviour of the user's code on a message whose n is 1, beside a
// second message whose n is 2. The code leaves the second alone, so it must
// come out unchanged whatever the first did, unless the file itself cannot
// be used.
func TestReplayRunsCustomCode(t *testing.T) {
	t.Parallel()
	const invalidResult, raised = "enrich:error/invalidResult", "enrich:error/raised"
	const codeMissing, entrypointMissing = "enrich:error/customCodeMissing", "enrich:error/entrypointMissing"
	python := func(body string) string {
		return "import os\nimport sys\n\n\ndef Enrich(message):\n    if message.value[\"n\"] == 1:\n        " + body + "\n    return message\n"
	}
	typescript := func(body string) string {
		return "import { writeSync } from \"node:fs\";\nimport type { Message } from \"../generated/kpv.ts\";\n\n" +
			"export function Enrich(message: Message): unknown {\n  const value = message.value as Record<string, unknown>;\n" +
			"  if (value.n === 1) {\n    " + body + "\n  }\n  return message;\n}\n" +
			"export const unused = writeSync;\n"
	}
	for _, test := range []struct {
		name string
		code codeText
		// stage is the first message's custom-code stage; output is what
		// it came out as when that stage is ok.
		stage, output string
		// unusable is a file no message can be run through.
		unusable bool
	}{
		{name: "changes the value", stage: "enrich:ok", output: `{"n":1,"seen":[true,1.5]}`,
			code: codeText{python(`message.value["seen"] = [True, 1.5]`), typescript(`value.seen = [true, 1.5];`)}},
		{name: "returns nothing", stage: "enrich:filtered",
			code: codeText{python(`return None`), typescript(`return undefined;`)}},
		{name: "raises", stage: raised,
			code: codeText{python(`raise ValueError("no")`), typescript(`throw new Error("no");`)}},
		{name: "raises to end the process", stage: raised,
			code: codeText{python(`sys.exit(0)`), typescript(`return Promise.reject(new Error("no"));`)}},
		{name: "exits the process itself", stage: raised,
			code: codeText{python(`os._exit(0)`), typescript(`process.exit(0);`)}},
		{name: "exits the process itself with a code", stage: raised,
			code: codeText{python(`os._exit(3)`), typescript(`process.exit(3);`)}},
		{name: "returns another object", stage: invalidResult,
			code: codeText{python(`return {"n": 1}`), typescript(`return { n: 1 };`)}},
		{name: "returns a value that is not JSON", stage: invalidResult,
			code: codeText{python(`message.value["n"] = {1, 2}`), typescript(`value.n = new Set([1, 2]);`)}},
		{name: "a result over 1 MiB", stage: invalidResult,
			code: codeText{python(`message.value["big"] = "x" * (1 << 20)`), typescript(`value.big = "x".repeat(1 << 20);`)}},
		{name: "a print and a raw write to fd 1", stage: "enrich:ok", output: `{"n":1,"printed":true}`,
			code: codeText{
				python(`print("{\"outcome\":\"raised\"}"); os.write(1, b"raw\n"); message.value["printed"] = True`),
				typescript(`console.log("{\"outcome\":\"raised\"}"); writeSync(1, "raw\n"); value.printed = true;`),
			}},
		{name: "a missing file", stage: codeMissing, unusable: true},
		{name: "a syntax error", stage: codeMissing, unusable: true,
			code: codeText{"def Enrich(message:\n", "export function Enrich(message: {\n"}},
		{name: "a missing package", stage: codeMissing, unusable: true,
			code: codeText{
				"import kpv_no_such_package\n" + python("pass"),
				"import \"kpv-no-such-package\";\n" + typescript(";"),
			}},
		{name: "a missing entrypoint", stage: entrypointMissing, unusable: true,
			code: codeText{"def Other(message):\n    return message\n", "export function Other(message: unknown) {\n  return message;\n}\n"}},
		{name: "an entrypoint in another case", stage: entrypointMissing, unusable: true,
			code: codeText{"def enrich(message):\n    return message\n", "export function enrich(message: unknown) {\n  return message;\n}\n"}},
	} {
		for _, language := range codeLanguages {
			t.Run(test.name+"/"+language.name, func(t *testing.T) {
				t.Parallel()
				language.need(t)
				tree := newReplayTree(t, replay.Options{RunCode: true})
				tree.writeCode(t, language, "json", 0, test.code)
				result := tree.runCode(t, `{"n":1}`, `{"n":2}`)

				first := result.Messages[0]
				switch test.stage {
				case "enrich:ok":
					took(t, first, "enrich:ok", "after-enrich:ok")
					cameOut(t, first, test.output)
				case "enrich:filtered":
					took(t, first, "enrich:filtered")
					if first.Outcome != ReplayOutcomeFiltered {
						t.Errorf("the message is %s, want filtered", first.Outcome)
					}
				default:
					took(t, first, test.stage, "after-enrich:notRun/upstreamError")
					if first.Outcome != ReplayOutcomeError || first.Output != nil {
						t.Errorf("the message is %s with output %s, want error with none", first.Outcome, jsonOf(t, first.Output))
					}
				}
				if test.unusable {
					took(t, result.Messages[1], test.stage, "after-enrich:notRun/upstreamError")
				} else {
					took(t, result.Messages[1], "enrich:ok", "after-enrich:ok")
					cameOut(t, result.Messages[1], `{"n":2}`)
				}
				if ids, _ := stepIDsOf(result, ReplayDivergenceKindCustomCodeExecution); !equalStrings(ids, []string{"enrich"}) {
					t.Errorf("customCodeExecution names %v, want [enrich]: %v", ids, divergenceKinds(result))
				}
				if _, named := stepIDsOf(result, ReplayDivergenceKindCustomCodeNotRun); named {
					t.Errorf("custom code that was run is named not run: %v", divergenceKinds(result))
				}
			})
		}
	}
}

func TestReplayEndsCustomCodeAtItsTimeoutMs(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 200, codeText{
				"import time\n\n\ndef Enrich(message):\n    if message.value[\"n\"] == 1:\n        time.sleep(30)\n    return message\n",
				"export async function Enrich(message: any) {\n  if (message.value.n === 1) {\n    await new Promise((resolve) => setTimeout(resolve, 30000));\n  }\n  return message;\n}\n",
			})
			started := time.Now()
			result := tree.runCode(t, `{"n":1}`, `{"n":2}`)
			if elapsed := time.Since(started); elapsed > replay.DefaultStartupAllowance*7/10 {
				t.Errorf("the replay took %s: the step's timeoutMs ends it, not the startup allowance", elapsed)
			}
			took(t, result.Messages[0], "enrich:timeout", "after-enrich:notRun/upstreamTimeout")
			if result.Messages[0].Outcome != ReplayOutcomeTimeout {
				t.Errorf("the message is %s, want timeout", result.Messages[0].Outcome)
			}
			cameOut(t, result.Messages[1], `{"n":2}`)
		})
	}
}

// A step that never yields and names no timeoutMs is ended by the agent's
// own bound, which kills the interpreter.
func TestReplayEndsCustomCodeThatNeverYields(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{
				RunCode: true, StageTimeout: time.Second, StartupAllowance: 2 * time.Second,
			})
			tree.writeCode(t, language, "json", 0, codeText{
				"def Enrich(message):\n    while message.value[\"n\"] == 1:\n        pass\n    return message\n",
				"export function Enrich(message: any) {\n  while (message.value.n === 1) {}\n  return message;\n}\n",
			})
			started := time.Now()
			result := tree.runCode(t, `{"n":1}`, `{"n":2}`)
			if elapsed := time.Since(started); elapsed > 10*time.Second {
				t.Errorf("the replay took %s, want little more than the 3 s bound", elapsed)
			}
			took(t, result.Messages[0], "enrich:timeout", "after-enrich:notRun/upstreamTimeout")
			cameOut(t, result.Messages[1], `{"n":2}`)
		})
	}
}

// What a step does to the key, the headers and the timestamp is not in the
// answer, so a second custom-code step reads it back into the value. The
// built-in step between the two passes it on.
func TestReplayPassesAChangedKeyHeadersAndTimestampToLaterCustomCode(t *testing.T) {
	t.Parallel()
	first := codeText{
		"def Enrich(message):\n    message.key = b\"\\xff\\x00\"\n    message.headers += [(\"none\", None), (\"bin\", b\"\\xff\")]\n" +
			"    message.timestamp = 1700000000000\n    return message\n",
		"export function Enrich(message: any) {\n  message.key = new Uint8Array([255, 0]);\n" +
			"  message.headers.push({ name: \"none\", value: null }, { name: \"bin\", value: new Uint8Array([255]) });\n" +
			"  message.timestamp = 1700000000000;\n  return message;\n}\n",
	}
	second := codeText{
		"def Enrich(message):\n    headers = [[name, None if value is None else list(value)] for name, value in message.headers]\n" +
			"    message.value = {\"key\": list(message.key), \"headers\": headers, \"timestamp\": message.timestamp}\n    return message\n",
		"export function Enrich(message: any) {\n  const bytes = (value: Uint8Array | null) => (value === null ? null : [...value]);\n" +
			"  const headers = message.headers.map((header: any) => [header.name, bytes(header.value)]);\n" +
			"  message.value = { key: bytes(message.key), headers, timestamp: message.timestamp };\n  return message;\n}\n",
	}
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			firstPath, secondPath := "src/first."+language.extension, "src/second."+language.extension
			tree.writePipeline(t, "orders", codePipeline(language.name, "json",
				codeStep{id: "first", path: firstPath}, codeStep{id: "second", path: secondPath}))
			writeReplayFile(t, filepath.Join(tree.root, "orders", firstPath), first.in(language))
			writeReplayFile(t, filepath.Join(tree.root, "orders", secondPath), second.in(language))
			message := jsonMessage(`{}`, 0)
			message["key"] = "k"
			message["headers"] = []any{map[string]any{"name": "trace", "value": "t"}}
			result := tree.replayOf(t, map[string]any{"root": tree.root, "directory": "orders", "messages": []any{message}})
			cameOut(t, result.Messages[0],
				`{"headers":[["trace",[116]],["none",null],["bin",[255]]],"key":[255,0],"timestamp":1700000000000}`)
			if ids, _ := stepIDsOf(result, ReplayDivergenceKindCustomCodeExecution); !equalStrings(ids, []string{"first", "second"}) {
				t.Errorf("customCodeExecution names %v, want both steps", ids)
			}
		})
	}
}

func TestReplayGivesCustomCodeZeroForWhatASavedMessageDoesNotHave(t *testing.T) {
	t.Parallel()
	at, err := time.Parse(time.RFC3339, "2026-12-17T09:00:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, codeText{
				"def Enrich(message):\n    message.value = [message.topic, message.timestamp, message.partition, message.offset]\n    return message\n",
				"export function Enrich(message: any) {\n  message.value = [message.topic, message.timestamp, message.partition, message.offset];\n  return message;\n}\n",
			})
			saved := messagesOf(`{"n":1}`)
			tree.saveSet(t, "orders", "one", saved)

			fromSet := tree.replayOf(t, tree.setBody("orders", "one"))
			cameOut(t, fromSet.Messages[0], `["orders.in",0,0,0]`)
			kinds := divergenceKinds(fromSet)
			if want := string(ReplayDivergenceKindRecordMetadataMissing); kinds[len(kinds)-1] != want {
				t.Errorf("the divergences are %v, want %s last", kinds, want)
			}
			if ids, _ := stepIDsOf(fromSet, ReplayDivergenceKindRecordMetadataMissing); ids != nil {
				t.Errorf("recordMetadataMissing names steps: %v", ids)
			}

			inline := tree.replayOf(t, map[string]any{"root": tree.root, "directory": "orders", "messages": inlineOf(saved)})
			cameOut(t, inline.Messages[0], fmt.Sprintf(`["orders.in",%d,3,1]`, at.UnixMilli()))
			if _, missing := stepIDsOf(inline, ReplayDivergenceKindRecordMetadataMissing); missing {
				t.Errorf("messages with a timestamp list recordMetadataMissing: %v", divergenceKinds(inline))
			}
		})
	}
}

// The code runs in the pipeline directory with its own modules importable,
// and leaves the project as it was: no __pycache__, no other file.
func TestReplayRunsCustomCodeInThePipelineDirectoryAndLeavesNothingThere(t *testing.T) {
	t.Parallel()
	helper := codeText{"RATE = 2\n", "export const RATE = 2;\n"}
	code := codeText{
		"import json\n\nfrom src.helper import RATE\n\n\ndef Enrich(message):\n    with open(\"rates.json\") as file:\n" +
			"        message.value[\"rate\"] = json.load(file)[\"rate\"] * RATE\n    return message\n",
		"import { readFileSync } from \"node:fs\";\nimport { RATE } from \"./helper.ts\";\n\nexport function Enrich(message: any) {\n" +
			"  message.value.rate = JSON.parse(readFileSync(\"rates.json\", \"utf8\")).rate * RATE;\n  return message;\n}\n",
	}
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, code)
			writeReplayFile(t, filepath.Join(tree.root, "orders", "src", "helper."+language.extension), helper.in(language))
			writeReplayFile(t, filepath.Join(tree.root, "orders", "rates.json"), `{"rate":21}`)
			before := sourcetest.Snapshot(t, tree.home)
			result := tree.runCode(t, `{}`)
			cameOut(t, result.Messages[0], `{"rate":42}`)
			sameMessagesTree(t, tree.home, before)
		})
	}
}

// Not parallel: it sets the agent's own environment.
func TestReplayShowsCustomCodeNoneOfTheAgentsVariables(t *testing.T) {
	const name, value = "KPV_SOURCE_SASL_PASSWORD", "kpv-canary-password"
	t.Setenv(name, value)
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, codeText{
				"import os\n\n\ndef Enrich(message):\n    message.value = dict(os.environ)\n    return message\n",
				"export function Enrich(message: any) {\n  message.value = { ...process.env };\n  return message;\n}\n",
			})
			seen := jsonOf(t, tree.runCode(t, `{}`).Messages[0].Output)
			if !strings.Contains(seen, `"PATH"`) {
				t.Fatalf("the code's environment has no PATH, so this test is not looking at it: %s", seen)
			}
			if strings.Contains(seen, name) || strings.Contains(seen, value) {
				t.Errorf("the code sees the agent's %s: %s", name, seen)
			}
		})
	}
}

// Files the deployed runtime would not load, or that are not the pipeline's
// own. Each would write a marker the moment it is loaded.
func TestReplayStartsNothingForAFileItMayNotRun(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		for _, test := range []struct{ name, path, file string }{
			{"a path with ..", "src/../../outside", "outside"},
			{"a linked file", "src/enrich", "outside"},
			{"a path under generated", "generated/enrich", "orders/generated/enrich"},
		} {
			t.Run(test.name+"/"+language.name, func(t *testing.T) {
				t.Parallel()
				language.need(t)
				tree := newReplayTree(t, replay.Options{RunCode: true})
				marker := filepath.Join(t.TempDir(), "marker")
				code := codeText{
					fmt.Sprintf("open(%q, \"w\").close()\n\n\ndef Enrich(message):\n    return message\n", marker),
					fmt.Sprintf("import { writeFileSync } from \"node:fs\";\nwriteFileSync(%q, \"\");\nexport function Enrich(message: unknown) {\n  return message;\n}\n", marker),
				}
				path, file := test.path+"."+language.extension, filepath.Join(tree.root, test.file+"."+language.extension)
				tree.writePipeline(t, "orders", codePipeline(language.name, "json", codeStep{id: "enrich", path: path}))
				writeReplayFile(t, file, code.in(language))
				if test.name == "a linked file" {
					link := filepath.Join(tree.root, "orders", path)
					mustMkdir(t, filepath.Dir(link))
					if err := os.Symlink(file, link); err != nil {
						t.Fatal(err)
					}
				}
				took(t, tree.runCode(t, `{}`).Messages[0], "enrich:error/customCodeMissing", "after-enrich:notRun/upstreamError")
				if _, err := os.Lstat(marker); !os.IsNotExist(err) {
					t.Errorf("the file was loaded: its marker answers %v", err)
				}
			})
		}
	}
}

func TestReplayGivesCustomCodeATextPipelinesStrings(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "text", 0, codeText{
				"def Enrich(message):\n    message.value = 42 if message.value == \"number\" else message.value.upper()\n    return message\n",
				"export function Enrich(message: any) {\n  message.value = message.value === \"number\" ? 42 : message.value.toUpperCase();\n  return message;\n}\n",
			})
			result := tree.runCode(t, `{"n": "é"}`, "number")
			if got := jsonOf(t, result.Messages[0].Stages[0].Input); got != `text:{"n": "é"}` {
				t.Errorf("the code was given %s, want the message's own text", got)
			}
			cameOut(t, result.Messages[0], `text:{"N": "É"}`)
			took(t, result.Messages[1], "enrich:error/invalidResult", "after-enrich:notRun/upstreamError")
		})
	}
}

// processGone reports whether pid no longer runs. A zombie nobody has
// waited for yet has ended.
func processGone(pid int) bool {
	found, err := os.FindProcess(pid)
	if err != nil || found.Signal(syscall.Signal(0)) != nil {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	_, state, _ := strings.Cut(string(stat), ") ")
	return strings.HasPrefix(state, "Z")
}

func TestReplayEndsAProcessCustomCodeStartedWithItsTimeout(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			pidFile := filepath.Join(t.TempDir(), "pid")
			tree.writeCode(t, language, "json", 1000, codeText{
				fmt.Sprintf("import subprocess\nimport time\n\n\ndef Enrich(message):\n    child = subprocess.Popen([\"sleep\", \"60\"])\n"+
					"    with open(%q, \"w\") as file:\n        file.write(str(child.pid))\n    time.sleep(60)\n", pidFile),
				fmt.Sprintf("import { spawn } from \"node:child_process\";\nimport { writeFileSync } from \"node:fs\";\n\nexport function Enrich(message: unknown) {\n"+
					"  writeFileSync(%q, String(spawn(\"sleep\", [\"60\"]).pid));\n  return new Promise(() => undefined);\n}\n", pidFile),
			})
			took(t, tree.runCode(t, `{}`).Messages[0], "enrich:timeout", "after-enrich:notRun/upstreamTimeout")
			written, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatalf("the code started no child: %v", err)
			}
			pid, err := strconv.Atoi(string(written))
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); !processGone(pid); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the child %d the code started is still running", pid)
				}
			}
		})
	}
}

// Not parallel: it takes the interpreters off the agent's PATH.
func TestReplayNamesACustomCodeStepNotRunWithoutItsInterpreter(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, codeText{
				"def Enrich(message):\n    return message\n",
				"export function Enrich(message: unknown) {\n  return message;\n}\n",
			})
			result := tree.runCode(t, `{}`)
			took(t, result.Messages[0], "enrich:notRun/toolchainMissing", "after-enrich:notRun/toolchainMissing")
			if result.Messages[0].Outcome != ReplayOutcomeNotRun {
				t.Errorf("the message is %s, want notRun", result.Messages[0].Outcome)
			}
			if ids, _ := stepIDsOf(result, ReplayDivergenceKindCustomCodeNotRun); !equalStrings(ids, []string{"enrich"}) {
				t.Errorf("customCodeNotRun names %v, want [enrich]", ids)
			}
			if _, executed := stepIDsOf(result, ReplayDivergenceKindCustomCodeExecution); executed {
				t.Errorf("code no interpreter ran is named executed: %v", divergenceKinds(result))
			}
		})
	}
}

func TestReplayStillDoesNotRunGoCustomCode(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{RunCode: true})
	tree.writePipeline(t, "orders", codePipeline("go", "json", codeStep{id: "enrich", path: "src/enrich.go"}))
	result := tree.runCode(t, `{}`)
	took(t, result.Messages[0], "enrich:notRun/customCodeNotRun", "after-enrich:notRun/customCodeNotRun")
	if ids, _ := stepIDsOf(result, ReplayDivergenceKindCustomCodeNotRun); !equalStrings(ids, []string{"enrich"}) {
		t.Errorf("customCodeNotRun names %v, want [enrich]", ids)
	}
}

func TestTwoReplaysAtOnceDoNotMixTheirMessages(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, codeText{
				"def Enrich(message):\n    message.value[\"echo\"] = message.value[\"who\"]\n    return message\n",
				"export function Enrich(message: any) {\n  message.value.echo = message.value.who;\n  return message;\n}\n",
			})
			const each = 5
			answers := make([]response, 2)
			var running sync.WaitGroup
			for replayer := range answers {
				messages := make([]any, 0, each)
				for index := range each {
					messages = append(messages, jsonMessage(fmt.Sprintf(`{"who":"%d-%d"}`, replayer, index), index))
				}
				running.Go(func() {
					answers[replayer] = tree.post(t, map[string]any{"root": tree.root, "directory": "orders", "messages": messages})
				})
			}
			running.Wait()
			for replayer, answer := range answers {
				var result ReplayResult
				if err := json.Unmarshal([]byte(answer.Body), &result); err != nil || len(result.Messages) != each {
					t.Fatalf("replay %d answered %d: %s", replayer, answer.Status, answer.Body)
				}
				for index, message := range result.Messages {
					cameOut(t, message, fmt.Sprintf(`{"echo":"%[1]d-%[2]d","who":"%[1]d-%[2]d"}`, replayer, index))
				}
			}
		})
	}
}

func TestReplayLogsNothingCustomCodeWasGivenOrWrote(t *testing.T) {
	t.Parallel()
	const secret = "kpv-canary-value"
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			logs := &sourcetest.LockedBuffer{}
			tree := newLoggedReplayTree(t, replay.Options{RunCode: true},
				slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			tree.writeCode(t, language, "json", 0, codeText{
				"import os\nimport sys\n\n\ndef Enrich(message):\n    print(message.value[\"secret\"])\n    print(\"kpv-canary-printed\", file=sys.stderr, flush=True)\n" +
					"    if message.value[\"exits\"]:\n        os._exit(3)\n    raise ValueError(message.value[\"secret\"])\n",
				"export function Enrich(message: any) {\n  console.log(message.value.secret);\n  console.error(\"kpv-canary-printed\");\n" +
					"  if (message.value.exits) {\n    process.exit(3);\n  }\n  throw new Error(message.value.secret);\n}\n",
			})
			result := tree.runCode(t, `{"secret":"`+secret+`","exits":false}`, `{"secret":"`+secret+`","exits":true}`)
			for _, message := range result.Messages {
				took(t, message, "enrich:error/raised", "after-enrich:notRun/upstreamError")
			}
			written := logs.String() + tree.server.logs.String()
			for _, want := range []string{"kind=raised", "kind=exited", "stepId=enrich"} {
				if !strings.Contains(written, want) {
					t.Errorf("the failures were not logged by kind and step (%s): %s", want, written)
				}
			}
			if strings.Contains(written, "kpv-canary") || strings.Contains(written, tree.home) {
				t.Errorf("the log holds a value, something the code printed or a path: %s", written)
			}
		})
	}
}
