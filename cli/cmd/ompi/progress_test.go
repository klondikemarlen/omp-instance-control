package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestRestartProgressReportsElapsedDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		renderer := restartRenderer{startedAt: time.Now()}
		time.Sleep(9*time.Minute + 53*time.Second + 750*time.Millisecond)

		const terminalColumns = 60
		for _, header := range []string{
			progressLineText(renderer.terminalFrame(24)[0], terminalColumns-1),
			progressLineText(renderer.terminalFrame(2)[0], terminalColumns-1),
			renderer.plainFrame()[0].text,
		} {
			if !strings.Contains(header, "9m53s elapsed") {
				t.Errorf("expected elapsed observation time in restart header: %q", header)
			}
		}
	})
}

func TestRestartProgressCompletesAfterThirteenRestartsAndOneExit(t *testing.T) {
	rows := make([]cli.Row, 14)
	for index := range rows[:13] {
		rows[index].Status = "restarted"
	}
	rows[13] = cli.Row{InstanceID: "original", Status: "restarting"}
	renderer := restartRenderer{startedAt: time.Now()}
	renderer.setRows(rows)
	if header := renderer.plainFrame()[0].text; !strings.Contains(header, "13/14 restarted | 1 pending | 0 issues") {
		t.Fatalf("ordinary progress should show one pending target without exit noise: %q", header)
	}

	rows[13].Status = "exited"
	renderer.setRows(rows)
	for _, header := range []string{renderer.terminalFrame(24)[0].text, renderer.plainFrame()[0].text} {
		if !strings.Contains(header, "13/14 restarted | 1 exited | 0 pending | 0 issues") {
			t.Errorf("full progress header did not account for the exit: %q", header)
		}
	}
	if header := renderer.terminalFrame(2)[0].text; !strings.Contains(header, "13/14 restarted, 1 exited, 0 pending, 0 issues") {
		t.Errorf("compact progress header did not account for the exit: %q", header)
	}
	if output := strings.Join(plainLines(renderer.plainFrame()), "\n"); !strings.Contains(output, "\nExited  original\n") {
		t.Errorf("progress did not label the original target Exited: %q", output)
	}
	if code := restartExitCode(rows, true); code != 0 {
		t.Errorf("completed observation returned exit code %d", code)
	}

	rows[0].Status = "restarting"
	if code := restartExitCode(rows, true); code != 1 {
		t.Errorf("observation with an outstanding target returned exit code %d", code)
	}
	rows[0].Status = "failed"
	if code := restartExitCode(rows, true); code != 1 {
		t.Errorf("observation with a failed target returned exit code %d", code)
	}
}

func TestTruncateTerminalTextKeepsUnicodeRunesIntact(t *testing.T) {
	truncated := truncateTerminalText("猫猫猫", 5)
	if truncated != "猫.." || len(truncated) > 5 || !utf8.ValidString(truncated) {
		t.Fatalf("truncateTerminalText() = %q; want a rune-safe five-byte result", truncated)
	}
}

func TestVisibleRestartRowsPutsPendingTargetsFirstWhenLimited(t *testing.T) {
	rows := []progressLine{
		{text: "finished", status: "restarted"},
		{text: "first-pending", status: "waiting"},
		{text: "failed", status: "failed"},
		{text: "second-pending", status: "restarting"},
	}

	visible, hidden := appendVisibleRestartRows(nil, rows, 2, 2)
	if len(visible) != 2 || hidden != 2 {
		t.Fatalf("visible rows = %d, hidden = %d; want 2 visible and 2 hidden", len(visible), hidden)
	}
	if !strings.Contains(visible[0].text, "first-pending") || !strings.Contains(visible[1].text, "second-pending") {
		t.Fatalf("visible target order = [%q, %q]; want pending targets first", visible[0].text, visible[1].text)
	}
}

func TestClippedRestartRowsKeepDirectoryOrder(t *testing.T) {
	rows := []progressLine{
		{cwd: "/a", text: "first", status: "restarted"},
		{cwd: "/a", text: "second", status: "waiting"},
		{cwd: "/b", text: "third", status: "restarted"},
		{cwd: "/b", text: "fourth", status: "waiting"},
	}
	visible, hidden := appendVisibleRestartRows(nil, rows, 3, 2)
	if hidden != 1 || len(visible) != 3 || visible[0] != rows[0] || visible[1] != rows[1] || visible[2] != rows[3] {
		t.Fatalf("clipped frame = %v, %d hidden; want first, second, fourth", visible, hidden)
	}
}

