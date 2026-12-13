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

	udpAddr := os.Getenv("MANGAHUB_UDP_ADDR")
	if udpAddr == "" {
		udpAddr = "localhost:9091"
	}

	wsURL := os.Getenv("MANGAHUB_WS_URL")

	client := NewAPIClient(backendURL)
	ui := NewTUI(client, tcpAddr, udpAddr, wsURL)
	if err := ui.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
		os.Exit(1)
	}
}
