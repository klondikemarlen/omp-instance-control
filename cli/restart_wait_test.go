package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

type restartWaitTransport struct {
	readRecords func() ([]protocol.Record, error)
	request     func(protocol.Record, protocol.Request) (protocol.Response, error)
}

func (transport restartWaitTransport) ReadRecords() ([]protocol.Record, error) {
	return transport.readRecords()
}

func (transport restartWaitTransport) Request(_ context.Context, record protocol.Record, request protocol.Request) (protocol.Response, error) {
	return transport.request(record, request)
}

type restartExitWaitTransport struct {
	restartWaitTransport
	exited func(instanceID, operationID string) bool
}

func (transport restartExitWaitTransport) RestartExited(instanceID, operationID string) bool {
	return transport.exited(instanceID, operationID)
}

func acceptedRestartRow(record protocol.Record, operationID string) Row {
	return Row{
		Record:     &record,
		InstanceID: record.InstanceID,
		Status:     "accepted",
		Data:       &protocol.Data{OperationID: &operationID},
	}
}

func replacementRecord(instanceID string, pid int, operationID, previousInstanceID string) protocol.Record {
	record := clientRecord(instanceID)
	record.PID = pid
	record.LastRestart = &protocol.Restart{
		OperationID:        operationID,
		PreviousInstanceID: previousInstanceID,
	}
	return record
}

func statusResponse(request protocol.Request, data *protocol.Data) protocol.Response {
	return protocol.Response{
		Version:    protocol.Version,
		InstanceID: request.InstanceID,
		RequestID:  request.RequestID,
		OK:         true,
		Data:       data,
	}
}

func TestWaitForRestartsCompletesOnlyAfterCorrelatedReplacementIsLive(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "restart-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 11, operationID, original.InstanceID)
	liveStatus := &protocol.Data{
		Version:    protocol.Version,
		InstanceID: candidate.InstanceID,
		PID:        candidate.PID,
		State:      "running",
		LastRestart: &protocol.Restart{
			OperationID:        operationID,
			PreviousInstanceID: original.InstanceID,
		},
	}
	acknowledgement := acceptedRestartRow(original, operationID)
	requests := 0
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			requests++
			if request.Action != "status" || record.InstanceID != candidate.InstanceID {
				t.Fatalf("wait issued a non-candidate status request: record=%q request=%#v", record.InstanceID, request)
			}
			return statusResponse(request, liveStatus), nil
		},
	}
	withExitEvidence := restartExitWaitTransport{
		restartWaitTransport: transport,
		exited: func(string, string) bool {
			return true
		},
	}
	var progressStatuses []string

	rows, err := WaitForRestarts(context.Background(), withExitEvidence, []Row{acknowledgement}, func(progress []Row) {
		progressStatuses = append(progressStatuses, progress[0].Status)
	})
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("status probe count = %d, want one live replacement probe", requests)
	}
	if len(rows) != 1 || rows[0].Status != "restarted" || rows[0].InstanceID != original.InstanceID {
		t.Fatalf("restart did not complete against the original target: %#v", rows)
	}
	if rows[0].Data.InstanceID != candidate.InstanceID || rows[0].Data.LastRestart.OperationID != operationID || rows[0].Data.LastRestart.PreviousInstanceID != original.InstanceID {
		t.Fatalf("completion did not retain the correlated live status: %#v", rows[0].Data)
	}
	if len(progressStatuses) != 2 || progressStatuses[0] != "waiting" || progressStatuses[1] != "restarted" {
		t.Fatalf("progress did not report initialization and completion: %#v", progressStatuses)
	}
}

func TestEmergencyRestartObservesReplacementWithoutProbingStalledOriginal(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	const replacementID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var operationID string
	discoveryReads := 0
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			discoveryReads++
			if discoveryReads <= 2 {
				return []protocol.Record{original}, nil
			}
			candidate := replacementRecord(replacementID, 11, operationID, original.InstanceID)
			return []protocol.Record{candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			switch {
			case request.Action == "restart-now" && record.InstanceID == original.InstanceID:
				operationID = request.RequestID
				return statusResponse(request, &protocol.Data{
					State:       "accepted",
					OperationID: &operationID,
				}), nil
			case request.Action == "status" && record.InstanceID == replacementID:
				return statusResponse(request, &protocol.Data{
					InstanceID:  record.InstanceID,
					PID:         record.PID,
					State:       "running",
					LastRestart: record.LastRestart,
				}), nil
			default:
				return protocol.Response{}, fmt.Errorf("unexpected request %q for %s", request.Action, record.InstanceID)
			}
		},
	}

	accepted, err := RestartNowInstances(transport, false, original.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := WaitForRestarts(ctx, transport, accepted, nil)

	if err != nil || len(rows) != 1 || rows[0].Status != "restarted" || rows[0].Data.InstanceID != replacementID {
		t.Fatalf("emergency restart did not observe its replacement: rows=%#v err=%v", rows, err)
	}
}

