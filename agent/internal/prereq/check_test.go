//go:build unix

package prereq_test

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/prereq"
)

// Recorded Docker stderr.
const (
	daemonDown      = "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n"
	daemonDown29    = "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory\n"
	socketDenied    = "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock: Get \"http://%2Fvar%2Frun%2Fdocker.sock/v1.24/info\": dial unix /var/run/docker.sock: connect: permission denied\n"
	socketDenied29  = "permission denied while trying to connect to the docker API at unix:///var/run/docker.sock\n"
	composeNotThere = "docker: 'compose' is not a docker command.\nSee 'docker --help'\n"
	composeUnknown  = "docker: unknown command: docker compose\n\nRun 'docker --help' for more information\n"
)

var allTools = []prereq.Tool{prereq.Docker, prereq.Compose, prereq.Python3, prereq.Node}

func kinds(t *testing.T, report prereq.Report) map[prereq.Tool]prereq.Kind {
	t.Helper()
	if len(report.Entries) != len(allTools) {
		t.Fatalf("the report has %d entries, want 4: %+v", len(report.Entries), report)
	}
	out := map[prereq.Tool]prereq.Kind{}
	for i, entry := range report.Entries {
		if entry.Tool != allTools[i] {
			t.Errorf("entry %d is %s, want %s", i, entry.Tool, allTools[i])
		}
		if entry.Sentence == "" {
			t.Errorf("%s is %s with no sentence", entry.Tool, entry.Kind)
		}
		out[entry.Tool] = entry.Kind
	}
	return out
}

func expect(t *testing.T, report prereq.Report, want map[prereq.Tool]prereq.Kind) {
	t.Helper()
	got := kinds(t, report)
	for _, tool := range allTools {
		if got[tool] != want[tool] {
			t.Errorf("%s is %s, want %s", tool, got[tool], want[tool])
		}
	}
}

func all(kind prereq.Kind) map[prereq.Tool]prereq.Kind {
	return map[prereq.Tool]prereq.Kind{prereq.Docker: kind, prereq.Compose: kind, prereq.Python3: kind, prereq.Node: kind}
}

func TestEverythingInstalledIsAvailable(t *testing.T) {
	newMachine(t).install("docker", "python3", "node")
	expect(t, prereq.Check(context.Background()), all(prereq.KindAvailable))
}

func TestNothingInstalledIsNotInstalled(t *testing.T) {
	m := newMachine(t).install("python3")
	report := prereq.Check(context.Background())
	want := all(prereq.KindNotInstalled)
	want[prereq.Python3] = prereq.KindAvailable
	expect(t, report, want)
	if runs := m.runs(dockerCompose); len(runs) != 0 {
		t.Errorf("compose was run with no docker on PATH: %q", runs)
	}
	entry, _ := report.Entry(prereq.Docker)
	if !strings.Contains(entry.Sentence, "not installed") {
		t.Errorf("Docker's notInstalled sentence %q does not say it is not installed", entry.Sentence)
	}
}

func TestDockerFailuresAreMappedFromRecordedStderr(t *testing.T) {
	cases := []struct {
		name          string
		info, compose behaviour
		docker, comp  prereq.Kind
	}{
		{"daemon down, compose still available", behaviour{Stderr: daemonDown, Exit: 1}, behaviour{}, prereq.KindDaemonUnreachable, prereq.KindAvailable},
		{"daemon down as Docker 29 says it", behaviour{Stderr: daemonDown29, Exit: 1}, behaviour{}, prereq.KindDaemonUnreachable, prereq.KindAvailable},
		{"socket denied", behaviour{Stderr: socketDenied, Exit: 1}, behaviour{}, prereq.KindPermissionDenied, prereq.KindAvailable},
		{"socket denied as Docker 29 says it", behaviour{Stderr: socketDenied29, Exit: 1}, behaviour{}, prereq.KindPermissionDenied, prereq.KindAvailable},
		{"compose missing", behaviour{}, behaviour{Stderr: composeNotThere, Exit: 1}, prereq.KindAvailable, prereq.KindMissing},
		{"compose unknown as Docker 29 says it", behaviour{}, behaviour{Stderr: composeUnknown, Exit: 1}, prereq.KindAvailable, prereq.KindMissing},
		{"compose unknown on a down daemon", behaviour{Stderr: daemonDown, Exit: 1}, behaviour{Stderr: composeUnknown, Exit: 1}, prereq.KindDaemonUnreachable, prereq.KindMissing},
		{"other failures", behaviour{Stderr: "something else broke\n", Exit: 1}, behaviour{Stderr: "also broke\n", Exit: 125}, prereq.KindFailed, prereq.KindFailed},
		{"a failure with no stderr", behaviour{Exit: 2, Stdout: "29.0.0\n"}, behaviour{Exit: 1, Stdout: "Docker Compose version v2\n"}, prereq.KindFailed, prereq.KindFailed},
		{"compose's message from docker info is not missing", behaviour{Stderr: composeNotThere, Exit: 1}, behaviour{Stderr: daemonDown, Exit: 1}, prereq.KindFailed, prereq.KindFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newMachine(t).install("docker", "python3", "node").behave(map[string]behaviour{dockerInfo: c.info, dockerCompose: c.compose})
			want := all(prereq.KindAvailable)
			want[prereq.Docker], want[prereq.Compose] = c.docker, c.comp
			expect(t, prereq.Check(context.Background()), want)
		})
	}
}

