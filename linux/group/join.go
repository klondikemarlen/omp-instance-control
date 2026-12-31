package group

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func Join(scope protocol.Scope, target string, ui Dialog) error {
	address, err := parseJoinTarget(target)
	if err != nil {
		return err
	}
	n, err := openNode(scope, true)
	if err != nil {
		return err
	}
	s, err := n.current()
	if err != nil {
		return err
	}
	stream, first, expected, err := rendezvous(address, n.self, ui)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := stream.SetDeadline(time.Now().Add(joinWait)); err != nil {
		return err
	}
	if err := n.joinStream(stream, first, expected, s, target, ui); err != nil {
		return fmt.Errorf("join with %s: %w", target, err)
	}
	return nil
}

// The account transport authenticates the public endpoints. Use the same
// TLS identity as live control to prove possession before sharing rosters.
func (n *node) joinStream(stream net.Conn, first bool, expected Peer, s state, target string, ui Dialog) error {
	var remote Peer
	if first {
		if err := writeRPC(stream, n.self); err != nil {
			return err
		}
	}
	if err := readRPC(stream, &remote); err != nil {
		return err
	}
	if !validPeer(remote) || expected != (Peer{}) && expected != remote || remote.Key == n.self.Key {
		return errors.New("unexpected profile")
	}
	if !first {
		if err := writeRPC(stream, n.self); err != nil {
			return err
		}
	}
	config, err := n.tlsConfig(remote.Key)
	if err != nil {
		return err
	}
	var channel *tls.Conn
	if first {
		config.ClientAuth = tls.RequireAnyClientCert
		channel = tls.Server(stream, config)
	} else {
		channel = tls.Client(stream, config)
	}
	if err := channel.Handshake(); err != nil {
		return err
	}
	// SSH can reach the account without a working private control route.
	// Check both directions before either profile can enter prepared state.
	dialer := net.Dialer{Timeout: rpcTimeout}
	route, err := tls.DialWithDialer(&dialer, "tcp", remote.Address, config)
	if err != nil {
		return fmt.Errorf("check the other profile's private control route: %w", err)
	}
	route.Close()
	var other Roster
	if first {
		if err := writeRPC(channel, s.Roster); err != nil {
			return err
		}
	}
	if err := readRPC(channel, &other); err != nil {
		return fmt.Errorf("cannot confirm membership: %w", err)
	}
	if !validRoster(other) || !slices.Contains(other.Members, remote) {
		return denied
	}
	if !first {
		if err := writeRPC(channel, s.Roster); err != nil {
			return err
		}
	}
	if sameRoster(s.Roster, other) {
		current, err := n.load()
		if err != nil || current.frozen() || !sameRoster(current.Roster, other) {
			return errors.New("membership changed; check list before retrying")
		}
		return ui.Info("Already connected. Use list to view the group.")
	}

	p := change{Coordinator: n.self, Partner: remote, Left: s.Roster, Right: other}
	if !first {
		p.Coordinator, p.Partner = remote, n.self
		p.Left, p.Right = other, s.Roster
	}
	if err := n.approveJoin(channel, first, target, ui, &p); err != nil {
		return err
	}
	return ui.Info("Connected. Use list to view the group.")
}

// Both operators review the same ordered union. Only the attempt identifier
// and deadline cross the stream after approval; neither can replace a roster.
type joinAttempt struct {
	ID      string
	Expires int64
}

type joinApproval struct{ Approved bool }
type joinPrepared struct{ Digest [32]byte }
type joinReceipt struct{ Attempt string }

func (n *node) approveJoin(channel net.Conn, first bool, target string, ui Dialog, p *change) error {
	p.ID = nonce()
	if _, err := p.result(); err != nil {
		return err
	}
	if first {
		var approval joinApproval
		if err := readRPC(channel, &approval); err != nil || !approval.Approved {
			return errors.New("other side did not approve")
		}
	}
	prompt := "Pair with " + target + "?\nExisting members:" + members(p.Left) + "\nJoining members:" + members(p.Right) +
		"\nAllow every member to add or revoke profiles and list, send, steer and restart all sessions?"
	if err := ui.Confirm(prompt); err != nil {
		return err
	}
	if !first {
		return n.acceptJoin(channel, p)
	}

	p.Expires = time.Now().Add(joinWait).Unix()
	err := n.coordinate(p, func() error {
		if err := writeRPC(channel, joinAttempt{p.ID, p.Expires}); err != nil {
			return err
		}
		var prepared joinPrepared
		if err := readRPC(channel, &prepared); err != nil || prepared.Digest != p.digest() {
			return errors.New("other group could not prepare; check all member services and private routes")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := writeRPC(channel, joinReceipt{Attempt: p.ID}); err != nil {
		return errors.New("group joined but acknowledgement failed; check list on both sides")
	}
	return nil
}

func (n *node) acceptJoin(channel net.Conn, p *change) error {
	if err := writeRPC(channel, joinApproval{Approved: true}); err != nil {
		return err
	}
	var attempt joinAttempt
	if err := readRPC(channel, &attempt); err != nil {
		return fmt.Errorf("other side did not approve or could not prepare: %w", err)
	}
	p.ID, p.Expires = attempt.ID, attempt.Expires
	if err := n.prepare(n.self.Key, p); err != nil {
		return err
	}
	if err := n.preparePeers(p, p.Right); err != nil {
		return err
	}
	if err := writeRPC(channel, joinPrepared{Digest: p.digest()}); err != nil {
		return err
	}
	var receipt joinReceipt
	if err := readRPC(channel, &receipt); err != nil || receipt.Attempt != p.ID {
		return errors.New("join outcome unconfirmed; check list before retrying")
	}
	s, err := n.load()
	if err != nil || !s.Decisions[p.ID].Committed {
		return errors.New("membership decision pending; check list before retrying")
	}
	return nil
}
