package group

import (
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestParseJoinTarget(t *testing.T) {
	for _, value := range []string{"alice@localhost", "build-user@node.example", "alice@100.64.1.2", "alice@fd00::1234"} {
		t.Run(value, func(t *testing.T) {
			if _, err := parseJoinTarget(value); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, value := range []string{"localhost", "@host", "alice@", "alice@bob@host", "-alice@host", "alice@-host", "alice@host:22", "alice@[::1]", "alice@fe80::1%eth0", "alice@host/path", " alice@host", "alice@host\n"} {
		t.Run(value, func(t *testing.T) {
			if _, err := parseJoinTarget(value); err == nil {
				t.Fatal("accepted an ambiguous or invalid target")
			}
		})
	}
}

type waitingJoinDialog struct {
	Dialog
	waiting chan struct{}
}

func (dialog waitingJoinDialog) Waiting(string) error {
	close(dialog.waiting)
	return nil
}

func TestLocalJoinAssignsFirstRoleAndExchangesBytes(t *testing.T) {
	uid := uint32(os.Geteuid())
	deadline := time.Now().Add(2 * time.Second)
	dialog := waitingJoinDialog{waiting: make(chan struct{})}
	type result struct {
		conn  *net.UnixConn
		first bool
		err   error
	}
	accepted := make(chan result, 1)
	go func() {
		conn, first, err := localRendezvous(uid, uid, dialog, deadline)
		accepted <- result{conn: conn, first: first, err: err}
	}()
	select {
	case <-dialog.waiting:
	case failed := <-accepted:
		t.Fatalf("first join did not wait: %v", failed.err)
	case <-time.After(2 * time.Second):
		t.Fatal("first join did not report that it was waiting")
	}

	second, first, err := localRendezvous(uid, uid, nil, deadline)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if first {
		t.Fatal("second join claimed to be first")
	}
	left := <-accepted
	if left.err != nil {
		t.Fatal(left.err)
	}
	defer left.conn.Close()
	if !left.first {
		t.Fatal("the waiting join did not claim first role")
	}
	for _, pair := range [][2]*net.UnixConn{{left.conn, second}, {second, left.conn}} {
		for _, conn := range pair {
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pair[0].Write([]byte("join")); err != nil {
			t.Fatal(err)
		}
		var got [4]byte
		if _, err := io.ReadFull(pair[1], got[:]); err != nil || string(got[:]) != "join" {
			t.Fatalf("read %q: %v", got, err)
		}
	}
}

func TestLocalJoinExpiryReleasesWaitingSocket(t *testing.T) {
	uid := uint32(os.Geteuid())
	dialog := waitingJoinDialog{waiting: make(chan struct{})}
	conn, _, err := localRendezvous(uid, uid, dialog, time.Now().Add(20*time.Millisecond))
	if conn != nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expired join returned %v, %v", conn, err)
	}
	address := joinSocket("local", uid, strconv.FormatUint(uint64(uid), 10))
	conn, err = dialJoinSocket(address, uid, time.Now().Add(time.Second))
	if conn != nil || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("expired socket remains accessible: %v, %v", conn, err)
	}
}

func TestJoinSocketRefusesUnexpectedOwner(t *testing.T) {
	uid := uint32(os.Geteuid())
	address := joinSocket(t.Name(), uid, strconv.Itoa(os.Getpid()))
	listener, err := net.ListenUnix("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	conn, err := dialJoinSocket(address, uid+1, time.Now().Add(time.Second))
	if conn != nil || err == nil {
		t.Fatalf("unexpected UID was accepted: %v, %v", conn, err)
	}
}
