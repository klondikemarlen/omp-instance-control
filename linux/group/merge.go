package group

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The first participant coordinates this change only. Each side prepares its
// own peers over existing pins; neither side can prepare the other's roster.
type change struct {
	ID          string
	Coordinator Peer
	Partner     Peer
	Left, Right Roster
	Departing   Peer
	Expires     int64
}

type decision struct {
	Digest    [32]byte
	Committed bool
}

func sameRoster(a, b Roster) bool {
	return a.Revision == b.Revision && slices.Equal(a.Members, b.Members)
}

func (p *change) result() (Roster, error) {
	if !validRoster(p.Left) || !slices.Contains(p.Left.Members, p.Coordinator) || p.ID == p.Left.Revision || p.ID == p.Right.Revision {
		return Roster{}, denied
	}
	next := Roster{Revision: p.ID}
	if p.Departing != (Peer{}) {
		if !slices.Contains(p.Left.Members, p.Departing) || len(p.Right.Members) != 0 || p.Partner != (Peer{}) {
			return Roster{}, denied
		}
		next.Members = slices.DeleteFunc(slices.Clone(p.Left.Members), func(peer Peer) bool { return peer == p.Departing })
	} else {
		if !validRoster(p.Right) || !slices.Contains(p.Right.Members, p.Partner) {
			return Roster{}, denied
		}
		next.Members = slices.Concat(p.Left.Members, p.Right.Members)
	}
	if !validRoster(next) {
		return Roster{}, errors.New("invalid or overlapping group membership")
	}
	return next, nil
}

func (p *change) authorizes(caller string, current Roster) bool {
	return caller == p.Coordinator.Key && sameRoster(current, p.Left) ||
		caller == p.Partner.Key && sameRoster(current, p.Right)
}

func (p *change) digest() [32]byte {
	return digest(request{Change: p})
}

func (n *node) prepare(caller string, p *change) error {
	if p == nil || p.Expires <= time.Now().Unix() {
		return denied
	}
	if _, err := p.result(); err != nil {
		return err
	}
	// Reject delayed prepares and unreachable recovery routes before freezing.
	// Never connect to a proposed coordinator on an outsider's request.
	if p.Coordinator != n.self {
		s, err := n.load()
		if err != nil || s.frozen() || !p.authorizes(caller, s.Roster) || n.self == p.Departing {
			return denied
		}
		result, err := n.call(p.Coordinator, request{Action: "outcome", Change: p})
		if err != nil || result.Status != "pending" {
			return errors.New("cannot verify the pending change with the initiating profile")
		}
	}
	return n.update(func(s *state) error {
		if s.frozen() || !p.authorizes(caller, s.Roster) || (p.Departing == n.self && caller != n.self.Key) {
			return denied
		}
		if _, settled := s.Decisions[p.ID]; settled {
			return denied
		}
		s.Pending = p
		return nil
	})
}

func (n *node) preparePeers(p *change, roster Roster) error {
	for _, peer := range roster.Members {
		if peer == n.self || peer == p.Departing {
			continue
		}
		if _, err := n.call(peer, request{Action: "prepare", Change: p}); err != nil {
			return fmt.Errorf("cannot update %s; start every remaining profile and check private routes: %w", words(peer.Key), err)
		}
	}
	return nil
}

// No network wait holds the state lock. The initiating profile publishes its
// decision and local result together, before anyone can learn of a commit.
func (n *node) coordinate(p *change, preparePartner func() error) error {
	if err := n.prepare(n.self.Key, p); err != nil {
		return err
	}
	prepareErr := n.preparePeers(p, p.Left)
	if prepareErr == nil && preparePartner != nil {
		prepareErr = preparePartner()
	}
	if err := n.decide(p, prepareErr == nil); err != nil {
		return fmt.Errorf("membership decision unconfirmed; check list before retrying: %w", err)
	}
	var unconfirmed []string
	for _, group := range []Roster{p.Left, p.Right} {
		for _, peer := range group.Members {
			if peer == n.self || peer == p.Departing {
				continue
			}
			if _, err := n.call(peer, request{Action: "settle", Attempt: p.ID}); err != nil && prepareErr == nil {
				unconfirmed = append(unconfirmed, words(peer.Key))
			}
		}
	}
	if prepareErr != nil {
		return prepareErr
	}
	if len(unconfirmed) != 0 {
		return fmt.Errorf("membership changed; run list on each unconfirmed profile: %s", strings.Join(unconfirmed, ", "))
	}
	return nil
}

func (n *node) decide(p *change, commit bool) error {
	return n.update(func(s *state) error {
		if p.Coordinator != n.self || s.Pending == nil || s.Pending.ID != p.ID {
			return denied
		}
		if commit && s.Pending.Expires <= time.Now().Unix() {
			return errors.New("membership change expired")
		}
		return n.apply(s, commit)
	})
}

func (n *node) apply(s *state, commit bool) error {
	p := s.Pending
	if commit {
		next, err := p.result()
		if err != nil {
			return err
		}
		if p.Departing == n.self {
			s.Roster = n.standalone().Roster
		} else {
			if p.Departing != (Peer{}) {
				if s.Removed == nil {
					s.Removed = make(map[string]string)
				}
				s.Removed[s.Roster.Revision] = p.Departing.Key
			}
			s.Roster = next
		}
	}
	if s.Decisions == nil {
		s.Decisions = make(map[string]decision)
	}
	s.Decisions[p.ID] = decision{Digest: p.digest(), Committed: commit}
	s.Pending = nil
	return nil
}

// Only the coordinator can expire an undecided change. A prepared peer never
// infers an abort from a timeout or a missing acknowledgement.
func (n *node) outcome(caller string, p *change) (reply, error) {
	if p == nil || p.Coordinator != n.self || (!p.Left.contains(caller) && !p.Right.contains(caller)) {
		return reply{}, denied
	}
	s, err := n.load()
	if err != nil {
		return reply{}, err
	}
	if s.Pending != nil && s.Pending.ID == p.ID && s.Pending.Coordinator == n.self {
		if s.Pending.digest() != p.digest() {
			return reply{}, denied
		}
		if s.Pending.Expires > time.Now().Unix() {
			return reply{Status: "pending"}, nil
		}
		if err := n.decide(s.Pending, false); err != nil {
			return reply{}, err
		}
		s, err = n.load()
		if err != nil {
			return reply{}, err
		}
	}
	d, ok := s.Decisions[p.ID]
	if !ok || d.Digest != p.digest() {
		return reply{}, denied
	}
	if d.Committed {
		return reply{Status: "committed"}, nil
	}
	return reply{Status: "aborted"}, nil
}

func (n *node) settle(caller, attempt string) error {
	s, err := n.load()
	if err != nil {
		return err
	}
	p := s.Pending
	if p == nil || p.ID != attempt || p.Coordinator.Key != caller {
		return denied
	}
	result, err := n.call(p.Coordinator, request{Action: "outcome", Change: p})
	if err != nil || (result.Status != "committed" && result.Status != "aborted") {
		return fmt.Errorf("membership decision pending; reconnect to %s and check list", words(p.Coordinator.Key))
	}
	if p.Coordinator == n.self {
		return nil
	}
	return n.update(func(current *state) error {
		if current.Pending == nil || current.Pending.ID != p.ID || current.Pending.Coordinator != p.Coordinator {
			return denied
		}
		return n.apply(current, result.Status == "committed")
	})
}
