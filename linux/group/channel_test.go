package group

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestMain(m *testing.M) {
	// The test executable is also the fresh child launched by openNode.
	if len(os.Args) == 5 && os.Args[1] == "control" && os.Args[2] == "_group-serve" && os.Args[3] == "--profile" {
		scope, err := protocol.GetScope(os.Args[4], "")
		if err != nil || os.Getenv("OMPI_TEST_GROUP_PRIVATE_ENV") != "" || Serve(scope) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestControlServiceConcurrentEnrollmentUsesOnePersistentPrivateRoute(t *testing.T) {
	scope := isolatedGroupScope(t)
	cleanupControlService(t, scope)
	const clients = 6
	type startupResult struct {
		node *node
		err  error
	}
	ready := make(chan struct{})
	results := make(chan startupResult, clients)

	for range clients {
		go func() {
			<-ready
			current, err := openNode(scope, true)
			results <- startupResult{node: current, err: err}
		}()
	}
	close(ready)

	var identity Peer
	for range clients {
		result := <-results
		if result.err != nil || result.node == nil {
			t.Errorf("start control group: %v", result.err)
			continue
		}
		if identity == (Peer{}) {
			identity = result.node.self
		}
		if result.node.self != identity {
			t.Errorf("concurrent startup returned different identities: %v and %v", identity, result.node.self)
		}
	}
	if t.Failed() {
		return
	}
	if !strings.HasPrefix(identity.Address, "127.0.0.1:") {
		t.Fatalf("expected a loopback-only route, got %s", identity.Address)
	}
	if err := Stop(scope); err != nil {
		t.Fatal(err)
	}

	// A service replacement cannot silently pick a new route when its port is occupied.
	occupant, err := net.Listen("tcp", identity.Address)
	if err != nil {
		t.Fatalf("stopped service still holds the route: %v", err)
	}
	defer occupant.Close()
	if _, err := openNode(scope, false); err == nil {
		t.Fatal("startup succeeded with the persistent route occupied")
	}
	_ = occupant.Close()

	t.Setenv("OMPI_CONTROL_ADDRESS", "0.0.0.0")
	restarted, err := openNode(scope, false)
	if err != nil || restarted == nil {
		t.Fatalf("restart existing service: %v", err)
	}
	if restarted.self != identity {
		t.Fatalf("restart changed identity or route: was %v, now %v", identity, restarted.self)
	}
	if _, err := restarted.callRemote(identity, request{Action: servicePing}); err != nil {
		t.Fatalf("restarted service was not ready: %v", err)
	}
}

func TestControlServiceFailedChildReadinessReleasesTheBoundRoute(t *testing.T) {
	scope := isolatedGroupScope(t)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := openServiceLock(directory, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if acquired, err := tryServiceLock(lock); err != nil || !acquired {
		t.Fatalf("lock control group scope: %v", err)
	}
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().String()

	// The fresh child must reject inherited descriptors without a persisted identity.
	if err := launchService(scope, lock, listener); err == nil {
		t.Fatal("child claimed to be ready without a scoped identity")
	}
	replacement, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatalf("failed child still held %s: %v", address, err)
	}
	defer replacement.Close()
}

func TestControlServiceScopeShutdownLeavesAnotherProfileRunning(t *testing.T) {
	firstScope := isolatedGroupScope(t)
	secondScope, err := protocol.GetScope("other", "")
	if err != nil {
		t.Fatal(err)
	}
	first := startTestControlService(t, firstScope)
	second := startTestControlService(t, secondScope)

	if err := Stop(firstScope); err != nil {
		t.Fatal(err)
	}
	if _, err := first.callRemote(first.self, request{Action: servicePing}); err == nil {
		t.Fatal("stopped profile still accepts requests")
	}
	if _, err := second.callRemote(second.self, request{Action: servicePing}); err != nil {
		t.Fatalf("stopping another scope affected this service: %v", err)
	}
}

func TestControlServiceReplacesLegacyDaemonWithoutChangingIdentity(t *testing.T) {
	scope := isolatedGroupScope(t)
	cleanupControlService(t, scope)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	legacy, err := newIdentity(scope, directory, listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.saveIdentity(); err != nil {
		t.Fatal(err)
	}
	roster := Roster{Revision: nonce(), Members: []Peer{legacy.self}}
	writeLegacyGroup(t, legacy, legacyState{Home: legacy.self, Roster: roster})
	lock, err := openServiceLock(directory, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if acquired, err := tryServiceLock(lock); err != nil || !acquired {
		t.Fatalf("lock legacy service: %v", err)
	}
	config, err := legacy.tlsConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.NextProtos = []string{legacyGroupALPN}

	closed := make(chan error, 1)
	go func() {
		err := legacy.serve(tls.NewListener(listener, config))
		_ = lock.Close()
		closed <- err
	}()
	if _, err := legacy.callRemote(legacy.self, request{Action: migrationRoster}); err == nil {
		t.Fatal("current migration request reached the legacy daemon")
	}

	type startupResult struct {
		node *node
		err  error
	}
	started := make(chan startupResult, 2)
	for range cap(started) {
		go func() {
			current, err := openNode(scope, false)
			started <- startupResult{node: current, err: err}
		}()
	}
	for range cap(started) {
		result := <-started
		if result.err != nil || result.node == nil {
			t.Errorf("opening the replacement: %v", result.err)
			continue
		}
		current := result.node
		saved, err := current.load()
		if err != nil || current.self != legacy.self || !sameRoster(saved.Roster, roster) {
			t.Errorf("upgrade changed the identity or roster: %+v, %v", saved.Roster, err)
		}
	}
	if t.Failed() {
		return
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.callRemote(legacy.self, request{Action: servicePing}); err != nil {
		t.Fatalf("upgrade probe stopped the replacement: %v", err)
	}
}

func TestControlServiceRefusesLegacyGroupRequestsButAnswersSelfPing(t *testing.T) {
	current := startTestControlService(t, isolatedGroupScope(t))
	config, err := current.channelTLSConfig(current.self.Key, true)
	if err != nil {
		t.Fatal(err)
	}
	config.NextProtos = []string{legacyGroupALPN}
	dialer := net.Dialer{Timeout: time.Second}

	for _, action := range []string{servicePing, "roster", migrationRoster} {
		connection, err := tls.DialWithDialer(&dialer, "tcp", current.self.Address, config)
		if err != nil {
			t.Fatal(err)
		}
		if err := connection.SetDeadline(time.Now().Add(time.Second)); err != nil {
			_ = connection.Close()
			t.Fatal(err)
		}
		_, err = exchangeRPC(connection, request{Action: action})
		_ = connection.Close()
		if action == servicePing {
			if err != nil {
				t.Fatalf("legacy self ping failed: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "requires an upgraded client") {
			t.Fatalf("legacy %s was not rejected as incompatible: %v", action, err)
		}
	}
}

func TestControlChannelRejectsSubstitutedServerKey(t *testing.T) {
	current := startTestControlService(t, isolatedGroupScope(t))
	stranger := foreignControlIdentity(t, current.self.Address)

	_, err := current.callRemote(stranger.self, request{Action: serviceShutdown})
	if err == nil || !strings.Contains(err.Error(), "does not match the pin") {
		t.Fatalf("expected a pin mismatch, got %v", err)
	}
	if _, err := current.callRemote(current.self, request{Action: servicePing}); err != nil {
		t.Fatalf("the unpinned request reached the service: %v", err)
	}
}

func TestControlServiceShutdownRevalidatesAuthenticatedCaller(t *testing.T) {
	current := startTestControlService(t, isolatedGroupScope(t))
	stranger := foreignControlIdentity(t, current.self.Address)

	_, err := stranger.callRemote(current.self, request{Action: serviceShutdown})
	if err == nil || !strings.Contains(err.Error(), "requires the local identity") {
		t.Fatalf("expected foreign identity refusal, got %v", err)
	}

	config, err := current.tlsConfig(current.self.Key)
	if err != nil {
		t.Fatal(err)
	}
	config.Certificates = nil
	connection, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", current.self.Address, config)
	if err == nil {
		defer connection.Close()
		if err := connection.SetDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := writeRPC(connection, request{Action: serviceShutdown}); err == nil {
			var result channelReply
			if err := readRPC(connection, &result); err == nil {
				t.Fatalf("unauthenticated client received an application reply: %+v", result)
			}
		}
	}
	if _, err := current.callRemote(current.self, request{Action: servicePing}); err != nil {
		t.Fatalf("unauthorized clients stopped the service: %v", err)
	}
}

func TestControlChannelDoesNotDispatchASecondRequestOnOneConnection(t *testing.T) {
	current := startTestControlService(t, isolatedGroupScope(t))
	config, err := current.tlsConfig(current.self.Key)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", current.self.Address, config)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	var pipelined bytes.Buffer
	for _, action := range []string{servicePing, serviceShutdown} {
		if err := writeRPC(&pipelined, request{Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := connection.Write(pipelined.Bytes()); err != nil {
		t.Fatal(err)
	}
	var result channelReply
	if err := readRPC(connection, &result); err != nil || result.Error != "" {
		t.Fatalf("first request failed: %v %s", err, result.Error)
	}
	if err := readRPC(connection, &result); !errors.Is(err, io.EOF) {
		t.Fatalf("expected the connection to close after the first reply, got %v", err)
	}
	if _, err := current.callRemote(current.self, request{Action: servicePing}); err != nil {
		t.Fatalf("second request was dispatched: %v", err)
	}
}

func isolatedGroupScope(t *testing.T) protocol.Scope {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CONFIG_DIR", ".omp")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("OMPI_CONTROL_ADDRESS", "")
	t.Setenv("OMPI_TEST_GROUP_PRIVATE_ENV", "not inherited")
	scope, err := protocol.GetScope("default", "")
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func startTestControlService(t *testing.T, scope protocol.Scope) *node {
	t.Helper()
	cleanupControlService(t, scope)
	current, err := openNode(scope, true)
	if err != nil || current == nil {
		t.Fatalf("start control group: %v", err)
	}
	return current
}

func cleanupControlService(t *testing.T, scope protocol.Scope) {
	t.Helper()
	t.Cleanup(func() {
		if err := Stop(scope); err != nil {
			t.Errorf("stop control group: %v", err)
		}
	})
}

func foreignControlIdentity(t *testing.T, address string) *node {
	t.Helper()
	stranger, err := newIdentity(protocol.Scope{}, "", address)
	if err != nil {
		t.Fatal(err)
	}
	return stranger
}
