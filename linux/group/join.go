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
	if !slices.Contains(s.Roster.Members, s.Home) {
		return fmt.Errorf("the administrator (%s) left this group; no member can add profiles", words(s.Home.Key))
	}
	if s.Home != n.self {
		return fmt.Errorf("this profile already belongs to a group; check ompi control list before pairing again. Only the administrator (%s) can add profiles", words(s.Home.Key))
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
	return ui.Info("Connected. Use list to view the group.")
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
	if !validPeer(remote) || expected != (Peer{}) && expected != remote || s.Roster.contains(remote.Key) {
		return errors.New("unexpected or already enrolled profile")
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
	if first {
		return n.hostJoin(channel, s, remote, target, ui)
	}
	return n.acceptJoin(channel, s, remote, target, ui)
}

func reviewJoin(ui Dialog, target string, home, joining Peer, left, right Roster) error {
	if !slices.Contains(left.Members, home) || !slices.Contains(right.Members, joining) {
		return denied
	}
	if _, err := union(left, right); err != nil {
		return err
	}
	return ui.Confirm("Pair with " + target + "?\nHome and administrator: " + words(home.Key) + "\nExisting members:" + members(left) + "\nJoining members:" + members(right) + "\nAllow all members to list, send, steer and restart all sessions?")
}

type joinDecision struct {
	Attempt string
}

func (n *node) hostJoin(channel net.Conn, s state, remote Peer, target string, ui Dialog) error {
	if err := writeRPC(channel, s.Roster); err != nil {
		return err
	}
	var joining Roster
	if err := readRPC(channel, &joining); err != nil {
		return fmt.Errorf("other side did not approve: %w", err)
	}
	if err := reviewJoin(ui, target, n.self, remote, s.Roster, joining); err != nil {
		return err
	}
	p := &exchange{
		Stage: "approved", Local: s.Roster, Remote: joining,
		Offer: joinEndpoint{Version: 2, Peer: n.self, ID: nonce(), Expires: time.Now().Add(15 * time.Minute).Unix()},
		Reply: joinEndpoint{Peer: remote, ID: nonce()},
	}
	if err := n.recordApproval(s, p); err != nil {
		return err
	}
	if err := writeRPC(channel, p); err != nil {
		return err
	}
	var receipt joinDecision
	readErr := readRPC(channel, &receipt)
	current, err := n.load()
	if err != nil {
		return err
	}
	decision := current.Decisions[p.Reply.ID]
	if !decision.Committed || decision.Peer != remote.Key {
		return errors.New("merge not confirmed; check list before retrying")
	}
	if readErr != nil || receipt.Attempt != p.Reply.ID {
		return errors.New("group joined but remote acknowledgement missing; check list on both sides")
	}
	return nil
}

func (n *node) acceptJoin(channel net.Conn, s state, home Peer, target string, ui Dialog) error {
	var existing Roster
	if err := readRPC(channel, &existing); err != nil {
		return err
	}
	if err := reviewJoin(ui, target, home, n.self, existing, s.Roster); err != nil {
		return err
	}
	if err := writeRPC(channel, s.Roster); err != nil {
		return err
	}
	var p exchange
	if err := readRPC(channel, &p); err != nil {
		return fmt.Errorf("other side did not approve: %w", err)
	}
	if p.Offer.Version != 2 || p.Offer.Peer != home || p.Reply.Peer != n.self || !lowerHex(p.Reply.ID, 48) || !sameRoster(p.Local, existing) || !sameRoster(p.Remote, s.Roster) {
		return denied
	}
	p.Stage = "prepared"
	p.Local, p.Remote = s.Roster, existing
	if err := n.recordApproval(s, &p); err != nil {
		return err
	}
	if err := n.settle(&p, "commit"); err != nil {
		return err
	}
	return writeRPC(channel, joinDecision{Attempt: p.Reply.ID})
}
