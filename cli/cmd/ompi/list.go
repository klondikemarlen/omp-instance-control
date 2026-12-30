package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/jmespath/go-jmespath"
	"github.com/klondikemarlen/omp-instance-control/cli"
)

const listUsage = "ompi control list [--profile NAME] [--json] [--query EXPRESSION]"

const listHelp = `Usage: ` + listUsage + `

After pairing, list includes all group members, even empty or unreachable ones.

--query evaluates a JMESPath expression against the list's JSON rows and
prints the result as JSON without requiring --json.

Example:
  ompi control list --query "[?status=='online'].{id:record.instanceId, title:data.sessionTitle}"
`

func printListQuery(output io.Writer, rows []cli.Row, query *jmespath.JMESPath) (int, error) {
	// Use the same JSON representation as --json, including raw host data and omitted fields.
	encodedRows, err := json.Marshal(rows)
	if err != nil {
		return 1, fmt.Errorf("encode list rows for --query: %w", err)
	}
	var input any
	if err := json.Unmarshal(encodedRows, &input); err != nil {
		return 1, fmt.Errorf("decode list rows for --query: %w", err)
	}

	result, err := query.Search(input)
	if err != nil {
		return 1, fmt.Errorf("evaluate --query: %w", err)
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return 1, err
	}
	return restartExitCode(rows, false), nil
}