func TestRestartRefusalOnlyEndsObservationOfMatchingOperation(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	row := acceptedRestartRow(original, "requested")
	prepareAcceptedRestart(&row)
	snapshot := indexRestartRecords([]protocol.Record{original})
	refused := "earlier"
	transport := restartWaitTransport{
		request: func(_ protocol.Record, request protocol.Request) (protocol.Response, error) {
			return statusResponse(request, &protocol.Data{InstanceID: original.InstanceID, RefusedRestartOperationID: refused}), nil
		},
	}
	if observed := observeRestart(context.Background(), transport, row, snapshot); observed.Status != "waiting" {
		t.Fatalf("unrelated refusal ended observation: %#v", observed)
	}
	refused = "requested"
	if observed := observeRestart(context.Background(), transport, row, snapshot); observed.Status != "failed" || observed.ErrorCode != "NATIVE_RESTART_REFUSED" {
		t.Fatalf("original refused restart but observer returned %#v", observed)
	}
}

func TestWaitForRestartsDoesNotCompleteOnMismatchedOperation(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 11, "different-operation", original.InstanceID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{original, candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			requests++
			if request.Action != "status" || record.InstanceID != original.InstanceID {
				t.Fatalf("mismatched candidate was treated as a replacement: record=%q request=%#v", record.InstanceID, request)
			}
			cancel()
			return statusResponse(request, &protocol.Data{InstanceID: original.InstanceID, PID: original.PID, State: "running"}), nil
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || len(rows) != 1 || rows[0].Status != "waiting" {
		t.Fatalf("mismatched operation proved completion: rows=%#v err=%v", rows, err)
	}
	if requests != 1 {
		t.Fatalf("wait issued %d requests, want only the original status probe", requests)
	}
}

func TestWaitForRestartsDoesNotCompleteOnMismatchedPreviousInstance(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 11, operationID, "cccccccccccccccccccccccccccccccc")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{original, candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			if request.Action != "status" || record.InstanceID != original.InstanceID {
				t.Fatalf("candidate with a mismatched previous ID was probed: record=%q request=%#v", record.InstanceID, request)
			}
			cancel()
			return statusResponse(request, &protocol.Data{InstanceID: original.InstanceID, PID: original.PID, State: "running"}), nil
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || rows[0].Status != "waiting" {
		t.Fatalf("mismatched previous instance proved completion: rows=%#v err=%v", rows, err)
	}
}

func TestWaitForRestartsAcceptsCorrelatedReplacementWithReusedPID(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", original.PID, operationID, original.InstanceID)
	liveStatus := &protocol.Data{
		InstanceID: candidate.InstanceID,
		PID:        candidate.PID,
		LastRestart: &protocol.Restart{
			OperationID:        operationID,
			PreviousInstanceID: original.InstanceID,
		},
	}
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{original, candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			if record.InstanceID != candidate.InstanceID || request.Action != "status" {
				t.Fatalf("same-PID replacement was not status-probed: record=%q request=%#v", record.InstanceID, request)
			}
			return statusResponse(request, liveStatus), nil
		},
	}

	rows, err := WaitForRestarts(context.Background(), transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if err != nil || len(rows) != 1 || rows[0].Status != "restarted" || rows[0].Data.InstanceID != candidate.InstanceID {
		t.Fatalf("matching replacement with reused PID was not accepted: rows=%#v err=%v", rows, err)
	}
}

func TestWaitForRestartsRejectsMismatchedLiveRestartMetadata(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 11, operationID, original.InstanceID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			if request.Action != "status" || record.InstanceID != candidate.InstanceID {
				t.Fatalf("candidate was not status-probed: record=%q request=%#v", record.InstanceID, request)
			}
			cancel()
			return statusResponse(request, &protocol.Data{
				InstanceID: candidate.InstanceID,
				PID:        candidate.PID,
				LastRestart: &protocol.Restart{
					OperationID:        operationID,
					PreviousInstanceID: "cccccccccccccccccccccccccccccccc",
				},
			}), nil
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || rows[0].Status != "unknown" {
		t.Fatalf("mismatched live restart metadata was not kept from success: rows=%#v err=%v", rows, err)
	}
}

func TestWaitForRestartsKeepsWaitingForADeadReplacement(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	candidate := replacementRecord("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 11, operationID, original.InstanceID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			return []protocol.Record{candidate}, nil
		},
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			requests++
			if request.Action != "status" || record.InstanceID != candidate.InstanceID {
				t.Fatalf("dead replacement was not status-probed: record=%q request=%#v", record.InstanceID, request)
			}
			cancel()
			return protocol.Response{}, syscall.ENOENT
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || len(rows) != 1 || rows[0].Status != "restarting" {
		t.Fatalf("dead replacement was reported complete or failed: rows=%#v err=%v", rows, err)
	}
	if requests != 1 {
		t.Fatalf("status probe count = %d, want one", requests)
	}
}

func TestWaitForRestartsConfirmsOnlyExactExplicitExit(t *testing.T) {
	exited := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	pending := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab")
	const operationID = "accepted-operation"
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	transport := restartExitWaitTransport{
		restartWaitTransport: restartWaitTransport{
			readRecords: func() ([]protocol.Record, error) {
				return []protocol.Record{exited}, nil
			},
			request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
				if record.InstanceID != exited.InstanceID || request.Action != "status" {
					t.Fatalf("unexpected request %q for %q", request.Action, record.InstanceID)
				}
				return protocol.Response{}, syscall.ECONNREFUSED
			},
		},
		exited: func(instanceID, requestedOperationID string) bool {
			return instanceID == exited.InstanceID && requestedOperationID == operationID ||
				instanceID == pending.InstanceID && requestedOperationID == "previous-operation"
		},
	}
	accepted := []Row{acceptedRestartRow(exited, operationID), acceptedRestartRow(pending, operationID)}

	rows, err := WaitForRestarts(ctx, transport, accepted, func(progress []Row) {
		if progress[0].Status == "exited" && progress[1].Status == "restarting" {
			cancel()
		}
	})

	if !errors.Is(err, context.Canceled) || rows[0].Status != "exited" || rows[1].Status != "restarting" {
		t.Fatalf("exact evidence must complete only the exited row: rows=%#v err=%v", rows, err)
	}
	if rows[0].InstanceID != exited.InstanceID || rows[0].Error != "" || rows[0].ErrorCode != "" {
		t.Fatalf("explicit exit did not retain the original as a non-failure: %#v", rows[0])
	}
}

