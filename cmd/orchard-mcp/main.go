// Command orchard-mcp is a standalone MCP server that exposes Orchard
// code intelligence tools to LLM agents over JSON-RPC 2.0 on stdin/stdout.
//
// Configuration via environment variables:
//
//	ORCHARD_URL   — Orchard API base URL (e.g. https://orchard.example.com)
//	ORCHARD_TOKEN — API token for authentication
//
// If neither variable is set, credentials are read from ~/.graftconfig.
package main

import (
	"fmt"
	"os"

	"github.com/odvcencio/orchard/pkg/orchardmcp"
)

func main() {
	client, err := orchardmcp.NewClient()
	if err != nil {
		fmt.Fprintf(os.Stderr, "orchard-mcp: %v\n", err)
		os.Exit(1)
	}

	svc := orchardmcp.NewService(client)
	if err := orchardmcp.RunStdio(svc, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "orchard-mcp: %v\n", err)
		os.Exit(1)
	}
}
