package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"-version"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "dtnd ") {
		t.Fatalf("version output %q does not start with %q", out.String(), "dtnd ")
	}
}

// TestStartsAndStops runs the daemon with an already-cancelled context: it
// must still bind, create its data directory, log a JSON "started" line with
// the real address, and return without error.
func TestStartsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	dir := filepath.Join(t.TempDir(), "data")
	var out, logs bytes.Buffer
	err := run(ctx, []string{"-listen", "127.0.0.1:0", "-data-dir", dir}, &out, &logs)
	if err != nil {
		t.Fatalf("run: %v\nlogs:\n%s", err, logs.String())
	}

	var started map[string]any
	line, _, _ := strings.Cut(logs.String(), "\n")
	if err := json.Unmarshal([]byte(line), &started); err != nil {
		t.Fatalf("first log line is not JSON: %q", line)
	}
	if started["msg"] != "dtnd started" {
		t.Fatalf("first log message %q, want %q", started["msg"], "dtnd started")
	}
	addr, _ := started["listen"].(string)
	if _, port, err := net.SplitHostPort(addr); err != nil || port == "0" {
		t.Fatalf("logged listen address %q should contain the bound port", addr)
	}
	if !strings.Contains(logs.String(), `"msg":"dtnd stopping"`) {
		t.Fatalf("no stopping log line:\n%s", logs.String())
	}
}

func TestPortInUse(t *testing.T) {
	busy, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	var out, logs bytes.Buffer
	err = run(context.Background(), []string{"-listen", busy.LocalAddr().String(), "-data-dir", t.TempDir()}, &out, &logs)
	if err == nil || !strings.Contains(err.Error(), "-listen") {
		t.Fatalf("want an error that points at -listen, got %v", err)
	}
}

func TestBadFlags(t *testing.T) {
	cases := map[string][]string{
		"unknown log format": {"-log-format", "xml"},
		"unknown flag":       {"-nope"},
		"stray argument":     {"extra"},
		"bad log level":      {"-log-level", "loud"},
		"unknown router":     {"-router", "prophet"},
		"one spray copy":     {"-router", "spray-and-wait", "-copies", "1"},
		"huge copy budget":   {"-router", "spray-and-wait", "-copies", "100000"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var out, logs bytes.Buffer
			if err := run(context.Background(), args, &out, &logs); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestHelpIsNotAnError(t *testing.T) {
	var out, logs bytes.Buffer
	err := run(context.Background(), []string{"-h"}, &out, &logs)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("got %v, want flag.ErrHelp (main exits 0 on it)", err)
	}
}
