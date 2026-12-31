package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const launchIDLength = 32

type memberTransport struct {
	peer     Peer
	dispatch func(request) (reply, error)
	selected []protocol.Record
	observe  bool
}

type memberSnapshot struct {
	transport memberTransport
	name      string
	err       error
}

func (n *node) live(caller string, r request, roster Roster) (reply, error) {
	if r.Action == "batch" {
		return n.batchStatus(caller, roster.Revision, r.Batch)
	}
	if err := validateLive(r.Live); err != nil {
		return reply{}, err
	}

	members := make([]memberSnapshot, len(roster.Members))
	var gathering sync.WaitGroup
	for index, peer := range roster.Members {
		gathering.Go(func() {
			transport := memberTransport{peer: peer, dispatch: func(work request) (reply, error) {
				return n.dispatch(caller, peer, roster.Revision, work)
			}}
			result, err := transport.discover()
			transport.selected = result.Records
			members[index] = memberSnapshot{transport: transport, name: result.MemberName, err: err}
		})
	}
	gathering.Wait()
	nameMembers(members)

	switch r.Live.Action {
	case "list", "targets":
		rows := listMembers(members, r.Live.Action == "targets")
		if r.Live.Action == "list" {
			if summary := n.batchSummary(roster.Revision); summary != "" {
				rows = append(rows, cli.Row{Status: "batch", Batch: summary})
			}
		}
		return reply{Rows: rows, Done: true}, nil
	case "restart":
		if r.Live.Target == "all" {
			return n.restartBatch(caller, roster.Revision, members, r.Live.Now), nil
		}
	}

	member, rejected := selectMember(members, r.Live.Target)
	if rejected != nil {
		return reply{Rows: rejected, Done: true}, nil
	}
	if r.Live.Action == "restart" {
		return n.restartBatch(caller, roster.Revision, []memberSnapshot{member}, r.Live.Now), nil
	}
	delivery := "followUp"
	if r.Live.Action == "steer" {
		delivery = "steer"
	}
	row, err := cli.SendMessage(member.transport, r.Live.Target, r.Live.Text, delivery)
	if err != nil {
		return reply{}, err
	}
	row.Member = words(member.transport.peer.Key)
	row.MemberName = member.name
	return reply{Rows: []cli.Row{row}, Done: true}, nil
}

func validateLive(live Live) error {
	switch live.Action {
	case "list", "targets":
		if live.Target == "" && live.Text == "" && !live.Now {
			return nil
		}
	case "send", "steer":
		if !live.Now && instancePrefix(live.Target) && strings.TrimSpace(live.Text) != "" && len(live.Text) <= 16*1024 {
			return nil
		}
	case "restart":
		if live.Text == "" && (live.Target == "all" || instancePrefix(live.Target)) {
			return nil
		}
	}
	return errors.New("invalid group live operation")
}

func instancePrefix(target string) bool {
	return target != "" && len(target) <= launchIDLength && strings.Trim(target, "0123456789abcdef") == ""
}

func memberUnavailable(member memberSnapshot) cli.Row {
	return cli.Row{
		Member:     words(member.transport.peer.Key),
		MemberName: member.name,
		Status:     "unreachable",
		Error:      "Launch count unknown: " + member.err.Error(),
	}
}

func listMembers(members []memberSnapshot, targetsOnly bool) []cli.Row {
	perMember := make([][]cli.Row, len(members))
	var probing sync.WaitGroup
	for index, member := range members {
		if member.err != nil {
			perMember[index] = []cli.Row{memberUnavailable(member)}
			continue
		}
		fingerprint := words(member.transport.peer.Key)
		if len(member.transport.selected) == 0 {
			if !targetsOnly {
				perMember[index] = []cli.Row{{Member: fingerprint, MemberName: member.name, Status: "empty"}}
			}
			continue
		}
		if targetsOnly {
			for _, record := range member.transport.selected {
				perMember[index] = append(perMember[index], cli.Row{Member: fingerprint, InstanceID: record.InstanceID, Status: "online"})
			}
			continue
		}
		probing.Go(func() {
			rows, _ := cli.ListInstances(member.transport) // Reads the already-validated snapshot.
			for pos := range rows {
				rows[pos].Member = fingerprint
				rows[pos].MemberName = member.name
				rows[pos].InstanceID = rows[pos].Record.InstanceID
			}
			perMember[index] = rows
		})
	}
	probing.Wait()
	return slices.Concat(perMember...)
}

