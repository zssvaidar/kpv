package connectionenv

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// The canaries: the one password and the one client key every test sends
// through the mapping, so leak_test.go can look for them everywhere a
// message, an error or a report could carry one.
const (
	knownPassword = "p4ss-canary-5f1a9c-$#=\"' \\"
	otherPassword = "second-canary-7b2d4e"
)

// project is one authorized root in a scratch directory with a pipeline
// directory in it, the secrets writer over the guard, and a connection store
// held in memory only. Nothing here is the real home or config directory.
type project struct {
	root    string
	pipe    string
	guard   *projectfs.Guard
	files   *secrets.Files
	store   *connections.Store
	mapping *Mapping
}

func newProject(t *testing.T) *project {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	pipe := filepath.Join(root, "pipe")
	writeFile(t, filepath.Join(pipe, "pipeline.yaml"), "id: orders\n")
	guard, err := projectfs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	files := secrets.New(guard, nil)
	store := connections.Open(nil, nil, nil)
	return &project{
		root: root, pipe: pipe, guard: guard, files: files, store: store,
		mapping: New(store, files),
	}
}

func (p *project) apply(t *testing.T, plan Plan) (secrets.Report, error) {
	t.Helper()
	return p.mapping.Apply(context.Background(), p.pipe, plan)
}

// env is the .env as the secrets reader gives it, by key.
func (p *project) env(t *testing.T) map[string]string {
	t.Helper()
	read, err := p.files.ReadEnv(p.pipe)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, entry := range read.Entries {
		out[entry.Key] = entry.Value.Reveal()
	}
	return out
}

// envText is the file's own bytes, for a test about what a line looks like.
func (p *project) envText(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.pipe, secrets.EnvFile))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(data)
}

func (p *project) writeEnvFile(t *testing.T, content string) {
	t.Helper()
	writeFile(t, filepath.Join(p.pipe, secrets.EnvFile), content)
}

// create stores one connection, as httpapi would.
func (p *project) create(t *testing.T, fields map[string]any) {
	t.Helper()
	if _, err := p.store.Create(draft(fields)); err != nil {
		t.Fatalf("storing the connection %v: %v", fields["name"], err)
	}
}

// draft builds a create request the way httpapi does: every non-credential
// field as decoded JSON, every credential through connections.Credential.
func draft(fields map[string]any) connections.Draft {
	out := connections.Draft{Document: map[string]any{}, Credentials: map[string]secrets.Secret{}}
	for key, value := range fields {
		if connections.IsCredential(key) {
			secret, problems := connections.Credential(key, value.(string))
			out.Credentials[key] = secret
			out.Problems = append(out.Problems, problems...)
			continue
		}
		if list, ok := value.([]string); ok {
			items := make([]any, 0, len(list))
			for _, item := range list {
				items = append(items, item)
			}
			value = items
		}
		out.Document[key] = value
	}
	return out
}

// plaintext is a PLAINTEXT connection: a bootstrap list and nothing else, so
// every optional field is unset.
func plaintext(name string, servers ...string) map[string]any {
	if len(servers) == 0 {
		servers = []string{"broker-1:9092"}
	}
	return map[string]any{
		"name": name, "bootstrapServers": servers,
		"securityProtocol": connections.ProtocolPlaintext,
	}
}

// saslSSL is a SASL_SSL connection with every field set: the password and the
// client key are the canaries.
func saslSSL(t *testing.T, name, password string) map[string]any {
	t.Helper()
	material := testPEMs(t)
	return map[string]any{
		"name": name, "bootstrapServers": []string{"broker-1:9093", "[::1]:9094"},
		"securityProtocol": connections.ProtocolSASLSSL, "saslMechanism": "SCRAM-SHA-512",
		"saslUsername": "orders-writer", "saslPassword": password,
		"tlsCaCertificate": material.certificate, "tlsClientCertificate": material.certificate,
		"tlsClientKey": material.key,
	}
}

type pems struct {
	certificate string
	key         string
}

var (
	pemOnce sync.Once
	pemSet  pems
)

// testPEMs is one self-signed certificate and its key, made once.
func testPEMs(t *testing.T) pems {
	t.Helper()
	pemOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			panic(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "kpv test"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if err != nil {
			panic(err)
		}
		pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			panic(err)
		}
		pemSet = pems{
			certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
			key:         string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})),
		}
	})
	return pemSet
}

// oneConnection is a store holding exactly one record, for a record no
// create would store: the mapping must refuse it rather than trust the store.
type oneConnection struct{ connection connections.Connection }

func (o *oneConnection) Get(name string) (connections.Connection, bool) {
	if name != o.connection.Name {
		return connections.Connection{}, false
	}
	return o.connection, true
}

func secretPointer(value string) *secrets.Secret {
	out := secrets.NewSecret(value)
	return &out
}

func itoa(value int) string { return strconv.Itoa(value) }

// connectionSchema is schema/connection.schema.json as the connections
// package embeds it, so a value rule here is held against the schema itself.
func connectionSchema(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "connections", "connection.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ownError is the *Error a refusal must be, or the test fails.
func ownError(t *testing.T, err error) *Error {
	t.Helper()
	if err == nil {
		t.Fatal("the mapping did not refuse")
	}
	var own *Error
	if !errors.As(err, &own) {
		t.Fatalf("the refusal is not this package's error: %v", err)
	}
	return own
}

// names is the side's names, for a test that spells none of them.
func sourceNames(t *testing.T) sideNames {
	t.Helper()
	out, ok := namesOf(runtimecontract.Source)
	if !ok {
		t.Fatal("SOURCE is not a side")
	}
	return out
}

func destinationNames(t *testing.T) sideNames {
	t.Helper()
	out, ok := namesOf(runtimecontract.Destination)
	if !ok {
		t.Fatal("DESTINATION is not a side")
	}
	return out
}

// mentions reports whether text holds every one of the parts.
func mentions(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
