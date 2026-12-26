// RunProbe (#25): the probe entry point's slot validation at its real
// surface, and the exact argument lists it runs. The fake docker is a
// script this test puts on PATH in a scratch directory; it records its argv
// and stdin into an absolute path baked into it (the probe entries run in
// "/", as Run does, so the fake cannot record into its working directory as
// the compose fake does). A refusal is proved by the absence of its record,
// a run by the exact argv — never by a string the entry point built in
// memory.

package process

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// probeFake is a fake docker on a scratch PATH and the file it records to.
type probeFake struct {
	calls string
	stdin string
}

func fakeProbeDocker(t *testing.T) probeFake {
	t.Helper()
	if _, err := os.Lstat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh for the fake docker")
	}
	bin := t.TempDir()
	records := t.TempDir()
	fake := probeFake{calls: filepath.Join(records, "calls.txt"), stdin: filepath.Join(records, "stdin.txt")}
	script := "#!/bin/sh\n" +
		"{ printf '%s' \"$0\"; for a in \"$@\"; do printf ' <%s>' \"$a\"; done; printf '\\n'; } >> " + fake.calls + "\n" +
		"/bin/cat >> " + fake.stdin + "\n" +
		"echo fake-err >&2\n" +
		"if [ -f " + filepath.Join(records, "exit.txt") + " ]; then read code < " + filepath.Join(records, "exit.txt") + "; exit \"$code\"; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return fake
}