func selectMember(members []memberSnapshot, target string) (memberSnapshot, []cli.Row) {
	exact := len(target) == launchIDLength
	var match memberSnapshot
	var incomplete, ambiguous bool

	for _, member := range members {
		if member.err != nil {
			incomplete = true
			continue
		}
		for index, record := range member.transport.selected {
			if record.InstanceID != target && (exact || !strings.HasPrefix(record.InstanceID, target)) {
				continue
			}
			if match.transport.selected != nil {
				ambiguous = true
				continue
			}
			match = member
			match.transport.selected = member.transport.selected[index : index+1]
		}
	}

	matched := match.transport.selected != nil
	failure := cli.Row{InstanceID: target, Status: "failed"}
	switch {
	case ambiguous:
		failure.ErrorCode = "AMBIGUOUS_INSTANCE"
		failure.Error = "Target matches multiple group launches; no command was sent."
	case incomplete && !exact:
		failure.ErrorCode = "GROUP_COVERAGE_INCOMPLETE"
		failure.Error = "Some group members are unreachable. Use a full launch ID; no command was sent."
	case incomplete && !matched:
		failure.ErrorCode = "GROUP_COVERAGE_INCOMPLETE"
		failure.Error = "No reachable member reported that launch ID; no command was sent."
	case !matched:
		failure.Error = "No matching group instance found."
	default:
		return match, nil
	}

	rows := []cli.Row{failure}
	if incomplete {
		for _, member := range members {
			if member.err != nil {
				rows = append(rows, memberUnavailable(member))
			}
		}
	}
	return memberSnapshot{}, rows
}

func (transport memberTransport) discover() (reply, error) {
	result, err := transport.dispatch(request{Action: "records"})
	if err != nil || len(result.Records) < 2 {
		return result, err
	}
	// Member keys distinguish different profiles even when routes or launch IDs coincide.
	seen := make(map[string]bool, len(result.Records))
	result.Records = slices.DeleteFunc(result.Records, func(record protocol.Record) bool {
		duplicate := seen[record.InstanceID]
		seen[record.InstanceID] = true
		return duplicate
	})
	return result, nil
}

func (transport memberTransport) ReadRecords() ([]protocol.Record, error) {
	if transport.observe {
		result, err := transport.discover()
		return result.Records, err
	}
	return transport.selected, nil
}

func (transport memberTransport) Request(ctx context.Context, record protocol.Record, command protocol.Request) (protocol.Response, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Response{}, err
	}
	live := Live{Action: command.Action}
	switch command.Action {
	case "send":
		if command.Message.Delivery == "steer" {
			live.Action = "steer"
		}
	case "restart-wrapper", "restart-now":
		live = Live{Action: "restart", Now: command.Action == "restart-now"}
	}
	if command.Action != "status" {
		if record.Conversation == "" || record.SessionID == "" {
			return protocol.Response{}, &protocol.Error{Code: "CONVERSATION_UNVERIFIED", Message: "The target does not publish a conversation guard; update or relaunch this instance."}
		}
		command.ExpectedSessionID = record.SessionID
		command.Conversation = record.Conversation
	}
	result, err := transport.dispatch(request{Action: "operate", Live: live, Record: record, Command: command})
	if err != nil {
		return protocol.Response{}, err
	}
	response := result.Response
	if err := protocol.ValidateResponse(response, command); err != nil {
		return protocol.Response{}, fmt.Errorf("uncorrelated group acknowledgement; outcome unknown: %s", err)
	}
	if !response.OK {
		if response.Error.Code == "INSTANCE_UNREACHABLE" {
			return protocol.Response{}, fmt.Errorf("%s: %w", response.Error.Message, syscall.ENOENT)
		}
		return response, nil
	}
	if live.Action == "restart" && (response.Data.State != "accepted" || response.Data.OperationID == nil || *response.Data.OperationID != command.RequestID) {
		return protocol.Response{}, errors.New("restart acknowledgement did not identify this request; outcome unknown")
	}
	if transport.observe {
		if err := checkObservedSession(transport.selected, record, response.Data); err != nil {
			return protocol.Response{}, err
		}
	}
	return response, nil
}

