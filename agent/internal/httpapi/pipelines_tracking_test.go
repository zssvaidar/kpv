// The open and create answers say whether git tracks the pipeline's .env
// (#73). How the index is read is internal/gittrack's; these hold that the
// state reaches the answer in the schema's shape, with no path in it.

package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAndCreateCarryWhetherGitTracksTheEnv(t *testing.T) {
	t.Parallel()
	tree := newPipelinesTree(t)
	tree.write(t, "plain", minimalPipeline)
	tree.write(t, "fresh", minimalPipeline)
	mustMkdir(t, filepath.Join(tree.root, "fresh", ".git"))
	tree.write(t, "worktree", minimalPipeline)
	if err := os.WriteFile(filepath.Join(tree.root, "worktree", ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFile := EnvTrackingReasonGitFile
	for directory, want := range map[string]EnvTracking{
		"plain":    {State: EnvTrackingStateNoRepository},
		"fresh":    {State: EnvTrackingStateNotTracked},
		"worktree": {State: EnvTrackingStateCannotTell, Reason: &gitFile},
	} {
		answer := tree.open(t, directory)
		document := documentFrom(t, answer)
		assertPipelinesPairings(t, &document)
		if document.EnvTracking.State != want.State || (want.Reason == nil) != (document.EnvTracking.Reason == nil) ||
			(want.Reason != nil && *want.Reason != *document.EnvTracking.Reason) {
			t.Errorf("%s: %+v, want %+v", directory, document.EnvTracking, want)
		}
		if strings.Contains(answer.Body, "/elsewhere") || strings.Contains(answer.Body, ".git") {
			t.Errorf("%s: the answer holds a path: %s", directory, answer.Body)
		}
	}
	created := documentFrom(t, tree.create(t, createBody(tree.root, "Orders")))
	if created.EnvTracking.State != EnvTrackingStateNoRepository || created.EnvTracking.Reason != nil {
		t.Errorf("created %+v", created.EnvTracking)
	}
}

func TestAnEnvTrackingTheSchemaDoesNotListIsCannotTell(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ state, reason string }{{"", ""}, {"ignored", ""}, {"cannotTell", "/home/user"}} {
		got := envTrackingOf(c.state, c.reason)
		if got.State != EnvTrackingStateCannotTell || got.Reason == nil || *got.Reason != EnvTrackingReasonGitUnreadable {
			t.Errorf("%+v answered %+v", c, got)
		}
	}
	if got := envTrackingOf("cannotTell", "splitIndex"); got.Reason == nil || *got.Reason != EnvTrackingReasonSplitIndex {
		t.Errorf("a listed reason answered %+v", got)
	}
	if got := envTrackingOf("tracked", "corrupt"); got.State != EnvTrackingStateTracked || got.Reason != nil {
		t.Errorf("tracked answered %+v", got)
	}
}
