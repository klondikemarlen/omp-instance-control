package group

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"
)

// A signed introduction is public data, not a bearer invitation. The reply
// names exactly one offer. The code travels separately, inside pinned TLS.
type card struct {
	Version   int    `json:"version"`
	Peer      Peer   `json:"peer"`
	ID        string `json:"id"`
	Expires   int64  `json:"expires"`
	Offer     string `json:"offer,omitempty"`
	Signature []byte `json:"signature,omitempty"`
}

func (c card) message() []byte {
	c.Signature = nil
	data, _ := json.Marshal(c)
	return append([]byte("ompi card v1\x00"), data...)
}

func (n *node) sign(c card) card {
	c.Peer = n.self
	c.Version = 1
	c.ID = nonce()
	c.Signature = ed25519.Sign(n.key, c.message())
	return c
}

func (c card) valid() bool {
	key, err := hex.DecodeString(c.Peer.Key)
	return err == nil && len(key) == ed25519.PublicKeySize && validPeer(c.Peer) && c.Version == 1 && len(c.ID) == 48 &&
		(c.Offer == "" || len(c.Offer) == 48) && c.Expires > time.Now().Unix() && c.Expires <= time.Now().Add(30*time.Minute).Unix() && ed25519.Verify(key, c.message(), c.Signature)
}

type exchange struct {
	Stage  string
	Offer  card
	Reply  card
	Code   string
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

func (n *node) begin(s state, offer card) (*exchange, error) {
	if s.Home != n.self || !s.Roster.contains(n.self.Key) {
		return nil, errors.New("run identity or join from the group administrator's enrolled profile")
	}
	p := &exchange{Stage: "offered", Local: s.Roster, Offer: offer}
	if offer.ID == "" {
		p.Offer = n.sign(card{Expires: time.Now().Add(15 * time.Minute).Unix()})
	} else {
		if !offer.valid() || offer.Offer != "" || s.Roster.contains(offer.Peer.Key) {
			return nil, denied
		}
		code, err := rand.Int(rand.Reader, big.NewInt(1000000))
		if err != nil {
			return nil, err
		}
		p.Stage = "requested"
		p.Reply = n.sign(card{Offer: offer.ID, Expires: offer.Expires})
		p.Code = fmt.Sprintf("%06d", code.Int64())
	}
	err := n.update(func(current *state) error {
		if current.frozen() || current.Home != n.self || !sameRoster(current.Roster, s.Roster) || !samePending(current.Pending, s.Pending) {
			return denied
		}
		// A prepared partner can still ask for the previous decision after
		// its acknowledgement was lost, even if a newer offer replaced it.
		if current.Pending != nil && current.Pending.Stage == "approved" {
			current.decide(current.Pending, false)
		}
		current.Pending = p
		return nil
	})
	return p, err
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
		if p.Offer.Peer == n.self && caller == p.Reply.Peer.Key {
			if r.Action == "commit" && p.Stage == "approved" && p.active() && sameRoster(r.Roster, p.Remote) {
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
			}
			// Recovery is serialized with commit: a query that finds no
			// decision cancels this proposal, fencing a delayed commit.
			if r.Action == "decision" || r.Action == "abort" || !p.active() {
				s.decide(p, false)
				result.Status = "aborted"
				return nil
			}
			return denied
		}
		if p.Offer.Peer.Key != caller || !p.active() || p.Stage == "prepared" {
			return denied
		}
		switch r.Action {
		case "abort":
			s.Pending = nil
			result.Status = "aborted"
		case "review":
			if p.Stage != "requested" {
				return denied
			}
			if subtle.ConstantTimeCompare([]byte(r.Code), []byte(p.Code)) != 1 {
				s.Pending = nil
				result.Status = "incorrect code; start a new exchange"
				return nil
			}
			p.Code = ""
			p.Stage = "review"
			result.Roster = p.Local
			result.Status = "review"
		case "prepare":
			if p.Stage != "review" || !slices.Contains(r.Roster.Members, p.Offer.Peer) {
				return denied
			}
			if _, err := union(r.Roster, p.Local); err != nil {
				return err
			}
			p.Remote = r.Roster
			p.Stage = "ready"
			if len(p.Local.Members) == 1 && len(p.Remote.Members) == 1 {
				p.Stage = "prepared"
			}
			result.Status = p.Stage
		default:
			return denied
		}
		return nil
	})
	if err != nil {
		return reply{}, err
	}
	if result.Status == "prepared" {
		// The singleton owner already approved when returning the card.
		if err := n.finish(r.Attempt); err != nil {
			return reply{}, err
		}
		result.Status = "committed"
	}
	return result, nil
}

func (s *state) decide(p *exchange, committed bool) {
	if s.Decisions == nil {
		s.Decisions = make(map[string]decision)
	}
	s.Decisions[p.Reply.ID] = decision{Peer: p.Reply.Peer.Key, Committed: committed}
	s.Pending = nil
}

func (n *node) finish(attempt string) error {
	s, err := n.load()
	if err != nil {
		return err
	}
	if !s.frozen() || s.Pending.Reply.ID != attempt {
		return denied
	}
	return n.settle(s.Pending, "commit")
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