func TestProgressLineKeepsProjectTailAndFailureAtNarrowWidth(t *testing.T) {
	line := progressLine{
		text:    "unreachable  aaaaaaaaaaaa",
		path:    ".../project-worktrees/issue-123-very-long-project-name",
		details: "socket missing",
	}

	text := progressLineText(line, 65)

	if len(text) > 65 || !strings.HasSuffix(text, "project-name") || !strings.Contains(text, "socket missing") {
		t.Fatalf("narrow target lost its project tail or failure context: %q", text)
	}
}

func TestShortenRestartPathKeepsUnicodeTailIntact(t *testing.T) {
	text := shortenRestartPath(".../日本語/猫猫猫", 10)
	if text != "...猫猫" || !utf8.ValidString(text) {
		t.Fatalf("shortened path = %q; want a complete Unicode tail within ten bytes", text)
	}
}

func TestRestartRendererDistinguishesSessionsSharingDirectory(t *testing.T) {
	renderer := &restartRenderer{}
	renderer.setRows([]cli.Row{
		{Status: "waiting", Record: &protocol.Record{InstanceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", CWD: "/projects/wrap", SessionID: "session-11111111"}},
		{Status: "restarted", Record: &protocol.Record{InstanceID: "cccccccccccc", CWD: "/projects/travel"}},
		{Status: "waiting", Record: &protocol.Record{InstanceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", CWD: "/projects/wrap", SessionID: "session-22222222"}},
	})

	lines := plainLines(renderer.rowLines)

	if !strings.Contains(lines[0], "/projects/travel") || !strings.Contains(lines[1], "session:11111111") || !strings.Contains(lines[2], "session:22222222") {
		t.Fatalf("sessions in the same directory are ambiguous: %q", lines)
	}
}

func TestRestartProgressGroupsDirectoriesByAccount(t *testing.T) {
	renderer := restartRenderer{startedAt: time.Now()}
	renderer.setRows([]cli.Row{
		{
			Member: "river stone fern hazel rain",
			Status: "failed",
			Record: &protocol.Record{InstanceID: "second-account", CWD: "/projects/wrap", SessionID: "session-99999999"},
			Error:  "session was not saved",
		},
		{
			Member:     "tulip bridge dune pearl earth",
			MemberName: "alice@laptop",
			Status:     "waiting",
			Record:     &protocol.Record{InstanceID: "first-wrap", CWD: "/projects/wrap", SessionID: "session-11111111"},
		},
		{
			Member:     "tulip bridge dune pearl earth",
			MemberName: "alice@laptop",
			Status:     "restarted",
			Record:     &protocol.Record{InstanceID: "first-travel", CWD: "/projects/travel"},
			Data:       &protocol.Data{InstanceID: "replacement", LastRestart: &protocol.Restart{}},
		},
		{
			Member:     "tulip bridge dune pearl earth",
			MemberName: "alice@laptop",
			Status:     "waiting",
			Record:     &protocol.Record{InstanceID: "second-wrap", CWD: "/projects/wrap", SessionID: "session-22222222"},
		},
	})

	want := "alice@laptop\n" +
		"  Restarted  first-travel -> replacement  /projects/travel\n" +
		"  Waiting  first-wrap  session:11111111  /projects/wrap\n" +
		"  Waiting  second-wrap  session:22222222  /projects/wrap\n" +
		"river stone fern hazel rain\n" +
		"  failed  second-account  session was not saved  /projects/wrap"

	lines := plainLines(renderer.plainFrame())
	if output := strings.Join(lines[1:len(lines)-2], "\n"); output != want {
		t.Fatalf("unexpected grouped restart output:\n%s\nwant:\n%s", output, want)
	}
	lines = plainLines(renderer.terminalFrame(24))
	if output := strings.Join(lines[1:len(lines)-2], "\n"); output != want {
		t.Fatalf("unexpected grouped terminal output:\n%s\nwant:\n%s", output, want)
	}
}

func TestClippedGroupRestartKeepsPendingTargetsAndAccountNames(t *testing.T) {
	renderer := restartRenderer{startedAt: time.Now()}
	renderer.setRows([]cli.Row{
		{
			Member:     "alice-fingerprint",
			MemberName: "alice@laptop",
			Status:     "restarted",
			Record:     &protocol.Record{InstanceID: "finished", CWD: "/projects/travel"},
		},
		{
			Member:     "alice-fingerprint",
			MemberName: "alice@laptop",
			Status:     "waiting",
			Record:     &protocol.Record{InstanceID: "alice-wrap", CWD: "/projects/wrap"},
		},
		{
			Member:     "bob-fingerprint",
			MemberName: "bob@desktop",
			Status:     "restarting",
			Record:     &protocol.Record{InstanceID: "bob-wrap", CWD: "/projects/wrap"},
		},
	})

	output := strings.Join(plainLines(renderer.terminalFrame(6)), "\n")
	want := " | 1 hidden\n" +
		"Waiting  alice-wrap  alice@laptop  /projects/wrap\n" +
		"Restarting  bob-wrap  bob@desktop  /projects/wrap\n"
	if !strings.Contains(output, want) || strings.Contains(output, "finished") {
		t.Fatalf("clipped restart lost a pending target or its account: %q", output)
	}
}

func TestRestartCoverageWarningDoesNotInventAnInstance(t *testing.T) {
	renderer := restartRenderer{startedAt: time.Now()}
	renderer.setRows([]cli.Row{
		{InstanceID: "local", Status: "restarted"},
		{Member: "group", Status: "unreachable", Error: "Skipped remote coverage.\x1b"},
	})

	for _, frame := range []func() []progressLine{renderer.plainFrame, func() []progressLine { return renderer.terminalFrame(10) }} {
		output := strings.Join(plainLines(frame()), "\n")
		if !strings.Contains(output, "1/1 restarted | 0 pending | 1 issue |") ||
			!strings.Contains(output, "\nGroup: Skipped remote coverage.\\u001b\nRestarted  local\n") ||
			strings.Contains(output, "unknown") || strings.Contains(output, "Possibly stale") {
			t.Fatalf("coverage warning obscured the local result or looked like an instance: %q", output)
		}
	}
	if output := plainLines(renderer.terminalFrame(2))[0]; output != "Group: Skipped remote coverage.\\u001b" {
		t.Fatalf("small terminal lost the coverage warning: %q", output)
	}
}

func TestRestartRendererRedirectedOutputIsTransitionOnly(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	renderer := newRestartRenderer(writer)
	rows := []cli.Row{{InstanceID: "target-12345", Status: "waiting"}}
	renderer.progress(rows)
	renderer.progress(rows)
	renderer.close()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}

	text := string(output)
	if strings.Contains(text, "\x1b[") {
		t.Fatalf("redirected output contains ANSI control sequences: %q", text)
	}
	if strings.Count(text, "target-12345") != 1 {
		t.Fatalf("redirected output repeated an unchanged target: %q", text)
	}
}

func TestRedirectedGroupRestartTransitionKeepsAccountAndDirectoryContext(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()

	renderer := newRestartRenderer(writer)
	rows := []cli.Row{
		{
			Member:     "alice-fingerprint",
			MemberName: "alice@laptop",
			Status:     "waiting",
			Record:     &protocol.Record{InstanceID: "alice-wrap", CWD: "/projects/wrap"},
		},
		{
			Member:     "bob-fingerprint",
			MemberName: "bob@desktop",
			Status:     "waiting",
			Record:     &protocol.Record{InstanceID: "bob-wrap", CWD: "/projects/wrap"},
		},
	}
	renderer.progress(rows)
	rows[0].Status = "restarted"
	renderer.progress(rows)
	renderer.progress(rows)
	renderer.close()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}

	text := string(output)
	if strings.Count(text, "\nalice@laptop\n  Restarted  alice-wrap  /projects/wrap\n") != 1 ||
		strings.Count(text, "bob@desktop") != 1 || strings.Count(text, "Waiting  bob-wrap") != 1 {
		t.Fatalf("redirected restart did not keep context only for the changed target: %q", text)
	}
}
