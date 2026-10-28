package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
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
	if err := run([]string{"send"}, &out); err == nil || !strings.Contains(err.Error(), "not implemented") {
		t.Fatalf("send: got %v, want not-implemented error", err)
	}
}
