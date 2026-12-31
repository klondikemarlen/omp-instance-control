package group

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/klondikemarlen/omp-instance-control/linux"
)

const (
	migrationRoster   = "_migration-roster"
	migrationDecision = "_migration-decision"
)

var errMigrationNeeded = errors.New("control group upgrade pending; wake the upgraded services in the previous group")
var errMigrationState = errors.New("invalid control group migration state")

// Keep the previous authority's sealed evidence for profiles that have not
// upgraded yet. It never authorizes live control or a new membership change.
type migrationState struct {
	Home      Peer
	Prepared  *legacyExchange
	Roster    Roster
	Decisions map[string]legacyDecision
	Forward   map[string]Peer
	Revoked   map[string]bool
}

func (m *migrationState) incomplete() bool {
	return m != nil && (m.Home != (Peer{}) || m.Prepared != nil)
}

// Legacy encoding was unversioned. Ignore obsolete invitation fields; only
// the participants, attempt, and durable decision can settle a prepared join.
type legacyState struct {
	Owner     string
	Home      Peer
	Roster    Roster
	Pending   *legacyExchange
	Decisions map[string]legacyDecision
	Forward   map[string]Peer
	Revoked   map[string]bool
}

type legacyExchange struct {
	Stage  string
	Offer  legacyEndpoint
	Reply  legacyEndpoint
	Local  Roster
	Remote Roster
}

type legacyEndpoint struct {
	Peer Peer
	ID   string
}

type legacyDecision struct {
	Peer      string
	Committed bool
}

// Seal the old state on disk after the previous service drained and before
// publishing readiness. Without the top-level Home, old binaries cannot load
// even an incomplete new state, much less write to it.
func (n *node) sealMigration() error {
	return n.withStateLock(func() error {
		path := filepath.Join(n.dir, "state.json")
		var header struct {
			Version int
			Owner   string
		}
		if err := linux.ReadPrivateJSON(path, &header); err != nil {
			return err
		}
		if header.Owner != n.self.Key {
			return errMigrationState
		}
		switch header.Version {
		case stateVersion:
			return nil
		case 0:
			var old legacyState
			if err := linux.ReadPrivateJSON(path, &old); err != nil {
				return err
			}
			return n.sealLegacy(old)
		default:
			return errMigrationState
		}
	})
}

func (n *node) sealLegacy(old legacyState) error {
	if !validPeer(old.Home) || old.Home.Key == n.self.Key && old.Home != n.self {
		return errMigrationState
	}
	migration := &migrationState{Decisions: old.Decisions, Forward: old.Forward, Revoked: old.Revoked}
	current := state{Version: stateVersion, Owner: n.self.Key, Migration: migration}
	if old.Home != n.self {
		if old.Pending != nil || old.Roster.Revision != "" || len(old.Roster.Members) != 0 {
			return errMigrationState
		}
		migration.Home = old.Home
		return n.save(current)
	}
	if !validRoster(old.Roster) {
		return errMigrationState
	}
	migration.Roster = old.Roster

	if pending := old.Pending; pending != nil {
		if err := n.sealLegacyExchange(migration, pending); err != nil {
			return err
		}
	}
	if migration.Prepared != nil {
		return n.save(current)
	}
	if slices.Contains(old.Roster.Members, n.self) {
		current.Roster = old.Roster
	} else if !old.Roster.contains(n.self.Key) && old.Revoked[n.self.Key] {
		// A departed legacy home still served its former group. Keep that
		// group available for import, without enrolling the home again.
		current.Roster = n.standalone().Roster
	} else {
		return errMigrationState
	}
	return n.save(current)
}

func (n *node) sealLegacyExchange(migration *migrationState, pending *legacyExchange) error {
	switch pending.Stage {
	case "offered", "requested", "review", "ready":
		// None had sent a commit or could commit after the protocol cutover.
		return nil
	case "approved", "prepared":
		if !lowerHex(pending.Reply.ID, 48) || !sameRoster(pending.Local, migration.Roster) ||
			!slices.Contains(pending.Local.Members, n.self) || !validRoster(pending.Remote) {
			return errMigrationState
		}
	default:
		return errMigrationState
	}
	if pending.Stage == "prepared" {
		if pending.Reply.Peer != n.self || !slices.Contains(pending.Remote.Members, pending.Offer.Peer) {
			return errMigrationState
		}
		migration.Prepared = pending
		return nil
	}
	if pending.Offer.Peer != n.self || !slices.Contains(pending.Remote.Members, pending.Reply.Peer) {
		return errMigrationState
	}
	if _, decided := migration.Decisions[pending.Reply.ID]; !decided {
		if migration.Decisions == nil {
			migration.Decisions = make(map[string]legacyDecision)
		}
		migration.Decisions[pending.Reply.ID] = legacyDecision{Peer: pending.Reply.Peer.Key}
	}
	return nil
}

