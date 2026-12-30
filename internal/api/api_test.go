package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/store"
)

// shortTempDir keeps socket paths under the 107-byte limit, which
// t.TempDir() paths can exceed.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dtn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func serve(t *testing.T) (*Client, *node.Node, string) {
	t.Helper()
	dir := shortTempDir(t)
	id, err := identity.Generate(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "store.db"), store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := node.New(id, st, node.Options{Logger: quiet})

	sock := filepath.Join(dir, SocketName)
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: NewServer(n, nil, quiet).Handler(), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	return NewClient(sock), n, sock
}

func TestEndToEndOverSocket(t *testing.T) {
	ctx := context.Background()
	c, n, sock := serve(t)

	me, err := c.WhoAmI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if me.NodeID != identity.FormatID(n.Identity().NodeID()) || !strings.HasPrefix(me.Contact, identity.ContactPrefix) {
		t.Fatalf("whoami %+v", me)
	}
	info, err := os.Stat(sock)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket permissions: %v %v", info.Mode(), err)
	}

	res, err := c.Send(ctx, SendRequest{To: "self", Text: "note to self", Priority: "sos"})
	if err != nil || res.Outcome != "delivered" {
		t.Fatalf("send self: %+v %v", res, err)
	}
	inbox, err := c.Inbox(ctx)
	if err != nil || len(inbox) != 1 || inbox[0].Text != "note to self" || inbox[0].Priority != "sos" || inbox[0].From != me.NodeID {
		t.Fatalf("inbox %+v %v", inbox, err)
	}

	other, _ := identity.Generate(nil)
	res, err = c.Send(ctx, SendRequest{To: other.Contact().String(), Text: "for you", LifetimeS: 3600})
	if err != nil || res.Outcome != "stored" {
		t.Fatalf("send other: %+v %v", res, err)
	}
	si, err := c.Store(ctx)
	if err != nil || si.Bundles != 1 || si.Inbox != 1 || len(si.List) != 1 || si.List[0].ID != res.ID {
		t.Fatalf("store %+v %v", si, err)
	}
	if got := si.List[0].Expires.Sub(si.List[0].Created); got != time.Hour {
		t.Fatalf("lifetime %v, want 1h", got)
	}
}

func TestSendValidation(t *testing.T) {
	ctx := context.Background()
	c, _, _ := serve(t)
	cases := map[string]SendRequest{
		"bad contact":  {To: "dtn1:nope", Text: "x"},
		"empty text":   {To: "self", Text: ""},
		"bad priority": {To: "self", Text: "x", Priority: "urgent"},
		"too long":     {To: "self", Text: strings.Repeat("a", 801)},
		"neg lifetime": {To: "self", Text: "x", LifetimeS: -5},
	}
	for name, req := range cases {
		if _, err := c.Send(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestListen(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, SocketName)

	// A stale socket file (daemon killed) is replaced.
	l1, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	// Second listener while the first is serving: refused.
	if _, err := Listen(sock); err == nil || !strings.Contains(err.Error(), "already serving") {
		t.Fatalf("second Listen: %v", err)
	}
	l1.Close() // Go removes the file on Close; recreate a dead one by hand.
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l2, err := Listen(sock)
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	l2.Close()

	if _, err := Listen("/tmp/" + strings.Repeat("x", 120)); err == nil || !strings.Contains(err.Error(), "limit is 107") {
		t.Fatalf("long path: %v", err)
	}
}

func TestClientWithoutDaemon(t *testing.T) {
	c := NewClient(filepath.Join(shortTempDir(t), "nobody.sock"))
	if _, err := c.WhoAmI(context.Background()); err == nil || !strings.Contains(err.Error(), "is it running") {
		t.Fatalf("got %v", err)
	}
}
