package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmespath/go-jmespath"
	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestListQueryProjectsOnlinePeersWithoutMaskingUnreachablePeers(t *testing.T) {
	instanceID := strings.Repeat("a", 32)
	sessionTitle := "Review PR"
	rows := []cli.Row{
		{
			Record: &protocol.Record{InstanceID: instanceID},
			Status: "online",
			Data:   &protocol.Data{SessionTitle: &sessionTitle},
		},
		{
			Record: &protocol.Record{InstanceID: strings.Repeat("b", 32)},
			Status: "unreachable",
			Error:  "peer unavailable",
		},
	}
	query := jmespath.MustCompile("[?status=='online'].{id:record.instanceId, title:data.sessionTitle}")
	var output bytes.Buffer

	code, err := printListQuery(&output, rows, query)

	want := `[{"id":"` + instanceID + `","title":"Review PR"}]` + "\n"
	if code != 1 || err != nil || output.String() != want {
		t.Fatalf("got exit %d, error %v, stdout %q; want exit 1 and %q", code, err, output.String(), want)
	}
}

func TestListQueryReturnsJSONValuesWithoutWrapping(t *testing.T) {
	var data protocol.Data
	if err := json.Unmarshal([]byte(`{"sessionTitle":"Review PR","vendorField":null}`), &data); err != nil {
		t.Fatal(err)
	}
	rows := []cli.Row{
		{
			Status: "online",
			Data:   &data,
		},
	}

	for _, testCase := range []struct {
		name       string
		expression string
		want       string
	}{
		{name: "string", expression: "[0].data.sessionTitle", want: `"Review PR"`},
		{name: "number", expression: "length(@)", want: "1"},
		{name: "missing field", expression: "[0].errorCode", want: "null"},
		{name: "empty projection", expression: "[?status=='unreachable']", want: "[]"},
		{name: "raw host data", expression: "[0].data", want: `{"sessionTitle":"Review PR","vendorField":null}`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			query := jmespath.MustCompile(testCase.expression)
			var output bytes.Buffer

			code, err := printListQuery(&output, rows, query)

			if code != 0 || err != nil || output.String() != testCase.want+"\n" {
				t.Fatalf("got exit %d, error %v, stdout %q; want exit 0 and JSON %s", code, err, output.String(), testCase.want)
			}
		})
	}
}

func TestListQueryUsesScopedRowsAndSupportsBothFlagForms(t *testing.T) {
	defaultScope := setUsageEnvironment(t, "0")
	if _, err := linux.NewTransport(defaultScope); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, err := linux.RuntimeRoot()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(runtimeRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected only the default transport directory, got %v: %v", entries, err)
	}
	// Accidental discovery in the default profile must fail, not silently return empty rows.
	invalidRecord := filepath.Join(runtimeRoot, entries[0].Name(), "invalid.json")
	if err := os.WriteFile(invalidRecord, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, testCase := range []struct {
		name string
		args []string
		want string
	}{
		{name: "separate value without --json", args: []string{"--query", "length(@)", "--profile", "target"}, want: "0\n"},
		{name: "equals with --json", args: []string{"--profile=target", "--query=@", "--json"}, want: "[]\n"},
		{name: "unqueried JSON", args: []string{"--profile", "target", "--json"}, want: "[]\n"},
		{name: "unqueried text", args: []string{"--profile", "target"}, want: "No participating instances in this scope.\n"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			args := append([]string{"control", "list"}, testCase.args...)
			output, code, err := runCapturingListStdout(t, args)

			if code != 0 || err != nil || output != testCase.want {
				t.Fatalf("got exit %d, error %v, stdout %q; want exit 0 and %q", code, err, output, testCase.want)
			}
		})
	}
}

func TestListQueryRejectsInvalidArgumentsWithoutWritingJSON(t *testing.T) {
	setUsageEnvironment(t, "0")
	for _, testCase := range []struct {
		name string
		args []string
		want string
	}{
		{name: "missing value", args: []string{"list", "--query"}, want: "needs an argument"},
		{name: "empty value", args: []string{"list", "--query", ""}, want: "non-empty JMESPath expression"},
		{name: "empty equals value", args: []string{"list", "--query="}, want: "non-empty JMESPath expression"},
		{name: "whitespace value", args: []string{"list", "--query", " \t"}, want: "non-empty JMESPath expression"},
		{name: "invalid syntax", args: []string{"list", "--json", "--query", "[?"}, want: "SyntaxError"},
		{name: "other command", args: []string{"restart", "all", "--query", "@"}, want: "flag provided but not defined"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			args := append([]string{"control"}, testCase.args...)
			output, _, err := runCapturingListStdout(t, args)

			if output != "" || !errors.Is(err, errUsage) || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("got stdout %q and error %v; want no stdout and usage error containing %q", output, err, testCase.want)
			}
		})
	}
}

func TestListQueryEvaluationErrorDoesNotWriteJSON(t *testing.T) {
	setUsageEnvironment(t, "0")
	output, code, err := runCapturingListStdout(t, []string{"control", "list", "--query", "length(`0`)"})

	if output != "" || code != 1 || err == nil || !strings.Contains(err.Error(), "evaluate --query") {
		t.Fatalf("got exit %d, error %v, stdout %q; want exit 1, an evaluation error, and no stdout", code, err, output)
	}
}

func runCapturingListStdout(t *testing.T, args []string) (string, int, error) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	originalStdout := os.Stdout
	defer func() { os.Stdout = originalStdout }()
	os.Stdout = output

	code, runErr := run(args)

	contents, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(contents), code, runErr
}
