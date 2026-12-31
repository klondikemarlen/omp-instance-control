package group

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const (
	// Match the local emergency observer's bounded evidence window.
	emergencyObservationTimeout = 30 * time.Second
	retainedCompletedBatches    = 16
)

// The requesting profile's service owns these results so observation survives
// terminal disconnects. The lock protects progress, not network calls.
type batch struct {
	id, caller, revision string
	rows                 []cli.Row
	pending              int
	previous             *batch
}

func (n *node) restartBatch(caller, revision string, members []memberSnapshot, now bool) reply {
	requestRestart := cli.RestartInstances
	if now {
		requestRestart = cli.RestartNowInstances
	}
	perMember := make([][]cli.Row, len(members))
	var sending sync.WaitGroup
	for index, member := range members {
		if member.err != nil {
			perMember[index] = []cli.Row{memberUnavailable(member)}
			continue
		}
		if len(member.transport.selected) == 0 {
			continue
		}
		sending.Go(func() {
			rows, _ := requestRestart(member.transport, true, "") // Uses only the frozen selection.
			fingerprint := words(member.transport.peer.Key)
			for index := range rows {
				rows[index].Member = fingerprint
				rows[index].MemberName = member.name
			}
			perMember[index] = rows
		})
	}
	sending.Wait()

	rows := slices.Concat(perMember...)
	if len(rows) == 0 {
		rows = []cli.Row{{Status: "failed", Error: "No participating instances were found."}}
	}
	current := &batch{id: nonce(), caller: caller, revision: revision, rows: rows}
	for _, part := range perMember {
		if hasAcceptedRestart(part) {
			current.pending++
		}
	}
	initial := reply{Rows: rows, Batch: current.id, Done: current.pending == 0}
	if current.pending != 0 {
		initial.Rows = slices.Clone(rows)
	}

	n.batchMu.Lock()
	current.previous = n.latest
	n.latest = current
	n.pruneBatches()
	n.batchMu.Unlock()

	offset := 0
	for index, part := range perMember {
		if hasAcceptedRestart(part) {
			transport := members[index].transport
			transport.observe = true
			go n.observeRestarts(current, offset, transport, part, now)
		}
		offset += len(part)
	}
	return initial
}

func hasAcceptedRestart(rows []cli.Row) bool {
	return slices.ContainsFunc(rows, func(row cli.Row) bool { return row.Status == "accepted" })
}

func (n *node) pruneBatches() {
	remaining := retainedCompletedBatches
	for link := &n.latest; *link != nil; {
		current := *link
		if current.pending == 0 {
			if remaining == 0 {
				*link = current.previous
				continue
			}
			remaining--
		}
		link = &current.previous
	}
}

func (n *node) observeRestarts(current *batch, offset int, transport memberTransport, rows []cli.Row, now bool) {
	ctx := context.Background()
	if now {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, emergencyObservationTimeout)
		defer cancel()
	}
	observed, err := cli.WaitForRestarts(ctx, transport, rows, func(progress []cli.Row) {
		n.batchMu.Lock()
		copy(current.rows[offset:], progress)
		n.batchMu.Unlock()
	})
	if err != nil {
		for index := range observed {
			switch observed[index].Status {
			case "waiting", "restarting":
				observed[index].Status = "unknown"
				observed[index].Error = "Stopped observing the restart without confirming a replacement: " + err.Error()
			}
		}
	}

	n.batchMu.Lock()
	copy(current.rows[offset:], observed)
	current.pending--
	n.pruneBatches()
	n.batchMu.Unlock()
}

func (n *node) batchStatus(caller, revision, id string) (reply, error) {
	n.batchMu.Lock()
	defer n.batchMu.Unlock()
	for current := n.latest; current != nil; current = current.previous {
		if current.id == id && current.caller == caller && current.revision == revision {
			return reply{Rows: slices.Clone(current.rows), Batch: id, Done: current.pending == 0}, nil
		}
	}
	return reply{}, errors.New("group restart observation is unavailable; earlier request outcomes may be unknown")
}

func (n *node) batchSummary(revision string) string {
	n.batchMu.Lock()
	defer n.batchMu.Unlock()
	if n.latest == nil || n.latest.revision != revision {
		return ""
	}

	counts := make(map[string]int)
	for _, row := range n.latest.rows {
		switch {
		case row.Status == "accepted" || row.Status == "waiting" || row.Status == "restarting":
			counts["pending"]++
		case row.Status == "unreachable" && row.Record == nil:
			counts["missing members"]++
		default:
			counts[row.Status]++
		}
	}
	var summary strings.Builder
	summary.WriteString("Latest restart batch: ")
	separator := ""
	for _, status := range []string{"restarted", "exited", "pending", "failed", "unknown", "unreachable"} {
		if count := counts[status]; count != 0 {
			fmt.Fprintf(&summary, "%s%d %s", separator, count, status)
			separator = ", "
		}
	}
	if missing := counts["missing members"]; missing != 0 {
		member := "member"
		if missing != 1 {
			member = "members"
		}
		fmt.Fprintf(&summary, "%s%d unreachable %s (launch count unknown)", separator, missing, member)
	}
	return summary.String()
}

func (transport memberTransport) RestartExited(instanceID, operationID string) bool {
	result, err := transport.dispatch(request{
		Action: "operate",
		Live:   Live{Action: "exit"},
		Command: protocol.Request{
			Version: protocol.Version, InstanceID: instanceID, RequestID: operationID, Action: "restart-wrapper",
		},
	})
	return err == nil && result.Exited
}

func checkObservedSession(selected []protocol.Record, record protocol.Record, data *protocol.Data) error {
	for _, original := range selected {
		if original.InstanceID == record.InstanceID && original.Conversation != record.Conversation {
			return errors.New("the original launch changed conversations before its restart could be confirmed")
		}
		if record.LastRestart == nil || record.LastRestart.PreviousInstanceID != original.InstanceID {
			continue
		}
		if record.Scope != original.Scope || record.SessionID != original.SessionID || record.CWD != original.CWD ||
			data.Scope != record.Scope || data.SessionID != record.SessionID || data.CWD != record.CWD {
			return errors.New("the replacement does not confirm the original profile, conversation and directory")
		}
	}
	return nil
}
