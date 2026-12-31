package group

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const joinWait = 15 * time.Minute

var (
	joinLogin     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,62}\$?$`)
	joinHostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

type joinTarget struct {
	login, host string
}

func parseJoinTarget(value string) (joinTarget, error) {
	login, host, found := strings.Cut(value, "@")
	invalid := errors.New("group join target must be an unambiguous USER@HOST")
	if !found || !joinLogin.MatchString(login) || len(host) > 253 {
		return joinTarget{}, invalid
	}
	if address, err := netip.ParseAddr(host); err != nil || address.Zone() != "" {
		for _, label := range strings.Split(host, ".") {
			if !joinHostLabel.MatchString(label) {
				return joinTarget{}, invalid
			}
		}
	}
	return joinTarget{login: login, host: host}, nil
}

func rendezvous(target joinTarget, self Peer, ui Dialog) (net.Conn, bool, Peer, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, false, Peer{}, err
	}
	deadline := time.Now().Add(joinWait)
	if target.host != hostname && target.host != "localhost" {
		return remoteRendezvous(target, self, ui, deadline)
	}
	account, err := user.Lookup(target.login)
	if err != nil {
		return nil, false, Peer{}, fmt.Errorf("look up local group join account: %w", err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		return nil, false, Peer{}, fmt.Errorf("invalid UID for local group join account: %w", err)
	}
	conn, first, err := localRendezvous(uint32(os.Geteuid()), uint32(uid), ui, deadline)
	if err != nil {
		return nil, false, Peer{}, err
	}
	return conn, first, Peer{}, nil
}

func localRendezvous(ownUID, targetUID uint32, ui Dialog, deadline time.Time) (*net.UnixConn, bool, error) {
	low, high := min(ownUID, targetUID), max(ownUID, targetUID)
	address := joinSocket("local", low, strconv.FormatUint(uint64(high), 10))
	conn, err := dialJoinSocket(address, targetUID, deadline)
	if err == nil {
		return conn, false, nil
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, false, err
	}
	listener, err := net.ListenUnix("unix", address)
	if errors.Is(err, syscall.EADDRINUSE) {
		conn, err := dialJoinSocket(address, targetUID, deadline)
		return conn, false, err
	}
	if err != nil {
		return nil, false, err
	}
	defer listener.Close()
	if err := ui.Waiting("Waiting up to 15 minutes. Run join on the other account, then return here to approve."); err != nil {
		return nil, false, err
	}
	conn, err = acceptJoinSocket(listener, targetUID, deadline)
	return conn, true, err
}

func joinSocket(kind string, uid uint32, pair string) *net.UnixAddr {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", kind, uid, pair)))
	return &net.UnixAddr{Name: fmt.Sprintf("@ompi-group-join-%x", digest), Net: "unix"}
}

func dialJoinSocket(address *net.UnixAddr, uid uint32, deadline time.Time) (*net.UnixConn, error) {
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(context.Background(), "unix", address.Name)
	if err != nil {
		return nil, err
	}
	unix := conn.(*net.UnixConn)
	if err := requireJoinUID(unix, uid); err != nil {
		unix.Close()
		return nil, err
	}
	return unix, nil
}

func acceptJoinSocket(listener *net.UnixListener, uid uint32, deadline time.Time) (*net.UnixConn, error) {
	if err := listener.SetDeadline(deadline); err != nil {
		return nil, err
	}
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if requireJoinUID(conn, uid) == nil {
			return conn, nil
		}
		conn.Close()
	}
}

func requireJoinUID(conn *net.UnixConn, uid uint32) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *syscall.Ucred
	var credentialErr error
	if err := raw.Control(func(fd uintptr) {
		peer, credentialErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if credentialErr != nil {
		return credentialErr
	}
	if peer.Uid != uid {
		return errors.New("group join socket belongs to an unexpected account")
	}
	return nil
}
