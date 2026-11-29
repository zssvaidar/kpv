package manifests

import (
	"fmt"
	"strings"
	"testing"
)

// The report carries names only. A canary in a credential-bearing URL of
// every manifest, and in versions, specifiers, extras, markers and paths, is
// found nowhere in it.
func TestTheReportCarriesNoTextOfTheFileButNames(t *testing.T) {
	t.Parallel()
	const canary = "kpvCanary7e3f"
	tr := newTree(t)
	tr.write("requirements.txt", strings.Join([]string{
		"--index-url https://user:" + canary + "@host/simple",
		"--extra-index-url https://" + canary + "@host/",
		"-r " + canary + ".txt",
		"name @ https://" + canary + "@host/x.whl",
		"confluent-kafka[" + canary + "]==2.16.2." + canary + " ; python_version > \"" + canary + "\"",
		"git+https://" + canary + "@host/y.git",
		"./" + canary,
		"requests # " + canary,
	}, "\n"))
	tr.write("pyproject.toml", "[project]\ndependencies = [\"x @ https://"+canary+"@host/\"]\n")
	tr.write("package.json", `{"name": "`+canary+`", "dependencies": {"x": "git+https://`+canary+`@host/x.git",
		"@confluentinc/kafka-javascript": "1.11.0-`+canary+`"}, "devDependencies": {"y": "file:../`+canary+`"},
		"scripts": {"start": "`+canary+`"}}`)
	tr.write("go.mod", "module "+canary+".local/user\n"+
		"go 1.27\n"+
		"require github.com/twmb/franz-go v1.22.3-"+canary+" // "+canary+"\n"+
		"replace github.com/twmb/franz-go => https://"+canary+"@host/franz-go v1.0.0\n"+
		"replace github.com/a/b => ../"+canary+"\n")
	report := tr.mustDetect("")
	if len(report.Manifests) != 4 {
		t.Fatalf("report %+v, want four manifests", report)
	}
	for _, manifest := range report.Manifests {
		if manifest.Outcome != Parsed && manifest.Outcome != NotParsed {
			t.Errorf("%s: %s, want it read so the canary is looked for in its names", manifest.File, manifest.Outcome)
		}
	}
	for _, printed := range []string{fmt.Sprintf("%+v", report), fmt.Sprintf("%#v", report)} {
		if strings.Contains(strings.ToLower(printed), strings.ToLower(canary)) {
			t.Errorf("the canary is in the report: %s", printed)
		}
		if strings.Contains(printed, "2.16.2") || strings.Contains(printed, "1.22.3") || strings.Contains(printed, "host") {
			t.Errorf("a version or URL is in the report: %s", printed)
		}
	}
}
