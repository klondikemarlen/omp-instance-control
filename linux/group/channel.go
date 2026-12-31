package group

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const (
	groupALPN           = "ompi-control/3"
	unnamedGroupALPN    = "ompi-control/2"
	legacyGroupALPN     = "ompi-control/1"
	groupChildScopeEnv  = "OMPI_CONTROL_CHILD_SCOPE"
	serviceLockFilename = "service.lock"
	servicePing         = "_ping"
	serviceShutdown     = "_shutdown"
	serviceReady        = 1
	startupTimeout      = 5 * time.Second
	startupInterval     = 25 * time.Millisecond
	probeTimeout        = 250 * time.Millisecond
	rpcTimeout          = 12 * time.Second
	liveRPCTimeout      = 40 * time.Second
	maxRPCBytes         = 4 * 1024 * 1024
	maxRPCConnections   = 64
)

type channelReply struct {
	Reply reply
	Error string
}

func openNode(scope protocol.Scope, create bool) (*node, error) {
	directory, err := identityDirectory(scope, create)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	current, err := readIdentity(scope, directory)
	if err != nil || (!create && current == nil) {
		return current, err
	}

	lock, err := openServiceLock(directory, true)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	deadline := time.Now().Add(startupTimeout)
	retiring := false

	for {
		acquired, err := tryServiceLock(lock)
		if err != nil {
			return nil, err
		}
		if acquired {
			return startService(scope, directory, lock, create)
		}

		// A concurrent initializer may only just have persisted the identity.
		if current == nil {
			current, err = readIdentity(scope, directory)
			if err != nil {
				return nil, err
			}
		}
		if current != nil {
			probeDeadline := time.Now().Add(probeTimeout)
			if deadline.Before(probeDeadline) {
				probeDeadline = deadline
			}
			ready, err := current.probeService(probeDeadline)
			if ready {
				if err := current.requireGroupState(); err != nil {
					return nil, err
				}
				current.local, err = linux.NewTransport(scope)
				return current, err
			}
			if err == nil && !retiring {
				// The retiring service may still be draining an acknowledged request.
				deadline = time.Now().Add(liveRPCTimeout)
				retiring = true
			}
		}
		if !time.Now().Before(deadline) {
			return nil, errors.New("control group service did not become ready")
		}
		time.Sleep(startupInterval)
	}
}

func startService(scope protocol.Scope, directory string, lock *os.File, create bool) (*node, error) {
	current, err := readIdentity(scope, directory)
	if err != nil || (!create && current == nil) {
		return current, err
	}
	address := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 0)
	if current != nil {
		if err := current.requireGroupState(); err != nil {
			return nil, err
		}
		address = netip.MustParseAddrPort(current.self.Address)
	} else if configuredAddress := os.Getenv("OMPI_CONTROL_ADDRESS"); configuredAddress != "" {
		ip, err := netip.ParseAddr(configuredAddress)
		if err != nil || !privateAddress(ip) {
			return nil, errors.New("OMPI_CONTROL_ADDRESS must be a literal loopback or private IP address")
		}
		address = netip.AddrPortFrom(ip, 0)
	}

	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(address))
	if err != nil {
		return nil, fmt.Errorf("bind control group service: %w", err)
	}
	defer listener.Close()

	if current == nil {
		current, err = newIdentity(scope, directory, listener.Addr().String())
		if err != nil {
			return nil, err
		}
		if err := current.saveIdentity(); err != nil {
			return nil, err
		}
		if err := current.save(current.standalone()); err != nil {
			return nil, err
		}
	}
	if err := current.sealMigration(); err != nil {
		return nil, err
	}
	current.local, err = linux.NewTransport(scope)
	if err != nil {
		return nil, err
	}
	if err := launchService(scope, lock, listener); err != nil {
		return nil, err
	}
	return current, nil
}

