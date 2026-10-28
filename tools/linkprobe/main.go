// Command linkprobe is a throwaway measurement tool for the Phase 0 testbed
// spike (test/spike/linkcut.sh). It answers one question: can a script cut,
// degrade and restore the link between two containers, and how quickly does
// traffic recover afterwards?
//
//	linkprobe echo -listen :9000                     reflect every datagram
//	linkprobe send -to 172.30.0.12:9000 -duration 60s
//	                                                 send seq-numbered probes, print 1 JSON line/s
//	linkprobe summarize -stats s.jsonl -phases p.jsonl
//	                                                 per-phase delivery table (Markdown)
//
// It is not part of dtnd and can be deleted once the real testbed exists.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: linkprobe echo|send|summarize [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "echo":
		err = echo(os.Args[2:])
	case "send":
		err = send(os.Args[2:], os.Stdout)
	case "summarize":
		err = summarize(os.Args[2:], os.Stdout)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "linkprobe:", err)
		os.Exit(1)
	}
}

func echo(args []string) error {
	fs := flag.NewFlagSet("echo", flag.ContinueOnError)
	listen := fs.String("listen", ":9000", "UDP address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	conn, err := net.ListenPacket("udp", *listen)
	if err != nil {
		return err
	}
	defer conn.Close()
	fmt.Fprintln(os.Stderr, "echo listening on", conn.LocalAddr())
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return err
		}
		_, _ = conn.WriteTo(buf[:n], from) // a failed echo is just a lost probe
	}
}

// Stat is one line of send output, covering one second of wall time.
type Stat struct {
	TS         time.Time `json:"ts"`
	Sent       int       `json:"sent"`
	Received   int       `json:"received"`
	SendErrors int       `json:"send_errors"`
	FirstError string    `json:"first_error,omitempty"`
	RTTp50ms   float64   `json:"rtt_p50_ms,omitempty"`
	RTTmaxms   float64   `json:"rtt_max_ms,omitempty"`
}

func send(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	to := fs.String("to", "", "echo server address host:port (required)")
	interval := fs.Duration("interval", 50*time.Millisecond, "time between probes")
	duration := fs.Duration("duration", 60*time.Second, "how long to run")
	size := fs.Int("size", 64, "probe size in bytes (min 16)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *to == "" || *size < 16 {
		return errors.New("send needs -to and -size >= 16")
	}
	raddr, err := net.ResolveUDPAddr("udp", *to)
	if err != nil {
		return err
	}
	// Unconnected socket: a connected UDP socket would latch ICMP errors and
	// stop reporting replies after a link flap, hiding what we want to see.
	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	rtts := make(chan time.Duration, 1024)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				close(rtts)
				return
			}
			if n >= 16 {
				sentAt := time.Unix(0, int64(binary.BigEndian.Uint64(buf[8:16]))) //nolint:gosec // our own positive UnixNano stamp
				rtts <- time.Since(sentAt)
			}
		}
	}()

	enc := json.NewEncoder(out)
	probe := make([]byte, *size)
	tick := time.NewTicker(*interval)
	defer tick.Stop()
	report := time.NewTicker(time.Second)
	defer report.Stop()
	deadline := time.After(*duration)

	var seq uint64
	cur := Stat{}
	var samples []time.Duration
	flush := func(now time.Time) error {
		cur.TS = now.UTC()
		if len(samples) > 0 {
			slices.Sort(samples)
			cur.RTTp50ms = ms(samples[len(samples)/2])
			cur.RTTmaxms = ms(samples[len(samples)-1])
		}
		err := enc.Encode(cur)
		cur, samples = Stat{}, samples[:0]
		return err
	}
	for {
		select {
		case <-tick.C:
			seq++
			binary.BigEndian.PutUint64(probe[0:8], seq)
			binary.BigEndian.PutUint64(probe[8:16], uint64(time.Now().UnixNano())) //nolint:gosec // UnixNano is positive until 2262
			cur.Sent++
			if _, err := conn.WriteToUDP(probe, raddr); err != nil {
				cur.SendErrors++
				if cur.FirstError == "" {
					cur.FirstError = err.Error()
				}
			}
		case d, ok := <-rtts:
			if !ok {
				return errors.New("socket closed")
			}
			cur.Received++
			samples = append(samples, d)
		case now := <-report.C:
			if err := flush(now); err != nil {
				return err
			}
		case <-deadline:
			return flush(time.Now())
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Phase is one line of the phases file written by the spike script.
type Phase struct {
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Note  string    `json:"note,omitempty"`
}

func summarize(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("summarize", flag.ContinueOnError)
	statsPath := fs.String("stats", "", "send output (JSON lines)")
	phasesPath := fs.String("phases", "", "phase boundaries (JSON lines)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	stats, err := readJSONL[Stat](*statsPath)
	if err != nil {
		return err
	}
	phases, err := readJSONL[Phase](*phasesPath)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "| Phase | Seconds | Sent | Echoed | Delivery | First echo after start | Median RTT | Send errors | Note |")
	fmt.Fprintln(out, "| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, p := range phases {
		s := summarizePhase(p, stats)
		fmt.Fprintf(out, "| %s | %.0f | %d | %d | %s | %s | %s | %d | %s |\n",
			p.Name, p.End.Sub(p.Start).Seconds(), s.sent, s.received, s.delivery(), s.firstEcho, s.medianRTT, s.sendErrors, p.Note)
	}
	return nil
}

type phaseSummary struct {
	sent, received, sendErrors int
	firstEcho, medianRTT       string
}

func (s phaseSummary) delivery() string {
	if s.sent == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(s.received)/float64(s.sent))
}

// summarizePhase aggregates the per-second stats whose timestamp falls in
// (start, end]. Each stat line covers the second before its timestamp.
func summarizePhase(p Phase, stats []Stat) phaseSummary {
	s := phaseSummary{firstEcho: "none", medianRTT: "-"}
	var rtts []float64
	for _, st := range stats {
		if !st.TS.After(p.Start) || st.TS.After(p.End) {
			continue
		}
		s.sent += st.Sent
		s.received += st.Received
		s.sendErrors += st.SendErrors
		if st.Received > 0 {
			if s.firstEcho == "none" {
				s.firstEcho = fmt.Sprintf("≤ %.0f s", st.TS.Sub(p.Start).Seconds())
			}
			rtts = append(rtts, st.RTTp50ms)
		}
	}
	if len(rtts) > 0 {
		slices.Sort(rtts)
		s.medianRTT = fmt.Sprintf("%.1f ms", rtts[len(rtts)/2])
	}
	return s
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path) //nolint:gosec // path comes from the operator's own command line
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue // skip non-JSON lines such as container log noise
		}
		var v T
		if err := json.Unmarshal(line, &v); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}
