package group

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestAccountHeadingsDoNotMergeIdenticalNamesOrTrustInvalidLabels(t *testing.T) {
	first := strings.Repeat("a", 64)
	second := "aaaa" + strings.Repeat("b", 60)
	third := strings.Repeat("c", 64)
	members := []memberSnapshot{
		{transport: memberTransport{peer: Peer{Key: first}}, name: "bob@host:work"},
		{transport: memberTransport{peer: Peer{Key: second}}, name: "bob@host:work"},
		{transport: memberTransport{peer: Peer{Key: third}}, name: "alice\nrestarted"},
	}
	nameMembers(members)
	rows := listMembers(members, false)
	if len(rows) != 3 || rows[0].Member != words(first) || rows[1].Member != words(second) ||
		rows[0].MemberName == rows[1].MemberName || !strings.HasPrefix(rows[0].MemberName, "bob@host:work · ") ||
		!strings.HasPrefix(rows[1].MemberName, "bob@host:work · ") {
		t.Fatalf("ambiguous account headings: %+v", rows)
	}
	if rows[2].Member != words(third) || !strings.HasPrefix(rows[2].Member, rows[2].MemberName+"-") ||
		strings.Count(rows[2].MemberName, "-") != 1 {
		t.Fatalf("unsafe name did not fall back to a short fingerprint: %+v", rows[2])
	}
}

func TestGroupTargetResolutionRejectsAmbiguousLaunches(t *testing.T) {
	id := strings.Repeat("a", 32)
	first := memberSnapshot{transport: memberTransport{selected: []protocol.Record{{InstanceID: id}}}}
	second := memberSnapshot{transport: memberTransport{selected: []protocol.Record{{InstanceID: id}}}}
	for _, target := range []string{"a", id} {
		if _, rows := selectMember([]memberSnapshot{first, second}, target); len(rows) != 1 || rows[0].ErrorCode != "AMBIGUOUS_INSTANCE" {
			t.Errorf("ambiguous target %q did not fail: %+v", target, rows)
		}
	}
}

