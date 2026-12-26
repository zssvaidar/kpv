// RunCompose (#32, #35): the template entry point's validation at its real
// surface, and the one substituted argument list it runs. The fake docker
// is a script this test puts on PATH in a scratch directory; it records
// its argv and working directory into the directory it was run from, so a
// refusal is proved by the absence of its record, and a run by the exact
// argv — never by a string the entry point built in memory.

package process

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDocker puts a script named docker on a scratch PATH and answers the
// directory RunCompose runs it in. The script appends one line per call
// to calls.txt in its working directory: argv joined by spaces, then a
// second line with pwd. It prints fake-out on stdout and fake-err on
// stderr, and exits with the number in exit.txt when that file is there.
func fakeDocker(t *testing.T) (dir string) {
	t.Helper()
	if _, err := os.Lstat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh for the fake docker")
	}
	bin := t.TempDir()
	// Builtins only (read, printf, echo, pwd): PATH is the fake's own
	// directory alone, as RunCompose's child sees it.
	script := "#!/bin/sh\n" +
		"{ printf '%s' \"$0\"; for a in \"$@\"; do printf ' <%s>' \"$a\"; done; printf '\\n'; pwd; } >> calls.txt\n" +
		"echo fake-out\n" +
		"echo fake-err >&2\n" +
		"if [ -f exit.txt ]; then read code < exit.txt; exit \"$code\"; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return t.TempDir()
}

func dockerCalls(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "calls.txt"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunComposeRefusesAnInvalidProjectBeforeAnythingStarts(t *testing.T) {
	dir := fakeDocker(t)
	for _, project := range []string{
		"../x",                                  // a path
		"-p",                                    // flag-shaped: the injection the slot exists to stop
		"-leading-dash",                         //
		"Uppercase",                             // the pattern is lowercase only
		"has space",                             //
		"has/slash",                             //
		"has\\backslash",                        //
		"_leading-underscore",                   // must start alphanumeric
		"",                                      //
		strings.Repeat("a", maxProjectLength+1), // over the cap
		"éclair",                                // non-ASCII
		"dot.name",                              //
	} {
		_, err := RunCompose(context.Background(), DockerComposeUp, project, dir)
		if KindOf(err) != KindInvalidArgument {
			t.Errorf("project %q: kind is %s (%v), want invalidArgument", project, KindOf(err), err)
		}
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("an invalid project started docker anyway: %s", calls)
	}
}

func TestRunComposeRefusesAnInvalidDirectoryBeforeAnythingStarts(t *testing.T) {
	dir := fakeDocker(t)
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"orders",                      // relative
		"./orders",                    //
		filepath.Join(dir, "missing"), // absolute but gone
		file,                          // a file, not a directory
		"",                            //
		dir + "\x00x",                 // NUL
	} {
		_, err := RunCompose(context.Background(), DockerComposeUp, "orders-abc123", bad)
		if KindOf(err) != KindInvalidArgument {
			t.Errorf("dir %q: kind is %s (%v), want invalidArgument", bad, KindOf(err), err)
		}
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("an invalid directory started docker anyway: %s", calls)
	}
}

func TestRunComposeRefusesAnyOtherTableEntry(t *testing.T) {
	dir := fakeDocker(t)
	for _, name := range []Name{DockerInfo, DockerComposeVersion, Python3Version, NodeVersion, PythonParser, NodeParser, DockerComposeLogs, "noSuchProgram"} {
		_, err := RunCompose(context.Background(), name, "orders-abc123", dir)
		if KindOf(err) != KindInvalidArgument {
			t.Errorf("name %q: kind is %s, want invalidArgument (only the compose entries may use RunCompose)", name, KindOf(err))
		}
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("a non-compose entry started docker: %s", calls)
	}
}

