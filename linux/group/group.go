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
	Attempt                                 string
	Digest                                  [32]byte
	Change                                  *change `json:",omitempty"`
}

type reply struct {
	Rows         []cli.Row
	Records      []protocol.Record
	MemberName   string `json:",omitempty"`
	Response     protocol.Response
	Batch        string
	Done, Exited bool
	Roster       Roster
	Next         Peer
	Status       string
}

const stateVersion = 2

type state struct {
	Version   int
	Owner     string
	Roster    Roster
	Pending   *change             `json:",omitempty"`
	Decisions map[string]decision `json:",omitempty"`
	Removed   map[string]string   `json:",omitempty"`
	Migration *migrationState     `json:",omitempty"`
}

func nonce() string {
	var value [24]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func (n *node) standalone() state {
	return state{Version: stateVersion, Owner: n.self.Key, Roster: Roster{Revision: nonce(), Members: []Peer{n.self}}}
}

func (n *node) load() (state, error) {
	var s state
	if err := linux.ReadPrivateJSON(filepath.Join(n.dir, "state.json"), &s); err != nil {
		return state{}, err
	}
	if s.Version != stateVersion || s.Owner != n.self.Key {
		return state{}, errors.New("invalid group state or changed profile key")
	}
	if s.Migration.incomplete() {
		return state{}, errMigrationNeeded
	}
	if !validRoster(s.Roster) || !slices.Contains(s.Roster.Members, n.self) {
		return state{}, errors.New("invalid group state or changed profile key")
	}
	return s, nil
}

// Serialize CLI decisions and service admissions across processes. Never hold
// this lock across network calls or an operator prompt.
func (n *node) withStateLock(operation func() error) error {
	file, err := os.OpenFile(filepath.Join(n.dir, "state.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return operation()
}

func (n *node) update(apply func(*state) error) error {
	return n.withStateLock(func() error {
		s, err := n.load()
		if err != nil {
			return err
		}
		if err := apply(&s); err != nil {
			return err
		}
		return n.save(s)
	})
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

func (n *node) handle(caller string, r request) (reply, error) {
	if result, handled, err := n.migrationRequest(caller, r); handled {
		return result, err
	}
	s, err := n.load()
	if errors.Is(err, errMigrationNeeded) {
		if err := n.migrateFor(caller); err != nil {
			return reply{}, denied
		}
		s, err = n.load()
	}
	if err != nil {
		return reply{}, denied
	}
	switch r.Action {
	case "prepare":
		return reply{}, n.prepare(caller, r.Change)
	case "outcome":
		return n.outcome(caller, r.Change)
	case "settle":
		return reply{}, n.settle(caller, r.Attempt)
	}
	if r.Action == "removed" && s.Removed[r.Revision] == caller {
		return reply{Status: "removed"}, nil
	}
	if s.frozen() || s.Roster.Revision != r.Revision || !s.Roster.contains(caller) {
		return reply{}, denied
	}
	switch r.Action {
	case "records", "operate":
		return n.bridge(caller, r)
	case "admit":
		return reply{}, n.consume(caller, r)
	case "live", "batch":
		// A profile coordinates only its own requests. Peers cannot use it
		// as a proxy for a second discovery or dispatch.
		if caller != n.self.Key {
			return reply{}, denied
		}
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
	if err != nil || caller != n.self.Key || s.frozen() || revision != s.Roster.Revision || !slices.Contains(s.Roster.Members, to) {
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

func (n *node) admit(sender string, r request) error {
	s, err := n.load()
	if err != nil || s.frozen() || sender != r.Member || s.Roster.Revision != r.Revision {
		return denied
	}
	for _, peer := range s.Roster.Members {
		if peer.Key != sender {
			continue
		}
		_, err := n.call(peer, request{Action: "admit", Revision: r.Revision, Ticket: r.Ticket, Digest: digest(r)})
		if err != nil {
			return err
		}
		// Withdrawal may have committed while the ticket was in flight.
		current, err := n.load()
		if err != nil || current.frozen() || current.Roster.Revision != r.Revision {
			return denied
		}
		return nil
	}
	return denied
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

func validRoster(g Roster) bool {
	if !lowerHex(g.Revision, 48) || len(g.Members) == 0 {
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

func (s state) frozen() bool { return s.Pending != nil }

func (s state) linked(self Peer) bool {
	return len(s.Roster.Members) > 1 || !s.Roster.contains(self.Key) || s.frozen()
}

// Start wakes a previously enrolled profile; an ordinary launch never enrolls.
func Start(scope protocol.Scope) error {
	n, err := openNode(scope, false)
	if err != nil || n == nil {
		return err
	}
	return n.migrate()
}

// Control returns handled=false for local operations. Include any returned
// coverage warning alongside the local restart results.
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
	if !s.linked(n.self) {
		return nil, false, nil
	}
	r := request{Action: "live", Revision: s.Roster.Revision, Live: action}
	for {
		result, err := n.callRemote(n.self, r)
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

// A local snapshot needs no group lookup, but a prefix could match a remote launch.
// Never fall back after submitting a mutation: it may already be accepted.
func localOnly(scope protocol.Scope, action Live, cause error) ([]cli.Row, bool, error) {
	if action.Action == "restart" && action.Target == "all" {
		message := "Local profile only. Group unavailable; check ompi control list."
		if errors.Is(cause, errMigrationNeeded) {
			message = "Local profile only. Group upgrade pending; run ompi control list on the upgraded former home."
		}
		return []cli.Row{{Member: "group", Status: "unreachable", ErrorCode: "GROUP_COVERAGE_INCOMPLETE", Error: message}}, false, nil
	}

	local, err := linux.NewTransport(scope)
	if err != nil {
		return nil, true, err
	}
	if action.Action == "list" {
		rows, err := cli.ListInstances(local)
		return append(rows, cli.Row{Status: "unreachable", Error: cause.Error(), Member: "group"}), true, err
	}
	if len(action.Target) == launchIDLength {
		if _, err := local.ReadRecord(action.Target); err == nil {
			return nil, false, nil
		}
	}
	return nil, true, fmt.Errorf("group coverage incomplete; use a full local launch ID: %w", cause)
}