func (f probeFake) recorded(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// validSlots is a set of slot values of exactly the shape the entries need,
// with real files behind the two paths.
func validSlots(t *testing.T) ProbeSlots {
	t.Helper()
	scratch := t.TempDir()
	context := filepath.Join(scratch, "build")
	if err := os.Mkdir(context, 0o700); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(scratch, "env")
	if err := os.WriteFile(envFile, []byte("KPV_SOURCE_BOOTSTRAP_SERVERS=localhost:9092\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ProbeSlots{
		Tag:       "kpv-probe:0123456789ab",
		Context:   context,
		Container: "kpv-probe-abcdef012345",
		EnvFile:   envFile,
	}
}

func TestRunProbeRunsEachEntrysExactArgumentList(t *testing.T) {
	fake := fakeProbeDocker(t)
	slots := validSlots(t)
	if _, err := RunProbe(context.Background(), DockerBuildProbe, slots, nil); err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := RunProbe(context.Background(), DockerInspectProbe, slots, nil); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if _, err := RunProbe(context.Background(), DockerRunProbe, slots, []byte("print('probe')\n")); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := RunProbe(context.Background(), DockerRemoveProbe, slots, nil); err != nil {
		t.Fatalf("remove: %v", err)
	}
	want := "docker <build> <-t> <kpv-probe:0123456789ab> <" + slots.Context + ">\n" +
		"docker <image> <inspect> <--format> <{{.Id}}> <kpv-probe:0123456789ab>\n" +
		"docker <run> <--rm> <-i> <--name> <kpv-probe-abcdef012345> <--env-file> <" + slots.EnvFile + "> " +
		"<--add-host> <host.docker.internal:host-gateway> <kpv-probe:0123456789ab> <python3> <-></>\n" +
		"docker <rm> <-f> <kpv-probe-abcdef012345>\n"
	want = strings.Replace(want, "<-></>", "<->", 1)
	// The shell gives $0 as the script's path, so the recorded line starts
	// with the fake's own absolute path; every argument after it is the
	// entry's.
	calls := fake.recorded(t, fake.calls)
	calls = regexp.MustCompile(`(?m)^\S*docker `).ReplaceAllString(calls, "docker ")
	if calls != want {
		t.Errorf("the recorded calls are\n%s\nwant\n%s", calls, want)
	}
	// The script reaches the child on stdin and nowhere else, and only the
	// run entry writes any.
	if stdin := fake.recorded(t, fake.stdin); stdin != "print('probe')\n" {
		t.Errorf("the recorded stdin is %q", stdin)
	}
}

func TestRunProbeRefusesEveryOtherTableEntryAndEveryMalformedSlot(t *testing.T) {
	fake := fakeProbeDocker(t)
	valid := validSlots(t)
	for _, name := range []Name{DockerInfo, DockerComposeUp, DockerComposeDown, PythonParser, NodeParser, Name("nope"), Name("")} {
		if _, err := RunProbe(context.Background(), name, valid, nil); KindOf(err) != KindInvalidArgument {
			t.Errorf("entry %q: kind is %s (%v), want invalidArgument", name, KindOf(err), err)
		}
	}

	names := []string{
		"",                        // no value at all
		"kpv-probe:0123456789AB",  // uppercase hex is not the pattern
		"kpv-probe:0123456789ab1", // too long
		"kpv-probe:0123456789a",   // too short
		"kpv-probe:0123456789ag",  // not hex
		"alpine:latest",           // another image
		"--help",                  // flag-shaped
		"-t",                      //
		"kpv-probe:0123456789ab extra",
		"kpv-probe-0123456789ab", // the container shape, not the tag's
	}
	for _, tag := range names {
		slots := valid
		slots.Tag = tag
		for _, name := range []Name{DockerBuildProbe, DockerInspectProbe, DockerRunProbe} {
			if _, err := RunProbe(context.Background(), name, slots, nil); KindOf(err) != KindInvalidArgument {
				t.Errorf("%s with tag %q: kind is %s", name, tag, KindOf(err))
			}
		}
	}
	for _, container := range []string{
		"", "kpv-probe-0123456789AB", "kpv-probe-0123456789ab1", "kpv-probe:0123456789ab",
		"--rm", "-i", "kpv-probe-0123456789ab extra", "kpv-probe-éclairzzzz",
	} {
		slots := valid
		slots.Container = container
		for _, name := range []Name{DockerRunProbe, DockerRemoveProbe} {
			if _, err := RunProbe(context.Background(), name, slots, nil); KindOf(err) != KindInvalidArgument {
				t.Errorf("%s with container %q: kind is %s", name, container, KindOf(err))
			}
		}
	}

	missing := filepath.Join(t.TempDir(), "gone")
	for _, path := range []string{
		"",                              // no value at all
		"relative/path",                 //
		"../escape",                     //
		missing,                         // not on disk
		valid.Context + "/../build",     // not clean
		"/dev/null\x00/etc/passwd",      // a NUL
		"/" + strings.Repeat("a", 4096), // over the cap
		valid.EnvFile,                   // a file where a directory is needed
	} {
		slots := valid
		slots.Context = path
		if _, err := RunProbe(context.Background(), DockerBuildProbe, slots, nil); KindOf(err) != KindInvalidArgument {
			t.Errorf("build with context %q: kind is %s", path, KindOf(err))
		}
	}
	for _, path := range []string{
		"", "relative/env", "../env", missing, valid.EnvFile + "/../env",
		"/dev/null\x00/etc/passwd", "/" + strings.Repeat("a", 4096),
		valid.Context, // a directory where a regular file is needed
	} {
		slots := valid
		slots.EnvFile = path
		if _, err := RunProbe(context.Background(), DockerRunProbe, slots, nil); KindOf(err) != KindInvalidArgument {
			t.Errorf("run with env file %q: kind is %s", path, KindOf(err))
		}
	}

	if calls := fake.recorded(t, fake.calls); calls != "" {
		t.Errorf("a refused probe started docker anyway: %s", calls)
	}
}

func TestRunRefusesEveryTemplateEntryOutright(t *testing.T) {
	fake := fakeProbeDocker(t)
	for _, name := range []Name{DockerComposeUp, DockerComposeDown, DockerComposePs, DockerComposeLogs, DockerBuildProbe, DockerInspectProbe, DockerRunProbe, DockerRemoveProbe, DockerRemoveNetwork} {
		program, found := Lookup(name)
		if !found {
			t.Fatalf("%s is not in the table", name)
		}
		if _, err := Run(context.Background(), program, nil); KindOf(err) != KindInvalidProgram {
			t.Errorf("Run(%s): kind is %s (%v), want invalidProgram", name, KindOf(err), err)
		}
	}
	if calls := fake.recorded(t, fake.calls); calls != "" {
		t.Errorf("Run started a template entry anyway: %s", calls)
	}
}

func TestRunProbeAnswersTheCapturedOutputOnFailure(t *testing.T) {
	fake := fakeProbeDocker(t)
	slots := validSlots(t)
	exitFile := filepath.Join(filepath.Dir(fake.calls), "exit.txt")
	if err := os.WriteFile(exitFile, []byte("3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := RunProbe(context.Background(), DockerRunProbe, slots, nil)
	if KindOf(err) != KindExited {
		t.Fatalf("kind is %s (%v), want exited", KindOf(err), err)
	}
	if !strings.Contains(string(out.Stderr), "fake-err") {
		t.Errorf("the failure's retained stderr is %q", out.Stderr)
	}
}
