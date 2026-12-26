// What docker network mode does to a loopback bootstrap address, through the
// real Apply on a real scratch project: in docker mode localhost, 127.0.0.1
// and [::1] are written as host.docker.internal with their port, and nothing
// else is ever changed. Every name comes from namesOf.

package connectionenv

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// dockerPlan is a plan whose source names source and whose destination
// names a connection with no loopback address, in mode.
func dockerPlan(mode NetworkMode, source string) Plan {
	return Plan{
		Source:      Block{ID: "orders", Connection: source},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
		NetworkMode: mode,
	}
}

func TestDockerModeWritesOnlyLoopbackHostsThroughTheGateway(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		servers []string
		want    string
		moved   []Translation
	}{
		{"localhost", []string{"localhost:9092"}, "host.docker.internal:9092",
			[]Translation{{From: "localhost:9092", To: "host.docker.internal:9092"}}},
		{"localhost in another case", []string{"LocalHost:19092"}, "host.docker.internal:19092",
			[]Translation{{From: "LocalHost:19092", To: "host.docker.internal:19092"}}},
		{"127.0.0.1", []string{"127.0.0.1:9093"}, "host.docker.internal:9093",
			[]Translation{{From: "127.0.0.1:9093", To: "host.docker.internal:9093"}}},
		{"[::1]", []string{"[::1]:9094"}, "host.docker.internal:9094",
			[]Translation{{From: "[::1]:9094", To: "host.docker.internal:9094"}}},
		{"127.0.0.2", []string{"127.0.0.2:9092"}, "127.0.0.2:9092", nil},
		{"[::2]", []string{"[::2]:9092"}, "[::2]:9092", nil},
		{"localhost.example.com", []string{"localhost.example.com:9092"}, "localhost.example.com:9092", nil},
		{"an ordinary name", []string{"broker-1:9092"}, "broker-1:9092", nil},
		{"a mixed list keeps its order",
			[]string{"broker-1:9092", "localhost:9092", "127.0.0.2:9092", "[::1]:9093", "127.0.0.1:9092"},
			"broker-1:9092,host.docker.internal:9092,127.0.0.2:9092,host.docker.internal:9093,host.docker.internal:9092",
			[]Translation{
				{From: "localhost:9092", To: "host.docker.internal:9092"},
				{From: "[::1]:9093", To: "host.docker.internal:9093"},
				{From: "127.0.0.1:9092", To: "host.docker.internal:9092"},
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			p.create(t, plaintext("in-cluster", c.servers...))
			p.create(t, plaintext("out-cluster", "out-1:9092"))
			report, err := p.apply(t, dockerPlan(NetworkDocker, "in-cluster"))
			if err != nil {
				t.Fatal(err)
			}
			env := p.env(t)
			if got := env[sourceNames(t).bootstrapServers]; got != c.want {
				t.Errorf("the source bootstrap variable is %q, want %q", got, c.want)
			}
			if got := env[destinationNames(t).bootstrapServers]; got != "out-1:9092" {
				t.Errorf("the destination bootstrap variable is %q, want it as stored", got)
			}
			for index := range c.moved {
				c.moved[index].BlockID = "orders"
			}
			if !reflect.DeepEqual(report.Translations, c.moved) {
				t.Errorf("the translations are %+v, want %+v", report.Translations, c.moved)
			}
		})
	}
}

func TestHostModeAndNoModeWriteLoopbackAddressesExactly(t *testing.T) {
	t.Parallel()
	for _, mode := range []NetworkMode{NetworkHost, ""} {
		t.Run("mode "+string(mode), func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			p.create(t, plaintext("in-cluster", "localhost:9092", "127.0.0.1:9093", "[::1]:9094"))
			p.create(t, plaintext("out-cluster", "out-1:9092"))
			report, err := p.apply(t, dockerPlan(mode, "in-cluster"))
			if err != nil {
				t.Fatal(err)
			}
			if got := p.env(t)[sourceNames(t).bootstrapServers]; got != "localhost:9092,127.0.0.1:9093,[::1]:9094" {
				t.Errorf("the source bootstrap variable is %q, want it as stored", got)
			}
			if len(report.Translations) != 0 {
				t.Errorf("the translations are %+v, want none", report.Translations)
			}
		})
	}
}

