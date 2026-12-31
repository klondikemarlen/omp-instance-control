package group

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
	"time"
)

const (
	introduceOffer = "offer"
	introduceRead  = "read"
)

type introduction struct {
	Mode, Login string
	Peer        Peer
}

type introductionReady struct {
	Ready bool
}

func remoteRendezvous(target joinTarget, self Peer, ui Dialog, deadline time.Time) (net.Conn, bool, Peer, error) {
	uid := uint32(os.Geteuid())
	account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return nil, false, Peer{}, fmt.Errorf("look up own group join account: %w", err)
	}
	if !joinLogin.MatchString(account.Username) {
		return nil, false, Peer{}, errors.New("own account name is not supported for group join")
	}

	conn, err := dialJoinSocket(joinSocket("offer", uid, target.login), uid, deadline)
	if err == nil {
		return finishRemoteJoin(conn, target, account.Username, self, deadline)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, false, Peer{}, err
	}

	guard, err := reserveRemoteJoin(uid, target.login)
	if err != nil {
		return nil, false, Peer{}, err
	}
	defer guard.Close()
	reverse, err := net.ListenUnix("unix", joinSocket("read", uid, target.login))
	if err != nil {
		return nil, false, Peer{}, err
	}
	defer reverse.Close()
	go serveJoinPeer(reverse, uid, self, deadline)

	connSSH, err := openIntroduction(target, introduction{Mode: introduceOffer, Login: account.Username, Peer: self}, deadline)
	if err != nil {
		return nil, false, Peer{}, err
	}
	peer, err := awaitRemoteJoin(connSSH, ui)
	if err != nil {
		connSSH.Close()
		return nil, false, Peer{}, err
	}
	if err := connSSH.SetDeadline(time.Time{}); err != nil {
		connSSH.Close()
		return nil, false, Peer{}, err
	}
	return connSSH, true, peer, nil
}

func awaitRemoteJoin(conn net.Conn, ui Dialog) (Peer, error) {
	var status introductionReady
	if err := readRPC(conn, &status); err != nil {
		return Peer{}, fmt.Errorf("start group join over SSH: %w", err)
	}
	if !status.Ready {
		return Peer{}, errors.New("remote group join listener is not ready")
	}
	if err := ui.Waiting("Waiting up to 15 minutes. Run join on the other account, then return here to approve."); err != nil {
		return Peer{}, err
	}
	return readJoinPeer(conn)
}

func finishRemoteJoin(conn *net.UnixConn, target joinTarget, ownLogin string, self Peer, deadline time.Time) (net.Conn, bool, Peer, error) {
	peer, err := verifyRemoteJoin(conn, target, ownLogin, self, deadline)
	if err != nil {
		conn.Close()
		return nil, false, Peer{}, err
	}
	return conn, false, peer, nil
}

func verifyRemoteJoin(conn net.Conn, target joinTarget, ownLogin string, self Peer, deadline time.Time) (Peer, error) {
	if err := conn.SetDeadline(deadline); err != nil {
		return Peer{}, err
	}
	forward, err := readJoinPeer(conn)
	if err != nil {
		return Peer{}, err
	}
	reverse, err := openIntroduction(target, introduction{Mode: introduceRead, Login: ownLogin}, deadline)
	if err != nil {
		return Peer{}, err
	}
	defer reverse.Close()
	verified, err := readJoinPeer(reverse)
	if err != nil {
		return Peer{}, fmt.Errorf("verify group join over reverse SSH: %w", err)
	}
	if forward != verified {
		return Peer{}, errors.New("reverse SSH did not reach the waiting group join identity")
	}
	if err := writeRPC(conn, self); err != nil {
		return Peer{}, err
	}
	return verified, conn.SetDeadline(time.Time{})
}

func reserveRemoteJoin(uid uint32, login string) (*net.UnixListener, error) {
	listener, err := net.ListenUnix("unix", joinSocket("pending", uid, login))
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, errors.New("another group join with this account name is already pending")
	}
	return listener, err
}

func serveJoinPeer(listener *net.UnixListener, uid uint32, self Peer, deadline time.Time) {
	for {
		conn, err := acceptJoinSocket(listener, uid, deadline)
		if err != nil {
			return
		}
		if conn.SetWriteDeadline(minJoinDeadline(deadline)) == nil {
			_ = writeRPC(conn, self)
		}
		conn.Close()
	}
}

func minJoinDeadline(deadline time.Time) time.Time {
	short := time.Now().Add(5 * time.Second)
	if short.Before(deadline) {
		return short
	}
	return deadline
}

func readJoinPeer(reader io.Reader) (Peer, error) {
	var peer Peer
	if err := readRPC(reader, &peer); err != nil {
		return Peer{}, err
	}
	if !validPeer(peer) {
		return Peer{}, errors.New("invalid group join identity")
	}
	return peer, nil
}