func launchService(scope protocol.Scope, lock *os.File, listener *net.TCPListener) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	listenerFile, err := listener.File()
	if err != nil {
		return err
	}
	defer listenerFile.Close()
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer readyRead.Close()
	defer readyWrite.Close()
	if err := readyRead.SetReadDeadline(time.Now().Add(startupTimeout)); err != nil {
		return err
	}

	command := exec.Command(executable, "control", "_group-serve", "--profile", scope.Profile)
	command.Dir = "/"
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Env = []string{
		"HOME=" + os.Getenv("HOME"),
		"XDG_RUNTIME_DIR=" + os.Getenv("XDG_RUNTIME_DIR"),
		"PI_CONFIG_DIR=" + scope.ConfigRoot,
		"PI_CODING_AGENT_DIR=" + scope.AgentDir,
		groupChildScopeEnv + "=" + scope.ID,
	}
	// Keep the exact bound address and the locked open file description across exec.
	command.ExtraFiles = []*os.File{lock, listenerFile, readyWrite}
	if err := command.Start(); err != nil {
		return err
	}
	_ = readyWrite.Close()
	_ = listenerFile.Close()
	_ = listener.Close()

	var signal [1]byte
	if _, err := io.ReadFull(readyRead, signal[:]); err != nil || signal[0] != serviceReady {
		_ = command.Process.Kill()
		_ = command.Wait()
		return errors.New("control group service exited or timed out before readiness")
	}
	go func() { _ = command.Wait() }()
	return nil
}

// Serve runs the detached control service on descriptors inherited from its scoped launcher.
func Serve(scope protocol.Scope) error {
	if os.Getenv(groupChildScopeEnv) != scope.ID || scope.ID == "" {
		return errors.New("control group service requires a scoped launcher")
	}
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	syscall.CloseOnExec(5)
	lock := os.NewFile(3, "control group lock")
	listenerFile := os.NewFile(4, "control group listener")
	ready := os.NewFile(5, "control group readiness")
	defer lock.Close()
	defer listenerFile.Close()
	defer ready.Close()

	current, err := readNode(scope)
	if err != nil {
		return err
	}
	if current == nil {
		return errors.New("control group identity is not initialized")
	}
	lockInfo, err := lock.Stat()
	if err != nil {
		return err
	}
	pathInfo, err := os.Lstat(filepath.Join(current.dir, serviceLockFilename))
	if err != nil || !os.SameFile(lockInfo, pathInfo) || !privateServiceLock(lockInfo) {
		return errors.New("invalid inherited control group service lock")
	}
	if acquired, err := tryServiceLock(lock); err != nil || !acquired {
		return errors.New("could not retain control group service lock")
	}

	listener, err := net.FileListener(listenerFile)
	if err != nil {
		return err
	}
	_ = listenerFile.Close()
	defer listener.Close()
	if _, ok := listener.(*net.TCPListener); !ok || listener.Addr().String() != current.self.Address {
		return errors.New("control group listener does not match the scoped route")
	}
	current.local, err = linux.NewTransport(scope)
	if err != nil {
		return err
	}
	config, err := current.tlsConfig("")
	if err != nil {
		return err
	}
	if _, err := ready.Write([]byte{serviceReady}); err != nil {
		return err
	}
	_ = ready.Close()
	return current.serve(tls.NewListener(listener, config))
}

