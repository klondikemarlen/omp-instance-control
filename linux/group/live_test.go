package group

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestGroupTargetResolutionRejectsAmbiguousAndIncompleteSnapshots(t *testing.T) {
	first := memberSnapshot{transport: memberTransport{selected: []protocol.Record{{InstanceID: strings.Repeat("a", 32)}}}}
	second := memberSnapshot{transport: memberTransport{selected: []protocol.Record{{InstanceID: "a" + strings.Repeat("b", 31)}}}}
	if _, rows := selectMember([]memberSnapshot{first, second}, "a"); len(rows) != 1 || rows[0].ErrorCode != "AMBIGUOUS_INSTANCE" {
		t.Fatalf("ambiguous group prefix did not fail: %+v", rows)
	}
	second.err = errors.New("peer is offline")
	if _, rows := selectMember([]memberSnapshot{first, second}, first.transport.selected[0].InstanceID); len(rows) != 2 ||
		rows[0].ErrorCode != "GROUP_COVERAGE_INCOMPLETE" || rows[1].Status != "unreachable" {
		t.Fatalf("incomplete group discovery did not fail closed: %+v", rows)
	}
}

func TestGroupBridgeFencesReadsAndRechecksConversationBeforeDelivery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", root)
	scope := protocol.Scope{ID: "bridge-test"}
	local, err := linux.NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	self := Peer{Key: strings.Repeat("ab", 32), Address: "127.0.0.1:31001"}
	n := &node{local: local, scope: scope, dir: filepath.Join(root, "group"), self: self}
	s := n.standalone()
	if err := n.save(s); err != nil {
		t.Fatal(err)
	}

	record := testGroupRecord(scope.ID, 'a')
	runtimeDir, err := linux.RuntimeRoot()
	if err != nil {
		t.Fatal(err)
	}
	scopeDigest := sha256.Sum256([]byte(scope.ID))
	if err := linux.WritePrivateJSON(filepath.Join(runtimeDir, fmt.Sprintf("%x", scopeDigest[:8]), record.InstanceID+".json"), record); err != nil {
		t.Fatal(err)
	}

	query := request{Action: "records", Ticket: nonce(), Revision: s.Roster.Revision, Member: self.Key}
	n.grants = map[string]*grant{query.Ticket: {target: self.Key, digest: digest(query)}}
	result, err := n.handle(self.Key, query)
	if err != nil || len(result.Records) != 1 || result.Records[0].InstanceID != record.InstanceID {
		t.Fatalf("fresh admitted discovery failed: %+v, %v", result.Records, err)
	}
	if result, err := n.handle(self.Key, query); err == nil || len(result.Records) != 0 {
		t.Fatalf("replayed admission exposed local discovery: %+v, %v", result.Records, err)
	}

	selected := record
	selected.Conversation = strings.Repeat("2", 32)
	command, err := protocol.CreateMessageRequest(selected.InstanceID, "peer context", "steer")
	if err != nil {
		t.Fatal(err)
	}
	command.ExpectedSessionID, command.Conversation = selected.SessionID, selected.Conversation
	result, err = n.dispatch(self.Key, self, s.Roster.Revision, request{
		Action: "operate", Live: Live{Action: "steer"}, Record: selected, Command: command,
	})
	if err != nil || result.Response.OK || result.Response.Error == nil || result.Response.Error.Code != "CONVERSATION_CHANGED" {
		t.Fatalf("selected generation did not fence delivery: %+v, %v", result.Response, err)
	}
}