// Introduce is a stdio helper launched under the requested account by SSH.
func Introduce() error {
	deadline := time.Now().Add(joinWait)
	request, err := readIntroduction()
	if err != nil {
		return err
	}
	if !joinLogin.MatchString(request.Login) {
		return errors.New("invalid group introduction account")
	}
	uid := uint32(os.Geteuid())
	switch request.Mode {
	case introduceOffer:
		if !validPeer(request.Peer) {
			return errors.New("invalid group introduction identity")
		}
		return offerJoin(uid, request, deadline)
	case introduceRead:
		conn, err := dialJoinSocket(joinSocket("read", uid, request.Login), uid, minJoinDeadline(deadline))
		if err != nil {
			return fmt.Errorf("find waiting group join: %w", err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(minJoinDeadline(deadline)); err != nil {
			return err
		}
		peer, err := readJoinPeer(conn)
		if err != nil {
			return err
		}
		return writeRPC(os.Stdout, peer)
	default:
		return errors.New("invalid group introduction mode")
	}
}

func readIntroduction() (introduction, error) {
	type result struct {
		request introduction
		err     error
	}
	received := make(chan result, 1)
	go func() {
		var input result
		input.err = readRPC(os.Stdin, &input.request)
		received <- input
	}()

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case input := <-received:
		return input.request, input.err
	case <-timer.C:
		return introduction{}, errors.New("group introduction request timed out")
	}
}

func offerJoin(uid uint32, request introduction, deadline time.Time) error {
	guard, err := reserveRemoteJoin(uid, request.Login)
	if err != nil {
		return err
	}
	defer guard.Close()
	listener, err := net.ListenUnix("unix", joinSocket("offer", uid, request.Login))
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := writeRPC(os.Stdout, introductionReady{Ready: true}); err != nil {
		return err
	}

	// Notice SSH disconnects while waiting without dropping the first stream byte.
	type inputByte struct {
		value [1]byte
		err   error
	}
	first := make(chan inputByte, 1)
	go func() {
		var input inputByte
		_, input.err = io.ReadFull(os.Stdin, input.value[:])
		if input.err != nil {
			listener.Close()
		}
		first <- input
	}()

	conn, err := acceptJoinSocket(listener, uid, deadline)
	if err != nil {
		return err
	}
	defer conn.Close()
	listener.Close()
	if err := conn.SetWriteDeadline(minJoinDeadline(deadline)); err != nil {
		return err
	}
	if err := writeRPC(conn, request.Peer); err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		return err
	}
	go func() {
		// The SSH initiator owns this rendezvous; its EOF ends the helper
		// even if the local participant is still at a confirmation prompt.
		defer conn.Close()
		input := <-first
		if input.err == nil {
			if _, err := conn.Write(input.value[:]); err == nil {
				_, _ = io.Copy(conn, os.Stdin)
			}
		}
	}()
	_, err = io.Copy(os.Stdout, conn)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func introductionCommand(target joinTarget) *exec.Cmd {
	return exec.Command("ssh", "-T", "-S", "none",
		"-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no",
		"-oPasswordAuthentication=no", "-oKbdInteractiveAuthentication=no",
		"-oClearAllForwardings=yes", "-oForwardAgent=no", "-oForwardX11=no",
		"-oPermitLocalCommand=no", "-oRemoteCommand=none", "-oSessionType=default",
		"-oStdinNull=no", "-oConnectTimeout=10",
		"-l", target.login, "--", target.host, "ompi control _group-introduce")
}

type introductionConn struct {
	net.Conn
	process *os.Process
	done    <-chan struct{}
}

func (conn *introductionConn) Close() error {
	err := conn.Conn.Close()
	if err == nil {
		go func() {
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-conn.done:
			case <-timer.C:
				_ = conn.process.Kill()
			}
		}()
	}
	return err
}

func openIntroduction(target joinTarget, request introduction, deadline time.Time) (net.Conn, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	local := os.NewFile(uintptr(fds[0]), "join-ssh-local")
	defer local.Close()
	child := os.NewFile(uintptr(fds[1]), "join-ssh-child")
	defer child.Close()
	stream, err := net.FileConn(local)
	if err != nil {
		return nil, err
	}
	if err := stream.SetDeadline(deadline); err != nil {
		stream.Close()
		return nil, err
	}

	command := introductionCommand(target)
	command.Stdin, command.Stdout, command.Stderr = child, child, os.Stderr
	if err := command.Start(); err != nil {
		stream.Close()
		return nil, fmt.Errorf("start group introduction SSH: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(done)
	}()
	conn := &introductionConn{Conn: stream, process: command.Process, done: done}
	if err := writeRPC(conn, request); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
