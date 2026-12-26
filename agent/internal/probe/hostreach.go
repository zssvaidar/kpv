package probe

import (
	"context"
	"net"
	"sync"
	"time"
)

// HostReachTimeout bounds the whole host-side attempt over every bootstrap
// address.
const HostReachTimeout = 3 * time.Second

// reachableFromHost answers whether one of the connection's stored bootstrap
// addresses accepts a TCP connection from the computer the agent runs on. It
// is asked only after the container reached none of them, so true means the
// broker is there for this computer but not for Docker's network: the usual
// case is a listener on the host's own loopback. It tries every address at
// the same time, stops at the first that connects or when ctx ends, closes
// every connection it made without writing a byte, and returns only after
// each attempt has. It never reaches an address a broker sent and logs
// nothing. true does not prove that the listener is a Kafka broker.
func reachableFromHost(ctx context.Context, addresses []string) bool {
	ctx, cancel := context.WithTimeout(ctx, HostReachTimeout)
	defer cancel()
	answers := make(chan bool, len(addresses))
	var attempts sync.WaitGroup
	var dialer net.Dialer
	for _, address := range addresses {
		attempts.Add(1)
		go func() {
			defer attempts.Done()
			connection, err := dialer.DialContext(ctx, "tcp", address)
			if err != nil {
				answers <- false
				return
			}
			_ = connection.Close()
			answers <- true
		}()
	}
	reached := false
	for range addresses {
		if <-answers {
			reached = true
			break
		}
	}
	// The first success ends the others; every attempt has returned and
	// closed what it opened before this does.
	cancel()
	attempts.Wait()
	return reached
}
