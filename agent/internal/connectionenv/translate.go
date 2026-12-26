package connectionenv

import (
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// NetworkMode is how the container reaches the network, in the words of the
// pipeline's runtimeConfiguration.networkMode.
type NetworkMode string

const (
	// NetworkDocker is an explicit bridge network: loopback inside the
	// container is the container, so a loopback address is translated.
	NetworkDocker NetworkMode = "docker"
	// NetworkHost shares the host's network, so nothing is translated.
	NetworkHost NetworkMode = "host"
)

// hostGateway is the name the generated compose.yaml gives the host in a
// bridge network (extra_hosts, internal/codegen/compose).
const hostGateway = "host.docker.internal"

// Translation is one bootstrap address written differently from how the
// connection holds it. An address is not a credential: a connection's
// summary shows it.
type Translation struct {
	BlockID string
	From    string
	To      string
}

// VariablesIn is Variables for a container in mode. In NetworkDocker each
// bootstrap server whose host is loopback is written as
// host.docker.internal with its port, and answered as a Translation; every
// other server, every other variable and every other mode is Variables'
// answer unchanged. The connection's own values are checked first, so what
// is refused does not depend on the mode.
func VariablesIn(mode NetworkMode, side runtimecontract.Side, connection connections.Connection) (map[string]secrets.Secret, []Translation, error) {
	set, err := Variables(side, connection)
	if err != nil || mode != NetworkDocker {
		return set, nil, err
	}
	servers := make([]string, 0, len(connection.BootstrapServers))
	var translations []Translation
	for _, server := range connection.BootstrapServers {
		to := throughTheGateway(server)
		if to != server {
			translations = append(translations, Translation{From: server, To: to})
		}
		servers = append(servers, to)
	}
	if len(translations) > 0 {
		names, _ := namesOf(side)
		set[names.bootstrapServers] = secrets.NewSecret(strings.Join(servers, ","))
	}
	return set, translations, nil
}

// throughTheGateway is server with a loopback host replaced, and any other
// server as it is. server has passed bootstrapServerPattern, so its last
// colon is the one before the port.
func throughTheGateway(server string) string {
	at := strings.LastIndex(server, ":")
	switch host := server[:at]; {
	case strings.EqualFold(host, "localhost"), host == "127.0.0.1", host == "[::1]":
		return hostGateway + server[at:]
	}
	return server
}