// bridge accepts only the local end of an exact, single-use admission.
func (n *node) bridge(sender string, r request) (reply, error) {
	if r.Action == "records" {
		if r.Live != (Live{}) || r.Command != (protocol.Request{}) || r.Record != (protocol.Record{}) {
			return reply{}, denied
		}
		if err := n.admit(sender, r); err != nil {
			return reply{}, err
		}
		records, err := n.local.ReadRecords()
		return reply{Records: records, MemberName: n.accountName(sender)}, err
	}
	if r.Action != "operate" || !validBridgeOperation(r) {
		return reply{}, denied
	}
	if r.Live.Action == "exit" {
		if err := n.admit(sender, r); err != nil {
			return reply{}, err
		}
		return reply{Exited: n.local.RestartExited(r.Command.InstanceID, r.Command.RequestID)}, nil
	}
	if err := protocol.ValidateRecord(r.Record, n.scope); err != nil {
		return reply{}, denied
	}
	// Check membership once at the boundary to local discovery and IPC.
	if err := n.admit(sender, r); err != nil {
		return reply{}, err
	}
	current, err := n.local.ReadRecord(r.Record.InstanceID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return reply{}, err
	}
	if err != nil || current.PID != r.Record.PID {
		if r.Command.Action == "status" {
			return refuseOperation(r.Command, "INSTANCE_CLOSING", "The selected launch is no longer registered."), nil
		}
		return refuseOperation(r.Command, "INSTANCE_GONE", "The selected launch was replaced or is no longer registered."), nil
	}
	if r.Command.Action != "status" && (current.Conversation != r.Command.Conversation || current.SessionID != r.Command.ExpectedSessionID) {
		return refuseOperation(r.Command, "CONVERSATION_CHANGED", "The instance no longer has the selected conversation."), nil
	}

	// Use only the target's own current record to choose the local endpoint.
	response, err := n.local.Request(context.Background(), current, r.Command)
	if err == nil {
		return reply{Response: response}, nil
	}
	var refusal *protocol.Error
	if errors.As(err, &refusal) {
		return refuseOperation(r.Command, refusal.Code, refusal.Message), nil
	}
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) ||
		(r.Command.Action == "status" && (errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF))) {
		return refuseOperation(r.Command, "INSTANCE_UNREACHABLE", "The selected launch's endpoint is unreachable."), nil
	}
	return reply{}, err
}

func validBridgeOperation(r request) bool {
	command := r.Command
	if protocol.ValidateRequest(command) != nil || command.NativeTarget != nil || r.Live.Text != "" || r.Live.Target != "" {
		return false
	}
	if r.Live.Action == "exit" {
		return !r.Live.Now && r.Record == (protocol.Record{}) && command.Action == "restart-wrapper" && command.Conversation == ""
	}
	if command.InstanceID != r.Record.InstanceID {
		return false
	}
	switch r.Live.Action {
	case "status":
		return !r.Live.Now && command.Action == "status"
	case "send", "steer":
		if r.Live.Now || command.Action != "send" {
			return false
		}
		if (r.Live.Action == "steer") != (command.Message.Delivery == "steer") {
			return false
		}
	case "restart":
		if (r.Live.Now && command.Action != "restart-now") || (!r.Live.Now && command.Action != "restart-wrapper") {
			return false
		}
	default:
		return false
	}
	return command.Conversation != "" && command.Conversation == r.Record.Conversation && command.ExpectedSessionID == r.Record.SessionID
}

func refuseOperation(command protocol.Request, code, message string) reply {
	return reply{Response: protocol.Response{
		Version: protocol.Version, InstanceID: command.InstanceID, RequestID: command.RequestID,
		Error: &protocol.Error{Code: code, Message: message},
	}}
}
