package group

import (
	"crypto/tls"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/linux"
)

func TestPendingMigrationAllowsLocalBatchButNotPrefixSelection(t *testing.T) {
	home := newMember(t)
	follower := newMember(t)
	sealLegacyGroup(t, follower, legacyState{Home: home.self})
	if err := Stop(home.scope); err != nil {
		t.Fatal(err)
	}
	record := testGroupRecord(follower.scope.ID, 'a')
	publishGroupTestRecord(t, record)

	for _, now := range []bool{false, true} {
		rows, handled, err := Control(follower.scope, Live{Action: "restart", Target: "all", Now: now}, nil)
		if err != nil || handled || len(rows) != 1 || rows[0].Status != "unreachable" ||
			rows[0].Member != "group" || rows[0].ErrorCode != "GROUP_COVERAGE_INCOMPLETE" {
			t.Fatalf("expected a local batch with a group warning, now=%v: %+v, handled %v, error %v", now, rows, handled, err)
		}
	}
	if _, handled, err := Control(follower.scope, Live{Action: "restart", Target: "a"}, nil); !handled || err == nil {
		t.Fatalf("incomplete discovery allowed a prefix: handled %v, error %v", handled, err)
	}
	if _, err := follower.load(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("local restart changed the pending membership: %v", err)
	}
}

func TestMigrationImportsOnlyAfterPinnedAuthoritySealsAndKeepsRoster(t *testing.T) {
	authority := migrationTestNode(t)
	follower := migrationTestNode(t)
	roster := Roster{Revision: nonce(), Members: []Peer{authority.self, follower.self}}
	writeLegacyGroup(t, authority, legacyState{Home: authority.self, Roster: roster})
	sealLegacyGroup(t, follower, legacyState{Home: authority.self})

	if err := follower.migrate(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("unsealed authority was accepted: %v", err)
	}
	if _, err := follower.load(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("follower has an active roster before import: %v", err)
	}
	if err := authority.sealMigration(); err != nil {
		t.Fatal(err)
	}
	if err := follower.migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := authority.callRemote(authority.self, request{Action: serviceShutdown}); err != nil {
		t.Fatal(err)
	}
	if err := follower.migrate(); err != nil {
		t.Fatalf("already imported follower needs its old authority: %v", err)
	}

	for _, member := range []*node{authority, follower} {
		current, err := member.load()
		if err != nil || !sameRoster(current.Roster, roster) {
			t.Fatalf("%v lost the original revision, routes, or keys: %+v, %v", member.self, current.Roster, err)
		}
	}
}

func TestMigrationLeavesDepartedHomeAndRevokedFollowersStandalone(t *testing.T) {
	authority := migrationTestNode(t)
	follower := migrationTestNode(t)
	revoked := migrationTestNode(t)
	roster := Roster{Revision: nonce(), Members: []Peer{follower.self}}
	sealLegacyGroup(t, authority, legacyState{
		Home: authority.self, Roster: roster,
		Revoked: map[string]bool{authority.self.Key: true, revoked.self.Key: true},
	})
	sealLegacyGroup(t, follower, legacyState{Home: authority.self})
	sealLegacyGroup(t, revoked, legacyState{Home: authority.self})

	if err := follower.migrate(); err != nil {
		t.Fatal(err)
	}
	if err := revoked.migrate(); err != nil {
		t.Fatal(err)
	}
	current, err := follower.load()
	if err != nil || !sameRoster(current.Roster, roster) {
		t.Fatalf("surviving member lost its original roster: %+v, %v", current.Roster, err)
	}

	for _, departed := range []*node{authority, revoked} {
		current, err := departed.load()
		if err != nil || len(current.Roster.Members) != 1 || current.Roster.Members[0] != departed.self {
			t.Fatalf("expected a standalone roster for %v: %+v, %v", departed.self, current.Roster, err)
		}
	}
}

