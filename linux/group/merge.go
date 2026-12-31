package group

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Retain the stored field names so an existing prepared participant can
// still resolve its home’s durable decision after a package upgrade.
type joinEndpoint struct {
	Version int
	Peer    Peer
	ID      string
	Expires int64
}

type exchange struct {
	Stage  string
	Offer  joinEndpoint
	Reply  joinEndpoint
	Local  Roster
	Remote Roster
}

type decision struct {
	Peer      string
	Committed bool
}

func (p *exchange) active() bool {
	return p != nil && p.Offer.Expires > time.Now().Unix()
}

func sameRoster(a, b Roster) bool {
	return a.Revision == b.Revision && slices.Equal(a.Members, b.Members)
}

func union(a, b Roster) (Roster, error) {
	joined := Roster{Revision: nonce(), Members: slices.Concat(a.Members, b.Members)}
	if !validRoster(a) || !validRoster(b) || !validRoster(joined) {
		return Roster{}, errors.New("invalid or overlapping group membership")
	}
	return joined, nil
}

func (n *node) recordApproval(s state, p *exchange) error {
	return n.update(func(current *state) error {
		if !p.active() || current.frozen() || current.Home != n.self || !sameRoster(current.Roster, p.Local) || !samePending(current.Pending, s.Pending) {
			return denied
		}
		if current.Pending != nil && current.Pending.Stage == "approved" {
			if current.Pending.active() && current.Pending.Offer.Version == 2 {
				return errors.New("another join is awaiting its outcome")
			}
			current.decide(current.Pending, false)
		}
		current.Pending = p
		return nil
	})
}

func samePending(a, b *exchange) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Stage == b.Stage && a.Offer.ID == b.Offer.ID && a.Reply.ID == b.Reply.ID
}

func (n *node) pairRequest(caller string, r request) (reply, error) {
	var result reply
	err := n.update(func(s *state) error {
		if d, ok := s.Decisions[r.Attempt]; ok && d.Peer == caller {
			result.Status = "aborted"
			if d.Committed {
				result.Status = "committed"
			}
			return nil
		}
		p := s.Pending
		if s.Home != n.self || p == nil || p.Reply.ID != r.Attempt || r.Attempt == "" || !sameRoster(p.Local, s.Roster) {
			return denied
		}
		if p.Offer.Peer != n.self || caller != p.Reply.Peer.Key || p.Stage != "approved" {
			return denied
		}
		// Recovery fences a delayed commit. Only a new reciprocal join
		// can commit; an older prepared participant can still ask for a decision.
		if r.Action == "decision" || !p.active() || p.Offer.Version != 2 {
			s.decide(p, false)
			result.Status = "aborted"
			return nil
		}
		if r.Action != "commit" || !sameRoster(r.Roster, p.Remote) {
			return denied
		}
		joined, err := union(p.Local, p.Remote)
		if err != nil {
			return err
		}
		s.Roster = joined
		for _, member := range joined.Members {
			delete(s.Forward, member.Key)
			delete(s.Revoked, member.Key)
		}
		s.decide(p, true)
		result.Status = "committed"
		return nil
	})
	return result, err
}

func (s *state) decide(p *exchange, committed bool) {
	if s.Decisions == nil {
		s.Decisions = make(map[string]decision)
	}
	s.Decisions[p.Reply.ID] = decision{Peer: p.Reply.Peer.Key, Committed: committed}
	s.Pending = nil
}

func (n *node) resolvePrepared(s state) error {
	return n.settle(s.Pending, "decision")
}

// A prepared participant never guesses the result on timeout. A lost response
// leaves it frozen until the original coordinator returns its durable decision.
func (n *node) settle(p *exchange, action string) error {
	result, err := n.call(p.Offer.Peer, request{Action: action, Attempt: p.Reply.ID, Roster: p.Local})
	if err != nil {
		return fmt.Errorf("merge decision pending; reconnect to the home: %w", err)
	}
	if result.Status != "committed" && result.Status != "aborted" {
		return denied
	}
	err = n.update(func(s *state) error {
		if !s.frozen() || !samePending(s.Pending, p) {
			return denied
		}
		if result.Status == "committed" {
			if s.Forward == nil {
				s.Forward = make(map[string]Peer)
			}
			for _, member := range p.Local.Members {
				if member != n.self {
					s.Forward[member.Key] = p.Offer.Peer
				}
			}
			s.Home = p.Offer.Peer
			s.Roster = Roster{}
		}
		s.Pending = nil
		return nil
	})
	if err != nil {
		return err
	}
	if result.Status == "aborted" {
		return errors.New("merge aborted; both groups are unchanged")
	}
	return nil
}