func TestWaitForRestartsReportsEndpointGapAndBusyWaiting(t *testing.T) {
	t.Run("endpoint gap", func(t *testing.T) {
		original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		operationID := "accepted-operation"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		transport := restartWaitTransport{
			readRecords: func() ([]protocol.Record, error) { return nil, nil },
			request: func(protocol.Record, protocol.Request) (protocol.Response, error) {
				t.Fatal("endpoint gap should not trigger a request")
				return protocol.Response{}, nil
			},
		}
		var progressStatuses []string
		rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, func(progress []Row) {
			progressStatuses = append(progressStatuses, progress[0].Status)
			if progress[0].Status == "restarting" {
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) || rows[0].Status != "restarting" {
			t.Fatalf("endpoint gap was not reported as restarting: rows=%#v err=%v", rows, err)
		}
		if len(progressStatuses) != 2 || progressStatuses[0] != "waiting" || progressStatuses[1] != "restarting" {
			t.Fatalf("endpoint gap progress was not reported: %#v", progressStatuses)
		}
	})

	t.Run("busy original", func(t *testing.T) {
		original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		operationID := "accepted-operation"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		transport := restartWaitTransport{
			readRecords: func() ([]protocol.Record, error) { return []protocol.Record{original}, nil },
			request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
				if request.Action != "status" || record.InstanceID != original.InstanceID {
					t.Fatalf("busy wait sent unexpected request: record=%q request=%#v", record.InstanceID, request)
				}
				cancel()
				return statusResponse(request, &protocol.Data{InstanceID: original.InstanceID, PID: original.PID, State: "running"}), nil
			},
		}
		withExitEvidence := restartExitWaitTransport{
			restartWaitTransport: transport,
			exited: func(string, string) bool {
				t.Fatal("a live original must not be classified from exit evidence")
				return false
			},
		}
		rows, err := WaitForRestarts(ctx, withExitEvidence, []Row{acceptedRestartRow(original, operationID)}, nil)
		if !errors.Is(err, context.Canceled) || rows[0].Status != "waiting" {
			t.Fatalf("live original did not remain waiting: rows=%#v err=%v", rows, err)
		}
	})
}

