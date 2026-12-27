// The canary password and the canary client key through every path: neither
// appears in a message, an error, a report or anything the mapping writes
// outside the .env, and nothing is written under generated/.

package connectionenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

func TestNoCredentialAppearsInAMessageOrAReport(t *testing.T) {
	t.Parallel()
	material := testPEMs(t)
	source := sourceNames(t)
	paths := map[string]func(t *testing.T, p *project) (Report, error){
		"a connection the store does not have": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "gone"},
			})
		},
		"no connection and no bootstrap variable": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			return p.apply(t, Plan{
				Source:      Block{ID: "orders"},
				Destination: Block{ID: "billing", Connection: "stored"},
			})
		},
		"a user line on a reserved name": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			p.writeEnvFile(t, source.saslPassword+"=mine\n")
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "stored"},
			})
		},
		"a password that cannot be one variable": func(t *testing.T, p *project) (Report, error) {
			p.mapping = New(&oneConnection{connection: connections.Connection{
				Name: "broken", BootstrapServers: []string{"b:9092"},
				SecurityProtocol: connections.ProtocolSASLPlaintext, SASLMechanism: "PLAIN",
				SASLUsername: "orders", SASLPassword: secretPointer(knownPassword + "\n" + otherPassword),
			}}, p.files)
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "broken"},
				Destination: Block{ID: "billing", Connection: "broken"},
			})
		},
		"a client key that cannot be one variable": func(t *testing.T, p *project) (Report, error) {
			p.mapping = New(&oneConnection{connection: connections.Connection{
				Name: "broken", BootstrapServers: []string{"b:9092"},
				SecurityProtocol: connections.ProtocolSSL, TLSClientCertificate: material.certificate,
				TLSClientKey: secretPointer(material.key + "\x00"),
			}}, p.files)
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "broken"},
				Destination: Block{ID: "billing", Connection: "broken"},
			})
		},
		"an edited marker block": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			p.writeEnvFile(t, secrets.StartMarker+"\nHAND=edited\n# kpv end\n")
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "stored"},
			})
		},
		"a pipeline directory outside every root": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			return p.mapping.Apply(t.Context(), filepath.Join(p.root, "..", "elsewhere"), Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "stored"},
			})
		},
		"a write that goes through": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "stored"},
			})
		},
		// saslSSL holds the loopback [::1]:9094, so this write translates.
		"a docker-mode write with a loopback address": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "stored"},
				Destination: Block{ID: "billing", Connection: "stored"},
				NetworkMode: NetworkDocker,
			})
		},
		"a docker-mode plan refused after the write": func(t *testing.T, p *project) (Report, error) {
			p.create(t, saslSSL(t, "stored", knownPassword))
			p.create(t, plaintext("plain", "localhost:9092"))
			p.writeEnvFile(t, source.saslPassword+"=mine\n")
			return p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "plain"},
				Destination: Block{ID: "billing", Connection: "stored"},
				NetworkMode: NetworkDocker,
			})
		},
	}
	succeeds := map[string]bool{"a write that goes through": true, "a docker-mode write with a loopback address": true}
	translates := map[string]bool{"a docker-mode write with a loopback address": true, "a docker-mode plan refused after the write": true}
	for what, path := range paths {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			report, err := path(t, p)
			if wanted := !succeeds[what]; (err != nil) != wanted {
				t.Fatalf("error %v, wanted one: %v", err, wanted)
			}
			if (len(report.Translations) > 0) != translates[what] {
				t.Fatalf("the translations are %+v, wanted some: %v", report.Translations, translates[what])
			}
			rendered := []string{fmt.Sprint(report), fmt.Sprintf("%+v", report), fmt.Sprintf("%#v", report)}
			for _, translation := range report.Translations {
				rendered = append(rendered, fmt.Sprint(translation), fmt.Sprintf("%#v", translation),
					translation.BlockID, translation.From, translation.To)
			}
			if err != nil {
				rendered = append(rendered, err.Error(), fmt.Sprint(err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err))
				var own *Error
				if errors.As(err, &own) {
					for _, problem := range own.Problems {
						rendered = append(rendered, problem.String())
					}
					rendered = append(rendered, own.Reason, own.Variable, own.BlockID, own.Connection)
				}
			}
			for _, text := range rendered {
				for canary, name := range map[string]string{
					knownPassword: "the password", otherPassword: "the other password",
					material.key: "the client key",
				} {
					if strings.Contains(text, canary) {
						t.Errorf("%s appears in %q", name, text)
					}
				}
			}
			// Nothing but the two files the secrets package writes was
			// touched, so no credential is under generated/ or anywhere else.
			for name := range filesUnder(t, p.pipe) {
				switch name {
				case "pipeline.yaml", secrets.EnvFile, secrets.GitignoreFile:
				default:
					t.Errorf("the mapping left %s in the pipeline directory", name)
				}
			}
		})
	}
}

// Formatting the variables of a side shows no value, because each is a
// secrets.Secret.
func TestFormattingTheVariablesShowsNoValue(t *testing.T) {
	t.Parallel()
	material := testPEMs(t)
	set, err := Variables(runtimecontract.Source, connections.Connection{
		Name: "cluster", BootstrapServers: []string{"b:9093"},
		SecurityProtocol: connections.ProtocolSASLSSL, SASLMechanism: "PLAIN",
		SASLUsername: "orders", SASLPassword: secretPointer(knownPassword),
		TLSCACertificate: material.certificate, TLSClientCertificate: material.certificate,
		TLSClientKey: secretPointer(material.key),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{fmt.Sprint(set), fmt.Sprintf("%+v", set), fmt.Sprintf("%v", set[sourceNames(t).saslPassword])} {
		if strings.Contains(text, knownPassword) || strings.Contains(text, material.key) {
			t.Errorf("a credential appears in %q", text)
		}
		if !strings.Contains(text, secrets.Redacted) {
			t.Errorf("%q does not even redact", text)
		}
	}
}

// filesUnder is every file's name relative to directory.
func filesUnder(t *testing.T, directory string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(directory, path)
		if relErr != nil {
			return relErr
		}
		out[relative] = true
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}
