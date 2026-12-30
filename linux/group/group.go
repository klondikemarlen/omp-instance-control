// Package group connects approved profiles without sharing their local sockets.
package group

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

type Peer struct {
	Key     string
	Address string
}

type Roster struct {
	Revision string
	Members  []Peer
}

func (g Roster) contains(key string) bool {
	return slices.ContainsFunc(g.Members, func(p Peer) bool { return p.Key == key })
}

type Live struct {
	Action, Target, Text string
	Now                  bool
}

type node struct {
	scope   protocol.Scope
	dir     string
	self    Peer
	key     ed25519.PrivateKey
	local   *linux.Transport
	tlsOnce sync.Once
	tlsCert tls.Certificate
	tlsErr  error
	batchMu sync.Mutex
	latest  *batch
	mu      sync.Mutex
	grants  map[string]*grant
}

type request struct {
	Action, Member, Revision, Ticket, Batch string
	Live                                    Live
	Record                                  protocol.Record
	Command                                 protocol.Request
	Attempt, Code                           string
	Roster                                  Roster
	Target                                  Peer
	Digest                                  [32]byte
}

type reply struct {
	Rows         []cli.Row
	Records      []protocol.Record
	Response     protocol.Response
	Batch        string
	Done, Exited bool
	Roster       Roster
	Next         Peer
	Status       string
}

// Only the home can change a roster. Other profiles keep a pin, not an
// independently usable copy of the home’s authorization decisions.
type state struct {
	Owner     string
	Home      Peer
	Roster    Roster
	Pending   *exchange
	Decisions map[string]decision
	Forward   map[string]Peer
	Revoked   map[string]bool
}

