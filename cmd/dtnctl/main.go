// Command dtnctl is the command-line client for a local dtnd. It talks to the
// daemon over the Unix socket in the daemon's data directory.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/rumetla/dtnd/internal/api"
	"github.com/rumetla/dtnd/internal/version"
)

const usage = `usage: dtnctl [-data-dir DIR] <command> [flags]

commands:
  whoami                      print this node's ID and contact card
  send -to CARD|self TEXT     send a message (flags: -priority normal|high|sos, -lifetime 24h)
  inbox                       list messages delivered to this node
  store                       show stored bundles waiting to be forwarded
  peers                       list current neighbours and link counters
  version                     print the version

-data-dir must match the daemon's (default "dtnd-data").
`

var errUsage = errors.New("usage")

func main() {
	err := run(os.Args[1:], os.Stdout)
	if errors.Is(err, errUsage) || errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(os.Stderr, usage)
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "dtnctl:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	global := flag.NewFlagSet("dtnctl", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	dataDir := global.String("data-dir", "dtnd-data", "daemon data directory")
	if err := global.Parse(args); err != nil {
		return err
	}
	args = global.Args()
	if len(args) == 0 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := func() *api.Client { return api.NewClient(filepath.Join(*dataDir, api.SocketName)) }

	switch cmd, rest := args[0], args[1:]; cmd {
	case "version", "-version", "--version":
		_, err := fmt.Fprintln(stdout, version.String("dtnctl"))
		return err
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	case "whoami":
		me, err := client().WhoAmI(ctx)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "node ID: %s\ncontact: %s\n", me.NodeID, me.Contact)
		return err
	case "send":
		return send(ctx, client(), rest, stdout)
	case "inbox":
		msgs, err := client().Inbox(ctx)
		if err != nil {
			return err
		}
		return printInbox(stdout, msgs)
	case "store":
		info, err := client().Store(ctx)
		if err != nil {
			return err
		}
		return printStore(stdout, info)
	case "peers":
		p, err := client().Peers(ctx)
		if err != nil {
			return err
		}
		return printPeers(stdout, p)
	default:
		return errUsage
	}
}

func send(ctx context.Context, c *api.Client, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "recipient contact card, or self")
	prio := fs.String("priority", "normal", "normal, high or sos")
	lifetime := fs.Duration("lifetime", api.DefaultLifetime, "how long the message may travel before it is deleted")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	text := strings.Join(fs.Args(), " ")
	if *to == "" || text == "" {
		return errors.New("send needs -to CARD|self and a message, e.g. dtnctl send -to self hello")
	}
	if _, err := api.ParsePriority(*prio); err != nil {
		return err
	}
	res, err := c.Send(ctx, api.SendRequest{To: *to, Text: text, Priority: *prio, LifetimeS: int64(*lifetime / time.Second)})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s %s\n", res.Outcome, res.ID)
	return err
}

func printInbox(w io.Writer, msgs []api.Message) error {
	if len(msgs) == 0 {
		_, err := fmt.Fprintln(w, "inbox is empty")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "RECEIVED\tFROM\tPRIORITY\tTEXT")
	for _, m := range msgs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.Received.Local().Format(time.DateTime), short(m.From), m.Priority, m.Text)
	}
	return tw.Flush()
}

func printStore(w io.Writer, info api.StoreInfo) error {
	fmt.Fprintf(w, "%d bundles, %d bytes stored; %d messages in inbox; %d delivery receipts\n", info.Bundles, info.Bytes, info.Inbox, info.Receipts)
	if len(info.List) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTO\tPRIORITY\tEXPIRES\tSIZE\tCOPIES")
	for _, b := range info.List {
		copies := "-"
		if b.Copies > 0 {
			copies = fmt.Sprint(b.Copies)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", short(b.ID), short(b.Destination), b.Priority, b.Expires.Local().Format(time.DateTime), b.Size, copies)
	}
	return tw.Flush()
}

func printPeers(w io.Writer, p api.Peers) error {
	fmt.Fprintf(w, "router %s, %d neighbours\n", p.Router, len(p.Neighbours))
	if len(p.Neighbours) > 0 {
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NODE\tADDRESS\tIN CONTACT\tLAST BEACON\tRTO\tQUEUED")
		now := time.Now()
		for _, n := range p.Neighbours {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s ago\t%dms\t%d\n", short(n.NodeID), n.Addr,
				now.Sub(n.Since).Round(time.Second), now.Sub(n.LastSeen).Round(100*time.Millisecond), n.RTOMs, n.Queued)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	st := p.Stats
	_, err := fmt.Fprintf(w, "bundles: %d sent, %d retransmitted, %d acked, %d given up, %d received, %d purged by receipts; receipts sent: %d; frames: %d sent, %d received, %d invalid\n",
		st.BundlesSent, st.Retransmissions, st.BundlesAcked, st.BundlesGivenUp, st.BundlesReceived, st.BundlesPurged,
		st.ReceiptsSent, st.FramesSent, st.FramesReceived, st.FramesInvalid)
	return err
}

// short abbreviates a hex ID for tables; full IDs are in the JSON API.
func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
