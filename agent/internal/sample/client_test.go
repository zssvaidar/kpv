package sample

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

func testCertificateAndKey(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "kpv"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
}

func secretPointer(value string) *secrets.Secret {
	secret := secrets.NewSecret(value)
	return &secret
}

// Every securityProtocol and saslMechanism the connection schema allows maps
// onto the franz-go settings #89's Go column names, broker-free.
func TestClientOptionsCoverEveryProtocolAndMechanism(t *testing.T) {
	t.Parallel()
	certificate, key := testCertificateAndKey(t)
	base := connections.Connection{Name: "c", BootstrapServers: []string{"broker:9093"}}
	for _, protocol := range []string{"PLAINTEXT", "SSL", "SASL_PLAINTEXT", "SASL_SSL"} {
		for _, mechanism := range []string{"", "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"} {
			t.Run(protocol+"/"+mechanism, func(t *testing.T) {
				t.Parallel()
				connection := base
				connection.SecurityProtocol = protocol
				connection.SASLMechanism = mechanism
				if strings.HasPrefix(protocol, "SASL_") {
					connection.SASLUsername = "svc"
					connection.SASLPassword = secretPointer("pw")
				}
				if protocol == "SSL" || protocol == "SASL_SSL" {
					connection.TLSCACertificate = certificate
					connection.TLSClientCertificate = certificate
					connection.TLSClientKey = secretPointer(key)
				}
				_, err := clientOptions(connection)
				saslAllowed := strings.HasPrefix(protocol, "SASL_")
				if saslAllowed && mechanism == "" {
					refuseKind(t, err, KindIO)
					return
				}
				// A mechanism on a non-SASL protocol is not a stored
				// record's shape; the mapping ignores it rather than
				// inventing SASL the protocol does not name.
				if err != nil {
					t.Fatalf("clientOptions: %v", err)
				}
				if saslAllowed {
					got, err := saslFor(connection)
					if err != nil {
						t.Fatal(err)
					}
					if got.Name() != mechanism {
						t.Errorf("mechanism = %s, want %s", got.Name(), mechanism)
					}
				}
				if protocol == "SSL" || protocol == "SASL_SSL" {
					config, err := tlsConfigFor(connection)
					if err != nil {
						t.Fatal(err)
					}
					if config.RootCAs == nil {
						t.Error("a CA certificate was given but no pool was built")
					}
					if len(config.Certificates) != 1 {
						t.Errorf("certificates = %d, want the client pair", len(config.Certificates))
					}
					if config.MinVersion != tls.VersionTLS12 {
						t.Errorf("MinVersion = %x, want TLS 1.2", config.MinVersion)
					}
				}
			})
		}
	}
}

func TestTLSConfigWithoutMaterialUsesTheSystemPool(t *testing.T) {
	t.Parallel()
	config, err := tlsConfigFor(connections.Connection{SecurityProtocol: "SSL"})
	if err != nil {
		t.Fatal(err)
	}
	if config.RootCAs != nil || len(config.Certificates) != 0 {
		t.Errorf("config = %+v, want the system pool and no client certificate", config)
	}
}

func TestTLSMappingRefusesUnusableMaterialByKindOnly(t *testing.T) {
	t.Parallel()
	certificate, key := testCertificateAndKey(t)
	for name, connection := range map[string]connections.Connection{
		"bad ca":           {TLSCACertificate: "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"},
		"cert without key": {TLSClientCertificate: certificate},
		"key without cert": {TLSClientKey: secretPointer(key)},
		"mismatched pair":  {TLSClientCertificate: certificate, TLSClientKey: secretPointer("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := tlsConfigFor(connection)
			refuseKind(t, err, KindTLS)
			if strings.Contains(err.Error(), "AAAA") {
				t.Errorf("the refusal quotes the material: %v", err)
			}
		})
	}
}

func TestClientOptionsErrorsCarryNoCredential(t *testing.T) {
	t.Parallel()
	const canary = "options-canary-password-42"
	connection := connections.Connection{
		SecurityProtocol: "SASL_SSL", SASLMechanism: "PLAIN", SASLUsername: "svc",
		SASLPassword:     secretPointer(canary),
		TLSCACertificate: "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		BootstrapServers: []string{"broker:9093"},
	}
	_, err := clientOptions(connection)
	refuseKind(t, err, KindTLS)
	if strings.Contains(err.Error(), canary) {
		t.Errorf("the refusal carries the password: %v", err)
	}
	var target *Error
	if !errors.As(err, &target) || target.Kind != KindTLS {
		t.Errorf("err = %v, want a tls *Error", err)
	}
}