func TestGroupControlWhileTheFounderIsOffline(t *testing.T) {
	founder, sender := newMember(t), newMember(t)
	confirmJoin(t, founder, sender)
	scope := isolatedGroupScope(t)
	t.Setenv("OMPI_CONTROL_ADDRESS", "127.0.0.1")
	// The Unix endpoint must fit even when testing.TempDir's test-name prefix does not.
	runtimeDir, err := os.MkdirTemp("", "ompi-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	recipient := startTestControlService(t, scope)
	confirmJoin(t, sender, recipient)

	record := testGroupRecord(scope.ID, 'a')
	deliveries := make(chan protocol.Request, 1)
	serveGroupTestLaunch(t, record, func(command protocol.Request) protocol.Response {
		switch command.Action {
		case "status":
			return protocol.Response{OK: true, Data: &protocol.Data{
				InstanceID: record.InstanceID,
				Scope:      record.Scope,
				PID:        record.PID,
				CWD:        record.CWD,
				SessionID:  record.SessionID,
				State:      "running",
			}}
		case "send":
			select {
			case deliveries <- command:
			default:
				t.Error("launch received an extra message")
			}
			return protocol.Response{OK: true, Data: &protocol.Data{
				State:     "submitted",
				MessageID: command.RequestID,
				Delivery:  command.Message.Delivery,
			}}
		case "restart-wrapper":
			return protocol.Response{Error: &protocol.Error{
				Code:    "SESSION_UNAVAILABLE",
				Message: "The current session cannot be resumed.",
			}}
		default:
			t.Errorf("unexpected launch operation: %+v", command)
			return protocol.Response{Error: &protocol.Error{
				Code:    "UNSUPPORTED_ACTION",
				Message: "Unexpected launch operation.",
			}}
		}
	})
	if err := Stop(founder.scope); err != nil {
		t.Fatal(err)
	}

	t.Run("list shows the live launch and missing member", func(t *testing.T) {
		rows, handled, err := Control(sender.scope, Live{Action: "list"}, nil)
		if err != nil || !handled {
			t.Fatalf("group list: handled %v, error %v", handled, err)
		}
		if !slices.ContainsFunc(rows, func(row cli.Row) bool {
			return row.Member == words(recipient.self.Key) && row.InstanceID == record.InstanceID && row.Status == "online"
		}) || !slices.ContainsFunc(rows, func(row cli.Row) bool {
			return row.Member == words(founder.self.Key) && row.Status == "unreachable" && row.Record == nil
		}) {
			t.Fatalf("list lost the live launch or missing member: %+v", rows)
		}
	})

	t.Run("send refuses an apparently unique prefix", func(t *testing.T) {
		rows, handled, err := Control(sender.scope, Live{Action: "send", Target: "a", Text: "partial target"}, nil)
		if err != nil || !handled || len(rows) != 2 || rows[0].ErrorCode != "GROUP_COVERAGE_INCOMPLETE" ||
			rows[1].Member != words(founder.self.Key) || rows[1].Status != "unreachable" {
			t.Fatalf("prefix did not fail closed: %+v, handled %v, error %v", rows, handled, err)
		}
		select {
		case command := <-deliveries:
			t.Fatalf("prefix reached the launch: %+v", command)
		default:
		}
	})

	t.Run("send refuses an exact ID not found on reachable peers", func(t *testing.T) {
		rows, handled, err := Control(sender.scope, Live{Action: "send", Target: strings.Repeat("b", 32), Text: "missing target"}, nil)
		if err != nil || !handled || len(rows) != 2 || rows[0].ErrorCode != "GROUP_COVERAGE_INCOMPLETE" ||
			rows[1].Member != words(founder.self.Key) || rows[1].Status != "unreachable" {
			t.Fatalf("missing launch was not reported with incomplete coverage: %+v, handled %v, error %v", rows, handled, err)
		}
	})

	t.Run("full launch ID delivers to the remote peer", func(t *testing.T) {
		rows, handled, err := Control(sender.scope, Live{Action: "send", Target: record.InstanceID, Text: "peer context"}, nil)
		if err != nil || !handled || len(rows) != 1 || rows[0].Status != "submitted" || rows[0].Member != words(recipient.self.Key) {
			t.Fatalf("full launch ID was not delivered: %+v, handled %v, error %v", rows, handled, err)
		}
		select {
		case command := <-deliveries:
			if command.InstanceID != record.InstanceID || command.ExpectedSessionID != record.SessionID ||
				command.Conversation != record.Conversation || command.Message.Text != "peer context" || command.Message.Delivery != "followUp" {
				t.Fatalf("wrong launch, conversation or message: %+v", command)
			}
		default:
			t.Fatal("remote launch did not receive the acknowledged message")
		}
	})

	t.Run("restart all distinguishes refusal from missing coverage", func(t *testing.T) {
		rows, handled, err := Control(sender.scope, Live{Action: "restart", Target: "all"}, nil)
		if err != nil || !handled || len(rows) != 2 {
			t.Fatalf("group batch: %+v, handled %v, error %v", rows, handled, err)
		}
		if !slices.ContainsFunc(rows, func(row cli.Row) bool {
			return row.Member == words(recipient.self.Key) && row.ErrorCode == "SESSION_UNAVAILABLE"
		}) || !slices.ContainsFunc(rows, func(row cli.Row) bool {
			return row.Member == words(founder.self.Key) && row.Status == "unreachable" && row.Record == nil
		}) {
			t.Fatalf("batch lost the launch's refusal or missing member: %+v", rows)
		}
	})
}

func serveGroupTestLaunch(t *testing.T, record protocol.Record, respond func(protocol.Request) protocol.Response) {
	t.Helper()
	directory := publishGroupTestRecord(t, record)
	listener, err := net.Listen("unix", filepath.Join(directory, record.InstanceID+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})

	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}

			func() {
				defer connection.Close()
				if err := connection.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Error(err)
					return
				}
				var command protocol.Request
				if err := json.NewDecoder(connection).Decode(&command); err != nil {
					t.Error(err)
					return
				}
				response := respond(command)
				response.Version = protocol.Version
				response.InstanceID = command.InstanceID
				response.RequestID = command.RequestID
				if err := json.NewEncoder(connection).Encode(response); err != nil {
					t.Error(err)
				}
			}()
		}
	}()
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
	publishGroupTestRecord(t, record)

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
	remaining, departing := newMember(t), newMember(t)
	confirmJoin(t, remaining, departing)
	before := membership(t, remaining)
	work := request{Action: "records", Member: remaining.self.Key, Revision: before.Roster.Revision, Ticket: nonce()}
	remaining.grants = map[string]*grant{work.Ticket: {target: remaining.self.Key, digest: digest(work)}}

	if err := Withdraw(remaining.scope, words(departing.self.Key), &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	if response, err := remaining.bridge(remaining.self.Key, work); err == nil || response.Records != nil {
		t.Fatal("delayed admission from the old revision succeeded after a member was withdrawn")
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

func publishGroupTestRecord(t *testing.T, record protocol.Record) string {
	t.Helper()
	runtimeDir, err := linux.RuntimeRoot()
	if err != nil {
		t.Fatal(err)
	}
	scopeDigest := sha256.Sum256([]byte(record.Scope))
	directory := filepath.Join(runtimeDir, fmt.Sprintf("%x", scopeDigest[:8]))
	if err := linux.WritePrivateJSON(filepath.Join(directory, record.InstanceID+".json"), record); err != nil {
		t.Fatal(err)
	}
	return directory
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