func TestWaitForRestartsTreatsClosingSourceAsTransient(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) { return []protocol.Record{original}, nil },
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			cancel()
			return protocol.Response{
				Version:    protocol.Version,
				InstanceID: request.InstanceID,
				RequestID:  request.RequestID,
				Error:      &protocol.Error{Code: "INSTANCE_CLOSING", Message: "closing"},
			}, nil
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || rows[0].Status != "restarting" {
		t.Fatalf("closing original was not a transient restarting phase: rows=%#v err=%v", rows, err)
	}
}

func TestWaitForRestartsTreatsClosingStatusConnectionsAsTransient(t *testing.T) {
	for _, testCase := range []struct {
		name string
		err  error
	}{
		{name: "connection reset", err: syscall.ECONNRESET},
		{name: "broken pipe", err: syscall.EPIPE},
		{name: "peer closed", err: io.EOF},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			transport := restartWaitTransport{
				readRecords: func() ([]protocol.Record, error) {
					return []protocol.Record{original}, nil
				},
				request: func(protocol.Record, protocol.Request) (protocol.Response, error) {
					return protocol.Response{}, fmt.Errorf("status connection closed: %w", testCase.err)
				},
			}

			rows, err := WaitForRestarts(ctx, transport, []Row{acceptedRestartRow(original, "operation")}, func(progress []Row) {
				if progress[0].Status == "restarting" {
					cancel()
				}
			})
			if !errors.Is(err, context.Canceled) || rows[0].Status != "restarting" {
				t.Fatalf("closing status connection must stay pending, got rows=%#v err=%v", rows, err)
			}
		})
	}
}

func TestWaitForRestartsPreservesPeerFailuresAndNeverReplaysRestart(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	operationID := "accepted-operation"
	failure := Row{
		InstanceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Status:     "failed",
		Error:      "request rejected",
		ErrorCode:  "NOT_READY",
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) { return []protocol.Record{original}, nil },
		request: func(record protocol.Record, request protocol.Request) (protocol.Response, error) {
			requests++
			if request.Action != "status" || record.InstanceID != original.InstanceID {
				t.Fatalf("wait replayed or retargeted a host request: record=%q request=%#v", record.InstanceID, request)
			}
			cancel()
			return statusResponse(request, &protocol.Data{InstanceID: original.InstanceID, PID: original.PID, State: "running"}), nil
		},
	}

	rows, err := WaitForRestarts(ctx, transport, []Row{failure, acceptedRestartRow(original, operationID)}, nil)
	if !errors.Is(err, context.Canceled) || len(rows) != 2 {
		t.Fatalf("wait did not return current outcomes on cancellation: rows=%#v err=%v", rows, err)
	}
	if rows[0].Status != failure.Status || rows[0].Error != failure.Error || rows[0].ErrorCode != failure.ErrorCode {
		t.Fatalf("peer request failure was not preserved: %#v", rows[0])
	}
	if rows[1].Status != "waiting" || rows[1].InstanceID != original.InstanceID {
		t.Fatalf("accepted peer did not retain its pending state: %#v", rows[1])
	}
	if requests != 1 {
		t.Fatalf("wait request count = %d, want one status request and no restart replay", requests)
	}
}

func TestWaitForRestartsMissingOperationIDBecomesUnknown(t *testing.T) {
	original := clientRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	transport := restartWaitTransport{
		readRecords: func() ([]protocol.Record, error) {
			t.Fatal("unknown acknowledgement must not be polled")
			return nil, nil
		},
		request: func(protocol.Record, protocol.Request) (protocol.Response, error) {
			t.Fatal("unknown acknowledgement must not trigger a request")
			return protocol.Response{}, nil
		},
	}
	rows, err := WaitForRestarts(context.Background(), transport, []Row{{
		Record:     &original,
		InstanceID: original.InstanceID,
		Status:     "accepted",
		Data:       &protocol.Data{},
	}}, nil)
	if err != nil || len(rows) != 1 || rows[0].Status != "unknown" || rows[0].Error == "" {
		t.Fatalf("missing operation ID was not reported truthfully: rows=%#v err=%v", rows, err)
	}
}
