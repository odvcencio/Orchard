package main

import (
	"fmt"
	"os"

	"github.com/odvcencio/orchard/internal/mcp"
)

func cmdMCP(_ []string) {
	client, err := mcp.NewClient()
	if err != nil {
		fmt.Fprintf(os.Stderr, "orchard mcp: %v\n", err)
		os.Exit(1)
	}

	svc := mcp.NewService(client)
	if err := mcp.RunStdio(svc, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "orchard mcp: %v\n", err)
		os.Exit(1)
	}
}