func TestGroupWithdrawalFencesAnInFlightAdmission(t *testing.T) {
	home, member := newMember(t), newMember(t)
	confirmJoin(t, home, member)
	before := membership(t, home)
	work := request{Action: "records", Member: member.self.Key, Revision: before.Roster.Revision, Ticket: nonce()}
	home.grants = map[string]*grant{work.Ticket: {target: home.self.Key, digest: digest(work)}}

	if err := Withdraw(home.scope, words(member.self.Key), &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	if response, err := home.bridge(home.self.Key, work); err == nil || response.Records != nil {
		t.Fatal("delayed admission succeeded after the member was withdrawn")
	}
}

func TestGroupRestartObservationSurvivesReturnAndDistinguishesMemberOutcomes(t *testing.T) {
	// A matching per-launch ID and a matching route must not collapse two profiles.
	release := make(chan struct{})
	allowEvidence := sync.OnceFunc(func() { close(release) })
	defer allowEvidence()
	first, firstCalls := testBatchMember(t, 'a', "restarted", release)
	second, secondCalls := testBatchMember(t, 'b', "exited", release)
	offline := memberSnapshot{transport: memberTransport{peer: Peer{Key: strings.Repeat("c", 64)}}, err: errors.New("peer is offline")}
	n := &node{}
	initial := n.restartBatch("caller", "revision", []memberSnapshot{first, second, offline}, true)
	if initial.Done || initial.Batch == "" || len(initial.Rows) != 3 ||
		initial.Rows[0].Status != "accepted" || initial.Rows[1].Status != "accepted" || initial.Rows[2].Status != "unreachable" {
		t.Fatalf("unexpected initial dispatch: %+v", initial)
	}
	if _, err := n.batchStatus("another caller", "revision", initial.Batch); err == nil {
		t.Fatal("another member could poll this caller's dispatch")
	}
	if _, err := n.batchStatus("caller", "another revision", initial.Batch); err == nil {
		t.Fatal("a different roster revision could poll this batch")
	}

	allowEvidence()
	finished := awaitBatch(t, n, initial.Batch)
	if finished.Rows[0].Status != "restarted" || finished.Rows[1].Status != "exited" || finished.Rows[2].Status != "unreachable" ||
		firstCalls.Load() != 1 || secondCalls.Load() != 1 {
		t.Fatalf("incorrect batch result or duplicate restart handoff: %+v, calls %d/%d", finished.Rows, firstCalls.Load(), secondCalls.Load())
	}
	if summary := n.batchSummary("revision"); !strings.Contains(summary, "1 restarted, 1 exited, 1 unreachable member (launch count unknown)") {
		t.Fatalf("latest batch summary lost coverage or outcome: %q", summary)
	}
}

func TestGroupRestartDoesNotRetryWhenAcknowledgementIsLost(t *testing.T) {
	record := testGroupRecord("member", 'a')
	calls := 0
	transport := memberTransport{
		peer:     Peer{Key: strings.Repeat("a", 64)},
		selected: []protocol.Record{record},
		dispatch: func(r request) (reply, error) {
			calls++
			if r.Live.Action != "restart" {
				t.Errorf("unacknowledged restart was incorrectly observed: %+v", r)
			}
			return reply{}, errors.New("bridge connection closed")
		},
	}
	result := (&node{}).restartBatch("caller", "revision", []memberSnapshot{{transport: transport}}, false)
	if !result.Done || len(result.Rows) != 1 || result.Rows[0].Status != "unknown" || calls != 1 {
		t.Fatalf("lost acknowledgement did not remain unknown after a single handoff: %+v, calls %d", result, calls)
	}
}

func TestGroupRestartCannotConfirmReplacementInDifferentConversation(t *testing.T) {
	release := make(chan struct{})
	close(release)
	member, calls := testBatchMember(t, 'a', "wrong conversation", release)
	n := &node{}
	initial := n.restartBatch("caller", "revision", []memberSnapshot{member}, true)
	finished := awaitBatch(t, n, initial.Batch)
	if len(finished.Rows) != 1 || finished.Rows[0].Status != "unknown" || calls.Load() != 1 {
		t.Fatalf("mismatched live replacement was counted or retried: %+v, calls %d", finished.Rows, calls.Load())
	}
}

func testGroupRecord(scope string, id rune) protocol.Record {
	return protocol.Record{
		Version: protocol.Version, InstanceID: strings.Repeat(string(id), 32), Scope: scope, PID: 123,
		SessionID: "session", Conversation: strings.Repeat("1", 32), CWD: "/project", State: "running", LauncherManaged: true,
	}
}

func testBatchMember(t *testing.T, memberID rune, outcome string, release <-chan struct{}) (memberSnapshot, *atomic.Int32) {
	t.Helper()
	var handoffs atomic.Int32
	var operationID string
	original := testGroupRecord(string(memberID), 'a')
	replacement := testGroupRecord(original.Scope, 'b')
	if outcome == "wrong conversation" {
		replacement.SessionID = "other-session"
	}
	member := memberTransport{
		peer:     Peer{Key: strings.Repeat(string(memberID), 64), Address: "127.0.0.1:31001"},
		selected: []protocol.Record{original},
		dispatch: func(r request) (reply, error) {
			response := protocol.Response{Version: protocol.Version, InstanceID: r.Command.InstanceID, RequestID: r.Command.RequestID, OK: true}
			switch {
			case r.Action == "records":
				<-release
				if outcome == "exited" {
					return reply{}, nil
				}
				replacement.LastRestart = &protocol.Restart{PreviousInstanceID: original.InstanceID, OperationID: operationID}
				return reply{Records: []protocol.Record{replacement}}, nil
			case r.Live.Action == "restart":
				handoffs.Add(1)
				if !r.Live.Now || r.Command.Action != "restart-now" || r.Command.ExpectedSessionID != original.SessionID || r.Command.Conversation != original.Conversation {
					return reply{}, fmt.Errorf("incorrect emergency handoff: %+v", r)
				}
				operationID = r.Command.RequestID
				response.Data = &protocol.Data{State: "accepted", OperationID: &operationID}
			case r.Live.Action == "exit":
				return reply{Exited: outcome == "exited" && r.Command.InstanceID == original.InstanceID && r.Command.RequestID == operationID}, nil
			case r.Live.Action == "status" && r.Command.InstanceID == replacement.InstanceID:
				response.Data = &protocol.Data{
					InstanceID: replacement.InstanceID, PID: replacement.PID, Scope: replacement.Scope, SessionID: replacement.SessionID,
					CWD: replacement.CWD, LastRestart: replacement.LastRestart,
				}
			default:
				return reply{}, fmt.Errorf("unexpected group request: %+v", r)
			}
			return reply{Response: response}, nil
		},
	}
	return memberSnapshot{transport: member}, &handoffs
}

func awaitBatch(t *testing.T, n *node, id string) reply {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		result, err := n.batchStatus("caller", "revision", id)
		if err != nil {
			t.Fatal(err)
		}
		if result.Done {
			return result
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("batch did not finish observing")
	return reply{}
}