func TestMigrationDoesNotImportRevisionThatAlreadyRemovedFollower(t *testing.T) {
	authority := migrationTestNode(t)
	departing := migrationTestNode(t)
	oldRoster := Roster{Revision: nonce(), Members: []Peer{authority.self, departing.self}}
	sealLegacyGroup(t, authority, legacyState{Home: authority.self, Roster: oldRoster})
	sealLegacyGroup(t, departing, legacyState{Home: authority.self})
	if err := authority.update(func(current *state) error {
		current.Roster = authority.standalone().Roster
		current.Removed = map[string]string{oldRoster.Revision: departing.self.Key}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := departing.migrate(); err != nil {
		t.Fatal(err)
	}
	current, err := departing.load()
	if err != nil || len(current.Roster.Members) != 1 || current.Roster.Members[0] != departing.self {
		t.Fatalf("late import re-enrolled a removed member: %+v, %v", current.Roster, err)
	}
}

func TestMigrationRecoversCommittedLegacyJoinAndRedirectsFormerFollowers(t *testing.T) {
	coordinator := migrationTestNode(t)
	prepared := migrationTestNode(t)
	follower := migrationTestNode(t)
	local := Roster{Revision: nonce(), Members: []Peer{prepared.self, follower.self}}
	remote := Roster{Revision: nonce(), Members: []Peer{coordinator.self}}
	joined := Roster{Revision: nonce(), Members: []Peer{coordinator.self, prepared.self, follower.self}}
	attempt := nonce()
	sealLegacyGroup(t, prepared, legacyState{Home: prepared.self, Roster: local, Pending: &legacyExchange{
		Stage: "prepared", Local: local, Remote: remote,
		Offer: legacyEndpoint{Peer: coordinator.self}, Reply: legacyEndpoint{Peer: prepared.self, ID: attempt},
	}})
	sealLegacyGroup(t, follower, legacyState{Home: prepared.self})
	sealLegacyGroup(t, coordinator, legacyState{
		Home: coordinator.self, Roster: joined,
		Decisions: map[string]legacyDecision{attempt: {Peer: prepared.self.Key, Committed: true}},
	})

	if _, err := follower.callRemote(coordinator.self, request{Action: migrationDecision, Attempt: attempt}); err == nil {
		t.Fatal("decision was exposed to a caller outside the prepared transaction")
	}
	if err := follower.migrate(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("prepared home exported an unresolved roster: %v", err)
	}
	for _, member := range []*node{prepared, follower} {
		if err := member.migrate(); err != nil {
			t.Fatal(err)
		}
		current, err := member.load()
		if err != nil || !sameRoster(current.Roster, joined) {
			t.Fatalf("committed join not recovered for %v: %+v, %v", member.self, current.Roster, err)
		}
	}
}

func TestMigrationKeepsPreparedMemberFrozenWithoutDurableDecision(t *testing.T) {
	coordinator := migrationTestNode(t)
	prepared := migrationTestNode(t)
	left := Roster{Revision: nonce(), Members: []Peer{coordinator.self}}
	right := Roster{Revision: nonce(), Members: []Peer{prepared.self}}
	sealLegacyGroup(t, coordinator, legacyState{Home: coordinator.self, Roster: left})
	sealLegacyGroup(t, prepared, legacyState{Home: prepared.self, Roster: right, Pending: &legacyExchange{
		Stage: "prepared", Local: right, Remote: left,
		Offer: legacyEndpoint{Peer: coordinator.self}, Reply: legacyEndpoint{Peer: prepared.self, ID: nonce()},
	}})

	if err := prepared.migrate(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("guessed the outcome of an unknown decision: %v", err)
	}
	if _, err := prepared.load(); !errors.Is(err, errMigrationNeeded) {
		t.Fatalf("unknown decision did not freeze the prepared member: %v", err)
	}
}

func TestMigrationAbortsLegacyApprovalThatNeverCommitted(t *testing.T) {
	coordinator := migrationTestNode(t)
	prepared := migrationTestNode(t)
	left := Roster{Revision: nonce(), Members: []Peer{coordinator.self}}
	right := Roster{Revision: nonce(), Members: []Peer{prepared.self}}
	offer := legacyEndpoint{Peer: coordinator.self}
	response := legacyEndpoint{Peer: prepared.self, ID: nonce()}
	sealLegacyGroup(t, coordinator, legacyState{Home: coordinator.self, Roster: left, Pending: &legacyExchange{
		Stage: "approved", Local: left, Remote: right, Offer: offer, Reply: response,
	}})
	sealLegacyGroup(t, prepared, legacyState{Home: prepared.self, Roster: right, Pending: &legacyExchange{
		Stage: "prepared", Local: right, Remote: left, Offer: offer, Reply: response,
	}})

	if err := prepared.migrate(); err != nil {
		t.Fatal(err)
	}
	current, err := prepared.load()
	if err != nil || !sameRoster(current.Roster, right) {
		t.Fatalf("approval without a commit changed the previous membership: %+v, %v", current.Roster, err)
	}
}

func TestMigrationServesHistoricalRedirectBeforeOwnImport(t *testing.T) {
	formerHome := migrationTestNode(t)
	follower := migrationTestNode(t)
	successor := migrationTestNode(t)
	roster := Roster{Revision: nonce(), Members: []Peer{successor.self, formerHome.self, follower.self}}
	sealLegacyGroup(t, formerHome, legacyState{
		Home: successor.self, Forward: map[string]Peer{follower.self.Key: successor.self},
	})
	sealLegacyGroup(t, follower, legacyState{Home: formerHome.self})
	sealLegacyGroup(t, successor, legacyState{Home: successor.self, Roster: roster})

	if err := follower.migrate(); err != nil {
		t.Fatal(err)
	}
	current, err := follower.load()
	if err != nil || !sameRoster(current.Roster, roster) {
		t.Fatalf("redirect from incomplete service did not preserve membership: %+v, %v", current.Roster, err)
	}
}

func migrationTestNode(t *testing.T) *node {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	scope := isolatedGroupScope(t)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	current, err := newIdentity(scope, directory, listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	config, err := current.tlsConfig("")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- current.serve(tls.NewListener(listener, config)) }()
	t.Cleanup(func() {
		_ = listener.Close()
		if err := <-closed; err != nil {
			t.Error(err)
		}
	})
	return current
}

func writeLegacyGroup(t *testing.T, current *node, old legacyState) {
	t.Helper()
	old.Owner = current.self.Key
	if err := linux.WritePrivateJSON(filepath.Join(current.dir, "state.json"), old); err != nil {
		t.Fatal(err)
	}
}

func sealLegacyGroup(t *testing.T, current *node, old legacyState) {
	t.Helper()
	writeLegacyGroup(t, current, old)
	if err := current.sealMigration(); err != nil {
		t.Fatal(err)
	}
}