func TestPythonAndNodeFailuresAreFailed(t *testing.T) {
	newMachine(t).install("docker", "python3", "node").behave(map[string]behaviour{
		python3: {Stderr: daemonDown, Exit: 1}, node: {Stderr: composeNotThere, Exit: 9},
	})
	want := all(prereq.KindAvailable)
	want[prereq.Python3], want[prereq.Node] = prereq.KindFailed, prereq.KindFailed
	expect(t, prereq.Check(context.Background()), want)
}

// A probe that never exits is bounded by its own timeout. Docker's two probes
// run one after the other, so a hanging one is allowed its timeout plus how
// long the other takes when nothing hangs, measured first on the same fakes.
func TestAProbeThatNeverExitsIsTimedOutAndTheRestAreReported(t *testing.T) {
	cases := []struct {
		hang    string
		tool    prereq.Tool
		timeout time.Duration
	}{
		{dockerInfo, prereq.Docker, 5 * time.Second},
		{dockerCompose, prereq.Compose, 5 * time.Second},
		{python3, prereq.Python3, 3 * time.Second},
		{node, prereq.Node, 3 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.hang, func(t *testing.T) {
			m := newMachine(t).install("docker", "python3", "node")
			start := time.Now()
			expect(t, prereq.Check(context.Background()), all(prereq.KindAvailable))
			baseline := time.Since(start)
			m.behave(map[string]behaviour{c.hang: {Hang: true}})
			start = time.Now()
			report := prereq.Check(context.Background())
			if elapsed := time.Since(start); elapsed > c.timeout+baseline+time.Second {
				t.Errorf("the check took %v, past the %v timeout plus a second (and %v for the rest)", elapsed, c.timeout, baseline)
			}
			want := all(prereq.KindAvailable)
			want[c.tool] = prereq.KindTimedOut
			expect(t, report, want)
		})
	}
}

func TestAContextThatEndsEarlyMakesEveryUnfinishedEntryTimedOut(t *testing.T) {
	hangAll := map[string]behaviour{dockerInfo: {Hang: true}, dockerCompose: {Hang: true}, python3: {Hang: true}, node: {Hang: true}}
	t.Run("deadline", func(t *testing.T) {
		newMachine(t).install("docker", "python3", "node").behave(hangAll)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		report := prereq.Check(ctx)
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("the check took %v after a 300ms deadline", elapsed)
		}
		expect(t, report, all(prereq.KindTimedOut))
	})
	t.Run("canceled", func(t *testing.T) {
		newMachine(t).install("docker", "python3", "node").behave(hangAll)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(300*time.Millisecond, cancel)
		expect(t, prereq.Check(ctx), all(prereq.KindTimedOut))
	})
	t.Run("finished entries keep their kind", func(t *testing.T) {
		newMachine(t).install("docker", "node").behave(map[string]behaviour{dockerCompose: {Hang: true}, node: {Hang: true}})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		want := all(prereq.KindTimedOut)
		want[prereq.Docker], want[prereq.Python3] = prereq.KindAvailable, prereq.KindNotInstalled
		expect(t, prereq.Check(ctx), want)
	})
}