// Stop ends an already-running daemon for exactly this scope, without initializing or starting it.
func Stop(scope protocol.Scope) error {
	directory, err := identityDirectory(scope, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := readIdentity(scope, directory)
	if err != nil || current == nil {
		return err
	}
	lock, err := openServiceLock(directory, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	acquired, err := tryServiceLock(lock)
	if err != nil || acquired {
		return err
	}

	deadline := time.Now().Add(rpcTimeout)
	connection, err := current.connect(current.self, deadline, true)
	if err != nil {
		return err
	}
	_, err = exchangeRPC(connection, request{Action: serviceShutdown})
	connection.Close()
	if err != nil {
		return err
	}
	deadline = time.Now().Add(rpcTimeout)
	for {
		acquired, err := tryServiceLock(lock)
		if err != nil || acquired {
			return err
		}
		if !time.Now().Before(deadline) {
			return errors.New("control group service did not release the scope lock after shutdown")
		}
		time.Sleep(startupInterval)
	}
}

func openServiceLock(directory string, create bool) (*os.File, error) {
	flags := os.O_RDWR | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if create {
		flags |= os.O_CREATE
	}
	lock, err := os.OpenFile(filepath.Join(directory, serviceLockFilename), flags, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err != nil || !privateServiceLock(info) {
		_ = lock.Close()
		return nil, errors.New("unsafe control group service lock")
	}
	return lock, nil
}

func privateServiceLock(info os.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0 && owner.Uid == uint32(os.Getuid()) && owner.Nlink == 1
}

func tryServiceLock(lock *os.File) (bool, error) {
	err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func (n *node) call(to Peer, request request) (reply, error) {
	if to == n.self {
		return n.handle(n.self.Key, request)
	}
	return n.callRemote(to, request)
}

func (n *node) callRemote(to Peer, request request) (reply, error) {
	timeout := rpcTimeout
	if request.Action == "live" {
		timeout = liveRPCTimeout
	}
	connection, err := n.connect(to, time.Now().Add(timeout), false)
	if err != nil {
		return reply{}, err
	}
	defer connection.Close()
	return exchangeRPC(connection, request)
}

func (n *node) probeService(deadline time.Time) (bool, error) {
	connection, err := n.connect(n.self, deadline, true)
	if err != nil {
		return false, err
	}
	defer connection.Close()

	// Pick the action on the same connection that identified the protocol.
	// A separate shutdown connection could land on another launcher's replacement.
	if connection.ConnectionState().NegotiatedProtocol != groupALPN {
		_, err := exchangeRPC(connection, request{Action: serviceShutdown})
		return false, err
	}
	_, err = exchangeRPC(connection, request{Action: servicePing})
	return err == nil, err
}

func (n *node) connect(to Peer, deadline time.Time, allowLegacy bool) (*tls.Conn, error) {
	if !validPeer(to) {
		return nil, errors.New("invalid control group peer")
	}
	config, err := n.channelTLSConfig(to.Key, allowLegacy)
	if err != nil {
		return nil, err
	}
	dialer := tls.Dialer{Config: config}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	connection, err := dialer.DialContext(ctx, "tcp", to.Address)
	if err != nil {
		return nil, fmt.Errorf("connect to control group peer: %w", err)
	}
	if err := connection.SetDeadline(deadline); err != nil {
		connection.Close()
		return nil, err
	}
	return connection.(*tls.Conn), nil
}

func exchangeRPC(connection *tls.Conn, request request) (reply, error) {
	if err := writeRPC(connection, request); err != nil {
		return reply{}, err
	}

	var result channelReply
	if err := readRPC(connection, &result); err != nil {
		return reply{}, err
	}
	if result.Error != "" {
		return result.Reply, errors.New(result.Error)
	}
	return result.Reply, nil
}

func (n *node) serve(listener net.Listener) error {
	var active sync.WaitGroup
	defer func() {
		_ = listener.Close()
		active.Wait()
	}()
	capacity := make(chan struct{}, maxRPCConnections)

	for {
		connection, err := listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case capacity <- struct{}{}:
			active.Go(func() {
				defer func() { <-capacity }()
				n.serveConnection(connection.(*tls.Conn), listener)
			})
		default:
			_ = connection.Close()
		}
	}
}

func (n *node) serveConnection(connection *tls.Conn, listener net.Listener) {
	defer connection.Close()
	deadline := time.Now().Add(rpcTimeout)
	if err := connection.SetDeadline(deadline); err != nil {
		return
	}
	if err := connection.Handshake(); err != nil {
		return
	}
	identity := connection.ConnectionState()
	caller, err := tlsPeerKey(identity)
	if err != nil {
		return
	}
	var request request
	if err := readRPC(connection, &request); err != nil {
		return
	}
	if request.Action == "live" {
		if err := connection.SetWriteDeadline(deadline.Add(liveRPCTimeout - rpcTimeout)); err != nil {
			return
		}
	}

	var result channelReply
	switch request.Action {
	case servicePing, serviceShutdown:
		if caller != n.self.Key {
			result.Error = "control group service action requires the local identity"
		} else if request.Action == serviceShutdown {
			_ = listener.Close()
		}
	default:
		if identity.NegotiatedProtocol == legacyGroupALPN {
			result.Error = "control group request requires an upgraded client"
			break
		}
		response, err := n.handle(caller, request)
		result.Reply = response
		if err != nil {
			result.Error = err.Error()
		}
	}
	_ = writeRPC(connection, result)
}

func (n *node) tlsConfig(expectedKey string) (*tls.Config, error) {
	return n.channelTLSConfig(expectedKey, expectedKey == "")
}

func (n *node) channelTLSConfig(expectedKey string, allowLegacy bool) (*tls.Config, error) {
	n.tlsOnce.Do(func() {
		if len(n.key) != ed25519.PrivateKeySize {
			n.tlsErr = errors.New("invalid control group private key")
			return
		}
		// The certificate carries no host or profile identity. Trust is exclusively in the pinned key.
		certificate := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			NotBefore:    time.Unix(0, 0),
			NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, n.key.Public(), n.key)
		if err != nil {
			n.tlsErr = err
			return
		}
		n.tlsCert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: n.key}
	})
	if n.tlsErr != nil {
		return nil, n.tlsErr
	}

	// Older equal-member services still work as peers. Only a local probe
	// replaces them so the requesting account can render names immediately.
	protocols := []string{groupALPN, unnamedGroupALPN}
	if allowLegacy {
		protocols = append(protocols, legacyGroupALPN)
	}
	config := &tls.Config{
		MinVersion:             tls.VersionTLS13,
		MaxVersion:             tls.VersionTLS13,
		NextProtos:             protocols,
		Certificates:           []tls.Certificate{n.tlsCert},
		SessionTicketsDisabled: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if state.NegotiatedProtocol == legacyGroupALPN && !allowLegacy {
				return errors.New("control group requires an upgraded peer")
			}
			key, err := tlsPeerKey(state)
			if err != nil {
				return err
			}
			if expectedKey != "" && key != expectedKey {
				return errors.New("control group peer key does not match the pin")
			}
			return nil
		},
	}
	if expectedKey == "" {
		// An unknown key may establish TLS for pairing, but gains no authority until n.handle authorizes it.
		config.ClientAuth = tls.RequireAnyClientCert
	} else {
		// Go's hostname/CA verification is replaced by mandatory Ed25519 key pinning above.
		config.InsecureSkipVerify = true
	}
	return config, nil
}

func tlsPeerKey(state tls.ConnectionState) (string, error) {
	switch state.NegotiatedProtocol {
	case groupALPN, unnamedGroupALPN, legacyGroupALPN:
	default:
		return "", errors.New("invalid control group TLS identity or protocol")
	}
	if len(state.PeerCertificates) != 1 {
		return "", errors.New("invalid control group TLS identity or protocol")
	}
	publicKey, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok || len(publicKey) != ed25519.PublicKeySize {
		return "", errors.New("control group TLS identity requires an Ed25519 key")
	}
	return hex.EncodeToString(publicKey), nil
}

func writeRPC(writer io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return errors.New("cannot encode control group message")
	}
	if len(body) > maxRPCBytes {
		return errors.New("control group message exceeds the size limit")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	if _, err := writer.Write(header[:]); err != nil {
		return err
	}
	_, err = writer.Write(body)
	return err
}

func readRPC(reader io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > maxRPCBytes {
		return errors.New("invalid control group message size")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(reader, body); err != nil {
		return err
	}
	if body[0] != '{' || json.Unmarshal(body, value) != nil {
		return errors.New("invalid control group message")
	}
	return nil
}