func TestEachSidesTranslationsCarryItsOwnBlockSourceFirst(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster", "localhost:9092"))
	p.create(t, plaintext("out-cluster", "broker-1:9092", "127.0.0.1:9093"))
	report, err := p.apply(t, dockerPlan(NetworkDocker, "in-cluster"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Translation{
		{BlockID: "orders", From: "localhost:9092", To: "host.docker.internal:9092"},
		{BlockID: "billing", From: "127.0.0.1:9093", To: "host.docker.internal:9093"},
	}
	if !reflect.DeepEqual(report.Translations, want) {
		t.Errorf("the translations are %+v, want %+v", report.Translations, want)
	}
	env := p.env(t)
	if got := env[destinationNames(t).bootstrapServers]; got != "broker-1:9092,host.docker.internal:9093" {
		t.Errorf("the destination bootstrap variable is %q", got)
	}
}

func TestSwitchingTheModeRewritesTheAddressAndKeepsTheUsersLines(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster", "localhost:9092"))
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	user := "# the user's own file\nMY_OWN=kept\nQUOTED=\"a b # c\"\n"
	p.writeEnvFile(t, user)
	source := sourceNames(t)
	for _, step := range []struct {
		mode NetworkMode
		want string
	}{
		{NetworkDocker, "host.docker.internal:9092"},
		{NetworkHost, "localhost:9092"},
		{NetworkDocker, "host.docker.internal:9092"},
	} {
		if _, err := p.apply(t, dockerPlan(step.mode, "in-cluster")); err != nil {
			t.Fatalf("%s: %v", step.mode, err)
		}
		if got := p.env(t)[source.bootstrapServers]; got != step.want {
			t.Errorf("after %s the source bootstrap variable is %q, want %q", step.mode, got, step.want)
		}
		text := p.envText(t)
		if !strings.HasPrefix(text, user) {
			t.Errorf("after %s the user's lines changed:\n%s", step.mode, text)
		}
		if strings.Count(text, source.bootstrapServers+"=") != 1 {
			t.Errorf("after %s the source bootstrap variable is not written once:\n%s", step.mode, text)
		}
	}
}

func TestAHandSetBootstrapLineIsNeverTranslated(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	hand := sourceNames(t).bootstrapServers + "=localhost:9092\n"
	p.writeEnvFile(t, hand)
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	report, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
		NetworkMode: NetworkDocker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if text := p.envText(t); !strings.HasPrefix(text, hand) || strings.Count(text, "localhost:9092") != 1 {
		t.Errorf("the hand-set line changed:\n%s", text)
	}
	if got := p.env(t)[sourceNames(t).bootstrapServers]; got != "localhost:9092" {
		t.Errorf("the hand-set value is %q", got)
	}
	if len(report.Translations) != 0 {
		t.Errorf("the translations are %+v, want none", report.Translations)
	}
}

// Apart from the bootstrap variable, a SASL_SSL connection's variables are
// the same in both modes: no protocol, SASL or TLS value is touched.
func TestDockerModeChangesNoVariableButTheBootstrapServers(t *testing.T) {
	t.Parallel()
	written := map[NetworkMode]map[string]string{}
	for _, mode := range []NetworkMode{NetworkDocker, NetworkHost} {
		p := newProject(t)
		// saslSSL's servers are broker-1:9093 and the loopback [::1]:9094.
		p.create(t, saslSSL(t, "secure", knownPassword))
		if _, err := p.apply(t, Plan{
			Source:      Block{ID: "orders", Connection: "secure"},
			Destination: Block{ID: "billing", Connection: "secure"},
			NetworkMode: mode,
		}); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		written[mode] = p.env(t)
	}
	docker, host := written[NetworkDocker], written[NetworkHost]
	for _, side := range []sideNames{sourceNames(t), destinationNames(t)} {
		if got := docker[side.bootstrapServers]; got != "broker-1:9093,host.docker.internal:9094" {
			t.Errorf("docker mode wrote %s as %q", side.bootstrapServers, got)
		}
		if got := host[side.bootstrapServers]; got != "broker-1:9093,[::1]:9094" {
			t.Errorf("host mode wrote %s as %q", side.bootstrapServers, got)
		}
		delete(docker, side.bootstrapServers)
		delete(host, side.bootstrapServers)
		if docker[side.saslPassword] == "" || docker[side.tlsClientKey] == "" {
			t.Errorf("%s or %s was not written", side.saslPassword, side.tlsClientKey)
		}
	}
	if len(docker) != len(host) {
		t.Errorf("docker mode wrote %d other variables, host mode %d", len(docker), len(host))
	}
	for name, value := range host {
		if docker[name] != value {
			t.Errorf("%s differs between the two modes", name)
		}
	}
}

func TestARefusedPlanTranslatesNothingAndWritesNoEnv(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster", "localhost:9092"))
	report, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "in-cluster"},
		Destination: Block{ID: "billing", Connection: "gone"},
		NetworkMode: NetworkDocker,
	})
	if own := ownError(t, err); own.Kind != KindConnectionNotFound {
		t.Fatalf("the refusal is %q, want %q", own.Kind, KindConnectionNotFound)
	}
	if len(report.Translations) != 0 {
		t.Errorf("the translations are %+v, want none", report.Translations)
	}
	if _, statErr := os.Lstat(filepath.Join(p.pipe, secrets.EnvFile)); !os.IsNotExist(statErr) {
		t.Errorf("the refused plan left a .env: %v", statErr)
	}
}
