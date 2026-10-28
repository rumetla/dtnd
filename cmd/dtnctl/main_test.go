package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRunWithoutDaemon(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"version"}, &out); err != nil || !strings.HasPrefix(out.String(), "dtnctl ") {
		t.Fatalf("version: err=%v out=%q", err, out.String())
	}
	if err := run(nil, &out); !errors.Is(err, errUsage) {
		t.Fatalf("no args: got %v, want errUsage", err)
	}
	if err := run([]string{"bogus"}, &out); !errors.Is(err, errUsage) {
		t.Fatalf("unknown command: got %v, want errUsage", err)
	}
	if err := run([]string{"send", "-to", "self"}, &out); err == nil || !strings.Contains(err.Error(), "needs -to") {
		t.Fatalf("send without text: got %v", err)
	}
	if err := run([]string{"send", "-to", "self", "-priority", "urgent", "hi"}, &out); err == nil {
		t.Fatal("bad priority accepted")
	}
	dir := t.TempDir()
	if err := run([]string{"-data-dir", dir, "whoami"}, &out); err == nil || !strings.Contains(err.Error(), "is it running") {
		t.Fatalf("whoami without daemon: got %v", err)
	}
}
