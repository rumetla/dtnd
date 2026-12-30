package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rumetla/dtnd/internal/api"
	"github.com/rumetla/dtnd/internal/identity"
)

// TestMain lets the test binary double as the daemon: when DTND_TEST_ARGS is
// set it runs dtnd with those arguments instead of the tests. The kill test
// below re-executes itself this way, so the child is built with exactly the
// same build tags and race settings as the test.
func TestMain(m *testing.M) {
	if raw := os.Getenv("DTND_TEST_ARGS"); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		main2(args)
		return
	}
	os.Exit(m.Run())
}

// main2 is main with explicit arguments.
func main2(args []string) {
	os.Args = append([]string{"dtnd"}, args...)
	main()
}

type daemon struct {
	cmd    *exec.Cmd
	client *api.Client
}

// startDaemon runs dtnd on dir; extra flags override the defaults (a random
// localhost port, default beacons).
func startDaemon(t *testing.T, dir string, extra ...string) *daemon {
	t.Helper()
	args, _ := json.Marshal(append([]string{"-listen", "127.0.0.1:0", "-data-dir", dir, "-log-format", "text"}, extra...))
	cmd := exec.Command(os.Args[0]) //nolint:gosec // re-runs this test binary, see TestMain
	cmd.Env = append(os.Environ(), "DTND_TEST_ARGS="+string(args))
	logs, err := os.Create(filepath.Join(dir, fmt.Sprintf("daemon-%d.log", time.Now().UnixNano()))) //nolint:gosec // the test's own temp dir
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logs.Close() })
	cmd.Stdout, cmd.Stderr = logs, logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	d := &daemon{cmd: cmd, client: api.NewClient(filepath.Join(dir, api.SocketName))}
	deadline := time.Now().Add(15 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := d.client.WhoAmI(ctx)
		cancel()
		if err == nil {
			return d
		}
		if time.Now().After(deadline) {
			out, _ := os.ReadFile(logs.Name())
			t.Fatalf("daemon did not come up: %v\nlogs:\n%s", err, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSurvivesSIGKILL is the Phase 1 exit criterion: bundles and delivered
// messages survive the daemon being killed without any chance to clean up
// (SIGKILL), and the node keeps its identity.
func TestSurvivesSIGKILL(t *testing.T) {
	if testing.Short() {
		t.Skip("starts subprocesses")
	}
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "dtnd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	d1 := startDaemon(t, dir)
	me, err := d1.client.WhoAmI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := identity.Generate(nil)
	stored, err := d1.client.Send(ctx, api.SendRequest{To: other.Contact().String(), Text: "SOS: 2 people, 3rd floor", Priority: "sos"})
	if err != nil || stored.Outcome != "stored" {
		t.Fatalf("send to other: %+v %v", stored, err)
	}
	if _, err := d1.client.Send(ctx, api.SendRequest{To: "self", Text: "note to self"}); err != nil {
		t.Fatal(err)
	}

	// SIGKILL right after the API returned: no shutdown code runs.
	if err := d1.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = d1.cmd.Wait()

	d2 := startDaemon(t, dir) // also proves the stale socket is handled
	me2, err := d2.client.WhoAmI(ctx)
	if err != nil || me2.NodeID != me.NodeID {
		t.Fatalf("identity changed across restart: %v -> %v (%v)", me.NodeID, me2.NodeID, err)
	}
	info, err := d2.client.Store(ctx)
	if err != nil || info.Bundles != 1 || info.List[0].ID != stored.ID || info.List[0].Priority != "sos" {
		t.Fatalf("store after SIGKILL: %+v %v", info, err)
	}
	inbox, err := d2.client.Inbox(ctx)
	if err != nil || len(inbox) != 1 || inbox[0].Text != "note to self" {
		t.Fatalf("inbox after SIGKILL: %+v %v", inbox, err)
	}
}

// TestSecondDaemonRefused: two daemons must never share a data directory.
func TestSecondDaemonRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("starts subprocesses")
	}
	dir, err := os.MkdirTemp("", "dtnd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	startDaemon(t, dir)

	err = run(context.Background(), []string{"-listen", "127.0.0.1:0", "-data-dir", dir}, os.Stdout, os.Stderr)
	if err == nil {
		t.Fatal("second daemon on the same data directory started")
	}
}
