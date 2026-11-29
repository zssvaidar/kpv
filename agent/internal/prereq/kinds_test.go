package prereq

import (
	"errors"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/process"
)

// wantKinds is the fixed set of kinds each tool can have (#51).
var wantKinds = map[Tool][]Kind{
	Docker:  {KindAvailable, KindNotInstalled, KindDaemonUnreachable, KindPermissionDenied, KindTimedOut, KindUnsupported, KindFailed},
	Compose: {KindAvailable, KindMissing, KindNotInstalled, KindTimedOut, KindUnsupported, KindFailed},
	Python3: {KindAvailable, KindNotInstalled, KindTimedOut, KindUnsupported, KindFailed},
	Node:    {KindAvailable, KindNotInstalled, KindTimedOut, KindUnsupported, KindFailed},
}

func TestEveryKindHasOneFixedSentence(t *testing.T) {
	t.Parallel()
	if len(sentences) != len(tools) || len(wantKinds) != len(tools) {
		t.Fatalf("sentences has %d tools, want %d", len(sentences), len(tools))
	}
	for _, tool := range tools {
		table := sentences[tool]
		if len(table) != len(wantKinds[tool]) {
			t.Errorf("%s has sentences for %d kinds, want %d", tool, len(table), len(wantKinds[tool]))
		}
		seen := map[string]bool{}
		for _, kind := range wantKinds[tool] {
			sentence := table[kind]
			switch {
			case sentence == "":
				t.Errorf("%s's kind %s has no sentence", tool, kind)
			case strings.ContainsAny(sentence, "%{}"):
				t.Errorf("%s's %s sentence %q looks like a template", tool, kind, sentence)
			case seen[sentence]:
				t.Errorf("%s says %q for two kinds", tool, sentence)
			}
			seen[sentence] = true
		}
	}
	says := map[string]string{
		sentences[Docker][KindNotInstalled]:      "not installed",
		sentences[Python3][KindNotInstalled]:     "not installed",
		sentences[Node][KindNotInstalled]:        "not installed",
		sentences[Compose][KindNotInstalled]:     "not installed",
		sentences[Docker][KindDaemonUnreachable]: "installed but its daemon is not answering",
		sentences[Docker][KindPermissionDenied]:  "may not use Docker's socket",
		sentences[Compose][KindMissing]:          "Compose v2 is not available",
	}
	for sentence, want := range says {
		if !strings.Contains(sentence, want) {
			t.Errorf("%q does not say %q", sentence, want)
		}
	}
}

func TestClassifyEveryProcessOutcome(t *testing.T) {
	t.Parallel()
	exited := func(stderr string) error {
		return &process.Error{Kind: process.KindExited, ExitCode: 1, Stderr: []byte(stderr)}
	}
	cases := []struct {
		tool Tool
		err  error
		want Kind
	}{
		{Docker, nil, KindAvailable},
		{Docker, &process.Error{Kind: process.KindNotFound}, KindNotInstalled},
		{Docker, &process.Error{Kind: process.KindTimedOut}, KindTimedOut},
		{Docker, &process.Error{Kind: process.KindCanceled}, KindTimedOut},
		{Docker, &process.Error{Kind: process.KindUnsupported}, KindUnsupported},
		{Docker, &process.Error{Kind: process.KindSignaled, Stderr: []byte("Cannot connect to the Docker daemon")}, KindFailed},
		{Docker, &process.Error{Kind: process.KindOutputTooLarge}, KindFailed},
		{Docker, &process.Error{Kind: process.KindStartFailed}, KindFailed},
		{Docker, &process.Error{Kind: process.KindInvalidProgram}, KindFailed},
		{Docker, errors.New("not a process error"), KindFailed},
		{Docker, exited("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"), KindDaemonUnreachable},
		{Docker, exited("permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock"), KindPermissionDenied},
		{Docker, exited("anything else"), KindFailed},
		{Docker, exited(""), KindFailed},
		{Compose, exited("docker: 'compose' is not a docker command."), KindMissing},
		{Compose, exited("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"), KindFailed},
		{Compose, exited("anything else"), KindFailed},
		{Compose, &process.Error{Kind: process.KindNotFound}, KindNotInstalled},
		{Compose, &process.Error{Kind: process.KindUnsupported}, KindUnsupported},
		{Python3, exited("docker: 'compose' is not a docker command."), KindFailed},
		{Python3, &process.Error{Kind: process.KindNotFound}, KindNotInstalled},
		{Node, exited("permission denied while trying to connect to the Docker daemon socket"), KindFailed},
		{Node, &process.Error{Kind: process.KindTimedOut}, KindTimedOut},
	}
	for _, c := range cases {
		got := classify(c.tool, c.err)
		if got != c.want {
			t.Errorf("%s with %v is %s, want %s", c.tool, c.err, got, c.want)
		}
		if sentences[c.tool][got] == "" {
			t.Errorf("%s answered %s, which has no sentence", c.tool, got)
		}
	}
}

func TestEveryProbeIsInTheProgramTable(t *testing.T) {
	t.Parallel()
	for _, name := range []process.Name{process.DockerInfo, process.DockerComposeVersion, process.Python3Version, process.NodeVersion} {
		if _, found := process.Lookup(name); !found {
			t.Errorf("%s is not in the program table", name)
		}
	}
}