// N2: the compose entries run only through their compose entry points
// (RunCompose, RunComposeStreaming, RunComposeFollowing), never
// through Run — Run refuses a template entry before anything starts,
// rather than executing it with a literal {project} argument.
func TestRunRefusesTheComposeTemplateEntries(t *testing.T) {
	dir := fakeDocker(t)
	for _, name := range []Name{DockerComposeUp, DockerComposeDown, DockerComposePs, DockerComposeLogs} {
		program, found := Lookup(name)
		if !found {
			t.Fatalf("%s is not in the program table", name)
		}
		if _, err := Run(context.Background(), program, nil); KindOf(err) != KindInvalidProgram {
			t.Errorf("Run(%s): kind is %s (%v), want invalidProgram (compose entries run only through their compose entry points)", name, KindOf(err), err)
		}
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("Run started a compose entry anyway: %s", calls)
	}
}

func TestRunComposeSubstitutesTheOneSlotAndRunsInTheDirectory(t *testing.T) {
	dir := fakeDocker(t)
	out, err := RunCompose(context.Background(), DockerComposeUp, "orders-abc123", dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(out.Stdout) != "fake-out\n" || string(out.Stderr) != "fake-err\n" {
		t.Errorf("output is stdout %q stderr %q", out.Stdout, out.Stderr)
	}
	calls := dockerCalls(t, dir)
	// $0 is the script's own path (the resolved executable), not argv[0].
	firstLine := strings.SplitN(calls, "\n", 2)[0]
	if !strings.HasSuffix(firstLine, "/docker <compose> <-f> <generated/compose.yaml> <-p> <orders-abc123> <up> <-d> <--build>") {
		t.Fatalf("the up run was:\n%s\nwant argv: docker <compose> <-f> <generated/compose.yaml> <-p> <orders-abc123> <up> <-d> <--build> in %s", calls, dir)
	}
	if !strings.Contains(calls, dir+"\n") {
		t.Fatalf("the run's working directory was not %s:\n%s", dir, calls)
	}

	if _, err := RunCompose(context.Background(), DockerComposeDown, "orders-abc123", dir); err != nil {
		t.Fatal(err)
	}
	wantDown := "/docker <compose> <-f> <generated/compose.yaml> <-p> <orders-abc123> <down>\n" + dir + "\n"
	if calls := dockerCalls(t, dir); !strings.HasSuffix(calls, wantDown) {
		t.Fatalf("the down run was not appended as:\n%s\nall calls:\n%s", wantDown, calls)
	}

	if _, err := RunCompose(context.Background(), DockerComposePs, "orders-abc123", dir); err != nil {
		t.Fatal(err)
	}
	wantPs := "/docker <compose> <-f> <generated/compose.yaml> <-p> <orders-abc123> <ps> <-a> <--format> <json>\n" + dir + "\n"
	if calls := dockerCalls(t, dir); !strings.HasSuffix(calls, wantPs) {
		t.Fatalf("the ps run was not appended as:\n%s\nall calls:\n%s", wantPs, calls)
	}
}

func TestRunComposeAnswersCapturedOutputOnFailure(t *testing.T) {
	dir := fakeDocker(t)
	if err := os.WriteFile(filepath.Join(dir, "exit.txt"), []byte("3"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := RunCompose(context.Background(), DockerComposeUp, "orders-abc123", dir)
	if KindOf(err) != KindExited {
		t.Fatalf("kind is %s (%v), want exited", KindOf(err), err)
	}
	// Run discards this on failure; RunCompose answers it, which is what
	// deploy's report is built from.
	if string(out.Stdout) != "fake-out\n" || string(out.Stderr) != "fake-err\n" {
		t.Errorf("failure output is stdout %q stderr %q", out.Stdout, out.Stderr)
	}
}

func TestValidProjectMatchesTheComposePattern(t *testing.T) {
	for _, good := range []string{"a", "orders", "orders-1", "a_b-c9", strings.Repeat("a", maxProjectLength)} {
		if !validProject(good) {
			t.Errorf("%q refused", good)
		}
	}
	for _, bad := range []string{"", "-x", "_x", "X", "x ", "x.y", strings.Repeat("a", maxProjectLength+1)} {
		if validProject(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if args, ok := substitute([]string{"compose", "{project}", "up"}, "proj"); !ok || args[1] != "proj" {
		t.Errorf("substitute = %v, %v", args, ok)
	}
	for _, template := range [][]string{{"compose", "up"}, {"{project}", "{project}"}, {"x{project}"}} {
		if _, ok := substitute(template, "proj"); ok {
			t.Errorf("template %v substituted, want refusal (one whole-argument slot exactly)", template)
		}
	}
}

func TestRunComposeFollowingRunsTheLogsEntry(t *testing.T) {
	dir := fakeDocker(t)
	recorder := newLineRecorder()
	if _, err := RunComposeFollowing(context.Background(), "orders-abc123", dir, recorder.sink()); err != nil {
		t.Fatal(err)
	}
	calls := dockerCalls(t, dir)
	want := "/docker <compose> <-f> <generated/compose.yaml> <-p> <orders-abc123> <logs> <--follow> <--no-color> <--no-log-prefix> <--tail=0>\n" + dir + "\n"
	if !strings.HasSuffix(calls, want) {
		t.Fatalf("the logs run was:\n%s\nwant:\n%s", calls, want)
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"fake-out"}) {
		t.Errorf("stdout lines are %q, want the fake docker's one line", got)
	}
	if got := recorder.of(StreamStderr); !equalLines(got, []string{"fake-err"}) {
		t.Errorf("stderr lines are %q, want the fake docker's one line", got)
	}
}

func TestRunComposeFollowingRefusesBadInputBeforeAnythingStarts(t *testing.T) {
	dir := fakeDocker(t)
	recorder := newLineRecorder()
	for _, project := range []string{"../x", "-leading-dash", "Uppercase", strings.Repeat("a", maxProjectLength+1)} {
		if _, err := RunComposeFollowing(context.Background(), project, dir, recorder.sink()); KindOf(err) != KindInvalidArgument {
			t.Errorf("project %q: kind is %s, want invalidArgument", project, KindOf(err))
		}
	}
	for _, bad := range []string{"relative", dir + "\x00x"} {
		if _, err := RunComposeFollowing(context.Background(), "orders-abc123", bad, recorder.sink()); KindOf(err) != KindInvalidArgument {
			t.Errorf("dir %q: kind is %s, want invalidArgument", bad, KindOf(err))
		}
	}
	if _, err := RunComposeFollowing(context.Background(), "orders-abc123", dir, nil); KindOf(err) != KindInvalidArgument {
		t.Errorf("nil sink: kind is %s, want invalidArgument", KindOf(err))
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("a refused logs run started docker anyway: %s", calls)
	}
}

func TestRunComposeStreamingRefusesTheLogsEntry(t *testing.T) {
	dir := fakeDocker(t)
	recorder := newLineRecorder()
	if _, err := RunComposeStreaming(context.Background(), DockerComposeLogs, "orders-abc123", dir, recorder.sink()); KindOf(err) != KindInvalidArgument {
		t.Errorf("logs entry through RunComposeStreaming: kind is %s, want invalidArgument", KindOf(err))
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("RunComposeStreaming ran the logs entry: %s", calls)
	}
}

func TestRunComposeStreamingRefusesThePsEntry(t *testing.T) {
	dir := fakeDocker(t)
	recorder := newLineRecorder()
	if _, err := RunComposeStreaming(context.Background(), DockerComposePs, "orders-abc123", dir, recorder.sink()); KindOf(err) != KindInvalidArgument {
		t.Errorf("ps entry through RunComposeStreaming: kind is %s, want invalidArgument", KindOf(err))
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("RunComposeStreaming ran the ps entry: %s", calls)
	}
}

// RemoveProjectNetwork (#45) runs in "/", as Run does, so it is recorded
// through the probe tests' fake, which writes to an absolute path.
func TestRemoveProjectNetworkRunsTheExactArgumentList(t *testing.T) {
	fake := fakeProbeDocker(t)
	if err := RemoveProjectNetwork(context.Background(), "orders-abc123"); err != nil {
		t.Fatal(err)
	}
	calls := regexp.MustCompile(`(?m)^\S*docker `).ReplaceAllString(fake.recorded(t, fake.calls), "docker ")
	if want := "docker <network> <rm> <-f> <orders-abc123-net>\n"; calls != want {
		t.Fatalf("the network removal was\n%s\nwant\n%s", calls, want)
	}
	program, _ := Lookup(DockerRemoveNetwork)
	if program.limits.Timeout != 30*time.Second || program.limits.MaxStdout != 4<<10 || !slices.Equal(program.env, dockerEnv) {
		t.Fatalf("the entry's limits are %+v and its environment %v", program.limits, program.env)
	}
}

func TestRemoveProjectNetworkAnswersDockersFailure(t *testing.T) {
	fake := fakeProbeDocker(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(fake.calls), "exit.txt"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RemoveProjectNetwork(context.Background(), "orders-abc123")
	if KindOf(err) != KindExited {
		t.Fatalf("kind is %s (%v), want exited", KindOf(err), err)
	}
}

func TestRemoveProjectNetworkRefusesABadProjectBeforeAnythingStarts(t *testing.T) {
	fake := fakeProbeDocker(t)
	for _, project := range []string{
		"../x", "-p", "-leading-dash", "Uppercase", "has space", "has/slash", "_leading", "",
		strings.Repeat("a", maxProjectLength+1), "éclair", "dot.name", "orders\x00x",
	} {
		if err := RemoveProjectNetwork(context.Background(), project); KindOf(err) != KindInvalidArgument {
			t.Errorf("project %q: kind is %s (%v), want invalidArgument", project, KindOf(err), err)
		}
	}
	if calls := fake.recorded(t, fake.calls); calls != "" {
		t.Errorf("a refused network removal started docker anyway: %s", calls)
	}
}

// The network entry runs through RemoveProjectNetwork alone: Run refuses it
// as a template entry, and every other entry point refuses its name.
func TestOnlyRemoveProjectNetworkRunsTheNetworkEntry(t *testing.T) {
	fake := fakeProbeDocker(t)
	dir := t.TempDir()
	program, found := Lookup(DockerRemoveNetwork)
	if !found {
		t.Fatal("DockerRemoveNetwork is not in the table")
	}
	if _, err := Run(context.Background(), program, nil); KindOf(err) != KindInvalidProgram {
		t.Errorf("Run: kind is %s, want invalidProgram", KindOf(err))
	}
	if _, err := RunCompose(context.Background(), DockerRemoveNetwork, "orders-abc123", dir); KindOf(err) != KindInvalidArgument {
		t.Errorf("RunCompose: kind is %s, want invalidArgument", KindOf(err))
	}
	recorder := newLineRecorder()
	if _, err := RunComposeStreaming(context.Background(), DockerRemoveNetwork, "orders-abc123", dir, recorder.sink()); KindOf(err) != KindInvalidArgument {
		t.Errorf("RunComposeStreaming: kind is %s, want invalidArgument", KindOf(err))
	}
	if _, err := composeArgs(DockerRemoveNetwork, "orders-abc123", dir); KindOf(err) != KindInvalidArgument {
		t.Errorf("composeArgs, which RunComposeFollowing calls: kind is %s, want invalidArgument", KindOf(err))
	}
	if _, err := RunProbe(context.Background(), DockerRemoveNetwork, validSlots(t), nil); KindOf(err) != KindInvalidArgument {
		t.Errorf("RunProbe: kind is %s, want invalidArgument", KindOf(err))
	}
	if calls := fake.recorded(t, fake.calls); calls != "" {
		t.Errorf("another entry point ran the network entry: %s", calls)
	}
}
