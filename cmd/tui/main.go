package main

import (
	"fmt"
	"os"
)

func main() {
	backendURL := os.Getenv("MANGAHUB_BACKEND_URL")
	if backendURL == "" {
		backendURL = "http://localhost:8080"
	}

	tcpAddr := os.Getenv("MANGAHUB_TCP_ADDR")
	if tcpAddr == "" {
		tcpAddr = "localhost:9090"
	}

	client := NewAPIClient(backendURL)
	ui := NewTUI(client, tcpAddr)
	if err := ui.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
		os.Exit(1)
	}
}