func TestNoOutputOrEnvironmentValueReachesTheReportOrALog(t *testing.T) {
	const canary = "kpv-canary-7f3a91"
	t.Setenv("DOCKER_HOST", "unix:///"+canary+".sock")
	var logged, slogged bytes.Buffer
	log.SetOutput(&logged)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&slogged, nil)))
	t.Cleanup(func() { log.SetOutput(os.Stderr); slog.SetDefault(previous) })

	loud := behaviour{EchoEnv: true, Stdout: canary + "\n", Stderr: canary + "\n"}
	for _, exit := range []int{0, 1} {
		loud.Exit = exit
		m := newMachine(t).install("docker", "python3", "node").behave(map[string]behaviour{
			dockerInfo: loud, dockerCompose: loud, python3: loud, node: loud,
		})
		report := prereq.Check(context.Background())
		if printed := fmt.Sprintf("%+v %#v", report, report); strings.Contains(printed, canary) {
			t.Errorf("the report holds the canary: %s", printed)
		}
		runs := m.runs(dockerInfo)
		if len(runs) != 1 || !strings.Contains(runs[0], "DOCKER_HOST=unix:///"+canary) {
			t.Fatalf("docker info did not see the canary DOCKER_HOST, so this test proves nothing: %q", runs)
		}
	}
	if logged.Len() != 0 || slogged.Len() != 0 {
		t.Errorf("the package logged: %q %q", logged.String(), slogged.String())
	}
}

func TestEnvironmentPassedToEachProbe(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///scratch.sock")
	t.Setenv("DOCKER_CONTEXT", "scratch")
	t.Setenv("DOCKER_CONFIG", "/scratch/config")
	t.Setenv("HOME", "/scratch/home")
	t.Setenv("KPV_UNLISTED", "unlisted")
	m := newMachine(t).install("docker", "python3", "node")
	prereq.Check(context.Background())
	for _, key := range []string{dockerInfo, dockerCompose} {
		runs := m.runs(key)
		if len(runs) != 1 {
			t.Fatalf("%s ran %d times, want once", key, len(runs))
		}
		for _, want := range []string{"DOCKER_HOST=unix:///scratch.sock", "DOCKER_CONTEXT=scratch", "DOCKER_CONFIG=/scratch/config", "HOME=/scratch/home"} {
			if !strings.Contains(runs[0], want) {
				t.Errorf("%s did not get %s: %q", key, want, runs[0])
			}
		}
		if strings.Contains(runs[0], "KPV_UNLISTED") {
			t.Errorf("%s got a variable it does not list", key)
		}
	}
	for _, key := range []string{python3, node} {
		runs := m.runs(key)
		if len(runs) != 1 {
			t.Fatalf("%s ran %d times, want once", key, len(runs))
		}
		if environment := runs[0][strings.Index(runs[0], "--\n")+3:]; strings.TrimSpace(environment) != "PATH="+m.dir {
			t.Errorf("%s got more than PATH: %q", key, environment)
		}
	}
}

func TestReRunningNeedsNoRestart(t *testing.T) {
	m := newMachine(t)
	if got := kinds(t, prereq.Check(context.Background())); got[prereq.Docker] != prereq.KindNotInstalled || got[prereq.Compose] != prereq.KindNotInstalled {
		t.Fatalf("with no docker on PATH: %v", got)
	}
	m.install("docker")
	if got := kinds(t, prereq.Check(context.Background())); got[prereq.Docker] != prereq.KindAvailable || got[prereq.Compose] != prereq.KindAvailable {
		t.Fatalf("after installing docker: %v", got)
	}
}

func TestConcurrentChecks(t *testing.T) {
	newMachine(t).install("docker", "python3", "node").behave(map[string]behaviour{node: {Stderr: "broken\n", Exit: 1}})
	want := all(prereq.KindAvailable)
	want[prereq.Node] = prereq.KindFailed
	var wait sync.WaitGroup
	reports := make([]prereq.Report, 8)
	for i := range reports {
		wait.Add(1)
		go func() {
			defer wait.Done()
			reports[i] = prereq.Check(context.Background())
		}()
	}
	wait.Wait()
	for _, report := range reports {
		expect(t, report, want)
	}
}

// TestQAReport prints the report for the machine it runs on. It is skipped
// unless KPV_QA_PREREQ is set; agent/internal/prereq/CLAUDE.md says how to
// run it with an empty PATH.
func TestQAReport(t *testing.T) {
	if os.Getenv("KPV_QA_PREREQ") == "" {
		t.Skip("set KPV_QA_PREREQ to print the report for this machine")
	}
	for _, entry := range prereq.Check(context.Background()).Entries {
		fmt.Printf("%-8s %-18s %s\n", entry.Tool, entry.Kind, entry.Sentence)
	}
}