// Unlike load, this may read a sealed state with no active roster. Only the
// migration protocol can use it, and it still rejects the old encoding.
func (n *node) readMigration() (state, error) {
	var current state
	if err := linux.ReadPrivateJSON(filepath.Join(n.dir, "state.json"), &current); err != nil {
		return state{}, err
	}
	if current.Version != stateVersion || current.Owner != n.self.Key {
		return state{}, errMigrationState
	}
	return current, nil
}

func (n *node) migrate() error {
	return n.migrateFor(n.self.Key)
}

func (n *node) migrateFor(caller string) error {
	current, err := n.readMigration()
	if err != nil || !current.Migration.incomplete() {
		return err
	}
	migration := current.Migration
	if caller != n.self.Key && caller != migration.Home.Key && !migration.Roster.contains(caller) &&
		(migration.Prepared == nil || caller != migration.Prepared.Offer.Peer.Key) {
		return denied
	}
	if migration.Prepared != nil {
		if err := n.resolveLegacyExchange(migration.Prepared); err != nil {
			return err
		}
		current, err = n.readMigration()
		if err != nil || !current.Migration.incomplete() {
			return err
		}
		migration = current.Migration
	}
	roster, err := n.importLegacyRoster(migration.Home)
	if err != nil {
		return fmt.Errorf("%w: %v", errMigrationNeeded, err)
	}
	return n.withStateLock(func() error {
		current, err := n.readMigration()
		if err != nil || !current.Migration.incomplete() {
			return err
		}
		if current.Migration.Home != migration.Home || current.Migration.Prepared != nil {
			return errMigrationState
		}
		if len(roster.Members) == 0 {
			roster = n.standalone().Roster
		}
		current.Roster = roster
		current.Migration.Home = Peer{}
		return n.save(current)
	})
}

func (n *node) resolveLegacyExchange(prepared *legacyExchange) error {
	result, err := n.callRemote(prepared.Offer.Peer, request{Action: migrationDecision, Attempt: prepared.Reply.ID})
	if err != nil {
		return fmt.Errorf("%w: previous join decision: %v", errMigrationNeeded, err)
	}
	if result.Status != "committed" && result.Status != "aborted" {
		return errMigrationState
	}
	return n.withStateLock(func() error {
		current, err := n.readMigration()
		if err != nil {
			return err
		}
		migration := current.Migration
		if migration.Prepared == nil {
			return nil // Another local caller settled the same recorded decision.
		}
		if result.Status == "aborted" {
			current.Roster = migration.Roster
		} else {
			if migration.Forward == nil {
				migration.Forward = make(map[string]Peer)
			}
			for _, member := range migration.Roster.Members {
				if member != n.self {
					migration.Forward[member.Key] = prepared.Offer.Peer
				}
			}
			migration.Home = prepared.Offer.Peer
			migration.Roster = Roster{}
		}
		migration.Prepared = nil
		return n.save(current)
	})
}

func (n *node) importLegacyRoster(home Peer) (Roster, error) {
	seen := map[string]bool{n.self.Key: true}
	for {
		if !validPeer(home) || seen[home.Key] {
			return Roster{}, errMigrationState
		}
		seen[home.Key] = true
		result, err := n.callRemote(home, request{Action: migrationRoster})
		if err != nil {
			return Roster{}, err
		}
		if result.Status == "revoked" {
			return Roster{}, nil
		}
		if result.Next != (Peer{}) {
			home = result.Next
			continue
		}
		if !validRoster(result.Roster) || !slices.Contains(result.Roster.Members, n.self) {
			return Roster{}, denied
		}
		return result.Roster, nil
	}
}

func (n *node) migrationRequest(caller string, request request) (reply, bool, error) {
	if request.Action != migrationRoster && request.Action != migrationDecision {
		return reply{}, false, nil
	}
	current, err := n.readMigration()
	if err != nil || current.Migration == nil {
		return reply{}, true, denied
	}
	migration := current.Migration
	if request.Action == migrationDecision {
		decision, ok := migration.Decisions[request.Attempt]
		if !ok || decision.Peer != caller {
			return reply{}, true, denied
		}
		if decision.Committed {
			return reply{Status: "committed"}, true, nil
		}
		return reply{Status: "aborted"}, true, nil
	}
	if migration.Revoked[caller] || current.Removed[migration.Roster.Revision] == caller {
		return reply{Status: "revoked"}, true, nil
	}
	if next, ok := migration.Forward[caller]; ok {
		return reply{Next: next}, true, nil
	}
	if migration.Prepared != nil || !migration.Roster.contains(caller) {
		return reply{}, true, denied
	}
	return reply{Roster: migration.Roster}, true, nil
}