func nonce() string {
	var value [24]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func (n *node) standalone() state {
	return state{Owner: n.self.Key, Home: n.self, Roster: Roster{Revision: nonce(), Members: []Peer{n.self}}}
}

func (n *node) load() (state, error) {
	var s state
	err := linux.ReadPrivateJSON(filepath.Join(n.dir, "state.json"), &s)
	if err != nil {
		return state{}, err
	}
	if s.Owner != n.self.Key || !validPeer(s.Home) || (s.Home == n.self && !validRoster(s.Roster)) {
		return state{}, errors.New("invalid group state or changed profile key; fresh pairing required")
	}
	return s, nil
}

// Serialize CLI decisions and service admissions across processes. Never hold
// this lock across network calls or an operator prompt.
func (n *node) update(change func(*state) error) error {
	file, err := os.OpenFile(filepath.Join(n.dir, "state.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	s, err := n.load()
	if err != nil {
		return err
	}
	if err := change(&s); err != nil {
		return err
	}
	return n.save(s)
}

func (n *node) save(s state) error {
	if err := linux.WritePrivateJSON(filepath.Join(n.dir, "state.json"), s); err != nil {
		return err
	}
	dir, err := os.Open(n.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

var denied = errors.New("group access denied")
var unavailable = errors.New("membership unavailable; check the group home and private route")

func (n *node) handle(caller string, r request) (reply, error) {
	s, err := n.load()
	if err != nil {
		return reply{}, denied
	}
	switch r.Action {
	case "review", "prepare", "commit", "decision", "abort":
		return n.pairRequest(caller, r)
	case "records", "operate":
		if s.frozen() {
			return reply{}, denied
		}
		if s.Home.Key != caller && s.Home != n.self {
			// A returning member learns a successor only from its pinned home.
			s, err = n.current()
			if err != nil {
				return reply{}, denied
			}
		}
		if s.Home.Key != caller || s.frozen() {
			return reply{}, denied
		}
		return n.bridge(caller, r)
	case "roster":
		if s.Revoked[caller] {
			return reply{Status: "revoked"}, nil
		}
		if next, ok := s.Forward[caller]; ok {
			return reply{Next: next}, nil
		}
		if s.Home != n.self || s.frozen() {
			return reply{}, unavailable
		}
		if !s.Roster.contains(caller) {
			return reply{}, denied
		}
		return reply{Roster: s.Roster}, nil
	}
	if s.Home != n.self || s.frozen() || s.Roster.Revision != r.Revision {
		return reply{}, denied
	}
	if r.Action == "withdraw" && (caller == n.self.Key || caller == r.Target.Key && s.Roster.contains(caller)) {
		return n.withdraw(r)
	}
	if !s.Roster.contains(caller) {
		return reply{}, denied
	}
	switch r.Action {
	case "admit":
		return reply{}, n.consume(caller, r)
	case "live", "batch":
		result, err := n.live(caller, r, s.Roster)
		if err != nil {
			return reply{}, err
		}
		current, err := n.load()
		if err != nil || current.frozen() || current.Roster.Revision != r.Revision {
			return reply{}, denied
		}
		return result, nil
	default:
		return reply{}, denied
	}
}

type grant struct {
	target   string
	digest   [32]byte
	admitted bool
}

func digest(r request) [32]byte {
	data, _ := json.Marshal(r)
	return sha256.Sum256(data)
}

func (n *node) dispatch(caller string, to Peer, revision string, r request) (reply, error) {
	s, err := n.load()
	if err != nil || s.Home != n.self || s.frozen() || revision != s.Roster.Revision || !s.Roster.contains(caller) || !slices.Contains(s.Roster.Members, to) {
		return reply{}, denied
	}
	r.Member, r.Revision, r.Ticket = caller, revision, nonce()
	n.mu.Lock()
	if n.grants == nil {
		n.grants = make(map[string]*grant)
	}
	n.grants[r.Ticket] = &grant{target: to.Key, digest: digest(r)}
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.grants, r.Ticket)
		n.mu.Unlock()
	}()
	return n.call(to, r)
}

func (n *node) admit(home string, r request) error {
	s, err := n.load()
	if err != nil || s.Home.Key != home || s.frozen() {
		return denied
	}
	_, err = n.call(s.Home, request{Action: "admit", Revision: r.Revision, Ticket: r.Ticket, Digest: digest(r)})
	return err
}

func (n *node) consume(caller string, r request) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	g := n.grants[r.Ticket]
	if g == nil || g.admitted || g.target != caller || g.digest != r.Digest {
		return denied
	}
	s, err := n.load()
	if err != nil || s.frozen() || s.Roster.Revision != r.Revision {
		return denied
	}
	g.admitted = true
	return nil
}

func (n *node) withdraw(r request) (reply, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	err := n.update(func(s *state) error {
		if s.Home != n.self || s.frozen() || s.Roster.Revision != r.Revision || !slices.Contains(s.Roster.Members, r.Target) {
			return denied
		}
		s.Roster.Members = slices.DeleteFunc(s.Roster.Members, func(p Peer) bool { return p == r.Target })
		s.Roster.Revision = nonce()
		if s.Revoked == nil {
			s.Revoked = make(map[string]bool)
		}
		s.Revoked[r.Target.Key] = true
		if s.Pending != nil && s.Pending.Stage == "approved" {
			s.decide(s.Pending, false)
		}
		s.Pending = nil
		if len(s.Roster.Members) == 0 {
			s.Roster = n.standalone().Roster
		}
		return nil
	})
	if err != nil {
		return reply{}, err
	}
	for _, g := range n.grants {
		if g.admitted {
			return reply{Status: "Access withdrawn. An earlier handoff may still be pending."}, nil
		}
	}
	return reply{Status: "Access withdrawn. Fresh pairing is required to rejoin."}, nil
}

// Resolve a retired home's authenticated handoff before serving the successor.
func (n *node) current() (state, error) {
	seen := map[Peer]bool{}
	for {
		s, err := n.load()
		if err != nil {
			return state{}, err
		}
		if s.frozen() {
			if err := n.resolvePrepared(s); err != nil {
				return state{}, err
			}
			continue
		}
		if s.Home == n.self {
			return s, nil
		}
		if seen[s.Home] {
			return state{}, unavailable
		}
		seen[s.Home] = true
		result, err := n.call(s.Home, request{Action: "roster"})
		if err != nil {
			return state{}, unavailable
		}
		if result.Status == "revoked" {
			if err := n.detach(s.Home); err != nil {
				return state{}, err
			}
			continue
		}
		if result.Next.Key == "" {
			if !validRoster(result.Roster) || !slices.Contains(result.Roster.Members, n.self) {
				return state{}, denied
			}
			s.Roster = result.Roster
			return s, nil
		}
		if !validPeer(result.Next) {
			return state{}, denied
		}
		if err := n.update(func(local *state) error {
			if local.Home != s.Home {
				return denied
			}
			local.Home = result.Next
			return nil
		}); err != nil {
			return state{}, err
		}
	}
}

func (n *node) detach(home Peer) error {
	return n.update(func(s *state) error {
		if s.Home != home || home == n.self {
			return denied
		}
		s.Home = n.self
		s.Roster = n.standalone().Roster
		s.Pending = nil
		return nil
	})
}

func validRoster(g Roster) bool {
	if len(g.Revision) != 48 || len(g.Members) == 0 {
		return false
	}
	seen := make(map[string]bool)
	for _, p := range g.Members {
		if !validPeer(p) || seen[p.Key] {
			return false
		}
		seen[p.Key] = true
	}
	return true
}

func (s state) frozen() bool { return s.Pending != nil && s.Pending.Stage == "prepared" }

func (s state) linked(self Peer) bool {
	return s.Home != self || len(s.Roster.Members) > 1 || !s.Roster.contains(self.Key) || s.frozen()
}

// Start wakes a previously enrolled profile; an ordinary launch never enrolls.
func Start(scope protocol.Scope) error {
	_, err := openNode(scope, false)
	return err
}

// Control returns handled=false only for a local operation. An unavailable
// home must never turn a group batch into an apparently successful local one.
func Control(scope protocol.Scope, action Live, progress func([]cli.Row) bool) ([]cli.Row, bool, error) {
	n, err := openNode(scope, false)
	if err != nil {
		return localOnly(scope, action, err)
	}
	if n == nil {
		return nil, false, nil
	}
	s, err := n.current()
	if err != nil {
		return localOnly(scope, action, err)
	}
	if !s.linked(n.self) || !s.Roster.contains(n.self.Key) {
		return nil, false, nil
	}
	r := request{Action: "live", Revision: s.Roster.Revision, Live: action}
	for {
		result, err := n.callRemote(s.Home, r)
		if err != nil {
			if action.Action == "list" {
				return localOnly(scope, action, err)
			}
			return nil, true, fmt.Errorf("group %s outcome unknown; check list before retrying: %w", action.Action, err)
		}
		if result.Done || result.Batch == "" || action.Action != "restart" || progress == nil || !progress(result.Rows) {
			return result.Rows, true, nil
		}
		time.Sleep(250 * time.Millisecond)
		r = request{Action: "batch", Revision: s.Roster.Revision, Batch: result.Batch}
	}
}

// Only full local launch IDs are safe without a complete prefix search.
// Never fall back after submitting a mutation: it may already be accepted.
func localOnly(scope protocol.Scope, action Live, cause error) ([]cli.Row, bool, error) {
	local, err := linux.NewTransport(scope)
	if err != nil {
		return nil, true, err
	}
	if action.Action == "list" {
		rows, err := cli.ListInstances(local)
		return append(rows, cli.Row{Status: "unreachable", Error: cause.Error(), Member: "group home"}), true, err
	}
	if len(action.Target) == 32 {
		if _, err := local.ReadRecord(action.Target); err == nil {
			return nil, false, nil
		}
	}
	return nil, true, fmt.Errorf("group coverage incomplete; use a full local launch ID: %w", cause)
}
