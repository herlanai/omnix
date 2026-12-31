// Search public repositories without sending the results to a chat model.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/herlanai/omnix/research"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	queries := os.Args[1:]
	if len(queries) == 0 {
		queries = []string{"agent framework language:go", "agent harness language:go"}
	}
	evidence, err := research.Collect(ctx, research.GitHub{}, research.Request{Queries: queries, PerQuery: 3})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(evidence); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
