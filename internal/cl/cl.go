// Package cl is dtnd's UDP convergence layer: it discovers neighbours and
// moves bundles between them (ADR 0003, ADR 0004).
//
// One contact, as seen from node A towards neighbour B:
//
//  1. Both nodes broadcast a Beacon every interval (default 3 s, ±25%
//     jitter). A's first Beacon from B starts a session with B (so does a
//     Summary or bundle from B, see touch); B is dropped when its beacons
//     stop for PeerTimeout.
//  2. A sends B a Summary of up to 60 bundle IDs that the Router allows A to
//     offer B and that B is not yet known to have, highest priority first.
//  3. B answers with a Request for the IDs it neither stores nor has
//     delivered (one store query per Summary). IDs it leaves out are marked as known to B for the rest of
//     the contact. Summary.round / Request.round pair the two, so a lost
//     Summary or Request costs one retry and a late one is ignored.
//  4. A sends the requested bundles stop-and-wait: one bundle, then wait for
//     B's Ack (sent after B's store write), retransmitting with exponential
//     backoff. The retransmission timeout follows RFC 6298 (SRTT/RTTVAR,
//     Karn's rule). A bundle that exhausts its attempts stays unknown to B
//     and is offered again in a later Summary.
//  5. Repeat from 2 until nothing is left to offer. A new Beacon from B, or
//     a bundle newly stored at A, restarts the cycle.
//
// Copy budgets (Spray-and-Wait, ADR 0009): before a bundle is sent, the
// Router's hand-over is applied to the stored budget in one store
// transaction, so two sessions cannot both spend the same copies; a transfer
// that fails gives them back.
//
// Delivery receipts (ADR 0011) travel three ways: in the Ack from a bundle's
// destination (or any node holding its receipt); in a Receipts frame
// answering a Summary that offers a bundle the answering node holds a
// receipt for; and back to the neighbour that handed us the bundle, as soon
// as we purge it, so receipts retrace the delivery path within one contact.
// A receipt is applied only after it checks out against the bundle's header.
//
// Frames are not authenticated (bundles are: ADR 0006), so a forged Ack can
// make a node believe a neighbour holds a bundle it does not. That costs
// delivery, never integrity or confidentiality; see ADR 0003.
package cl

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/routing"
	"github.com/rumetla/dtnd/internal/store"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// Config tunes an Engine. Zero values pick the defaults in brackets.
type Config struct {
	// BeaconTo lists the addresses beacons are sent to: normally the
	// broadcast address on the dtnd port, or explicit peers in tests and
	// on networks without broadcast. Empty means this node never beacons
	// and is only found by neighbours that beacon to it.
	BeaconTo []net.Addr
	// BeaconInterval is the mean time between beacons [3 s] (ADR 0004).
	BeaconInterval time.Duration
	// BeaconJitter is the relative random spread of the interval [0.25].
	BeaconJitter float64
	// PeerTimeout drops a neighbour whose beacons stopped [4 × BeaconInterval,
	// i.e. about three missed beacons even at maximum jitter].
	PeerTimeout time.Duration
	// Port advertised in beacons [the port of the connection's local address].
	Port int
	// Router decides what to offer whom [routing.Epidemic].
	Router routing.Router
	// Retransmission timeout bounds (RFC 6298 §2) [500 ms initial, 50 ms
	// minimum, 3 s maximum]. RFC 6298 asks for 1 s initial and 1 s minimum
	// on the open Internet; a local network has millisecond RTTs.
	InitialRTO, MinRTO, MaxRTO time.Duration
	// MaxAttempts is how many times one bundle is sent before giving up for
	// this round [6].
	MaxAttempts int
	Logger      *slog.Logger
}

func (c *Config) defaults() {
	if c.BeaconInterval <= 0 {
		c.BeaconInterval = 3 * time.Second
	}
	if c.BeaconJitter <= 0 {
		c.BeaconJitter = 0.25
	}
	if c.PeerTimeout <= 0 {
		c.PeerTimeout = 4 * c.BeaconInterval
	}
	if c.Router == nil {
		c.Router = routing.Epidemic{}
	}
	if c.InitialRTO <= 0 {
		c.InitialRTO = 500 * time.Millisecond
	}
	if c.MinRTO <= 0 {
		c.MinRTO = 50 * time.Millisecond
	}
	if c.MaxRTO <= 0 {
		c.MaxRTO = 3 * time.Second
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 6
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Stats are cumulative counters for the whole engine (the raw material of
// the Phase 4 overhead measurements).
type Stats struct {
	FramesSent      uint64 `json:"frames_sent"`
	FramesReceived  uint64 `json:"frames_received"`
	FramesInvalid   uint64 `json:"frames_invalid"`
	BeaconsSent     uint64 `json:"beacons_sent"`
	SummariesSent   uint64 `json:"summaries_sent"`
	BundlesSent     uint64 `json:"bundles_sent"`     // first transmissions
	Retransmissions uint64 `json:"retransmissions"`  // further transmissions
	BundlesAcked    uint64 `json:"bundles_acked"`    // forwarded successfully
	BundlesGivenUp  uint64 `json:"bundles_given_up"` // attempts exhausted
	BundlesReceived uint64 `json:"bundles_received"` // accepted from neighbours
	ReceiptsSent    uint64 `json:"receipts_sent"`    // in Acks and Receipts frames
	BundlesPurged   uint64 `json:"bundles_purged"`   // deleted because of a receipt
}

type counters struct {
	framesSent, framesReceived, framesInvalid, beaconsSent, summariesSent,
	bundlesSent, retransmissions, bundlesAcked, bundlesGivenUp, bundlesReceived,
	receiptsSent, bundlesPurged atomic.Uint64
}

// Neighbour describes a node currently in contact.
type Neighbour struct {
	ID       []byte
	Addr     string
	Since    time.Time // first beacon of this contact
	LastSeen time.Time
	Digest   []byte        // its last advertised store digest
	RTO      time.Duration // current retransmission timeout towards it
	Known    int           // bundle IDs it is known to have or not want
	Queued   int           // bundles waiting to be sent to it
}

// Engine runs the convergence layer for one node.
type Engine struct {
	node *node.Node
	conn net.PacketConn
	cfg  Config
	log  *slog.Logger
	self []byte
	now  func() time.Time
	c    counters

	mu    sync.Mutex
	peers map[string]*peer // by node ID
	wg    sync.WaitGroup   // session goroutines
}

// peer is the per-neighbour state. Fields are guarded by Engine.mu except
// where noted.
type peer struct {
	id       []byte
	name     string // hex node ID, for logs
	addr     net.Addr
	since    time.Time
	lastSeen time.Time
	digest   []byte
	cancel   context.CancelFunc

	known     map[string]bool // IDs it has or does not want, this contact
	round     uint32          // round of the latest Summary sent
	offered   []store.Entry   // IDs in the outstanding Summary; nil if none
	offeredAt time.Time
	queue     []store.Entry   // requested, not yet sent
	gave      map[string]bool // bundles it handed us this contact: where receipts go back to

	srtt, rttvar, rto time.Duration

	wake chan struct{} // capacity 1; never closed
	acks chan ack      // acks from this peer; never closed
}

type ack struct {
	id      string
	receipt *dtnpb.Receipt // set when the peer had a delivery receipt
}

// New returns an engine for n that sends and receives on conn. Run takes
// ownership of conn and closes it when it returns.
func New(n *node.Node, conn net.PacketConn, cfg Config) *Engine {
	cfg.defaults()
	if cfg.Port == 0 {
		if u, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			cfg.Port = u.Port
		}
	}
	e := &Engine{
		node: n, conn: conn, cfg: cfg, log: cfg.Logger,
		self: n.Identity().NodeID(), now: time.Now,
		peers: map[string]*peer{},
	}
	n.OnStored(e.pokeAll)
	return e
}

// pokeAll wakes every session, so a newly stored bundle is offered at once
// instead of at the neighbour's next beacon.
func (e *Engine) pokeAll() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range e.peers {
		poke(p.wake)
	}
}

// Stats returns the engine's counters.
func (e *Engine) Stats() Stats {
	return Stats{
		FramesSent: e.c.framesSent.Load(), FramesReceived: e.c.framesReceived.Load(),
		FramesInvalid: e.c.framesInvalid.Load(), BeaconsSent: e.c.beaconsSent.Load(),
		SummariesSent: e.c.summariesSent.Load(), BundlesSent: e.c.bundlesSent.Load(),
		Retransmissions: e.c.retransmissions.Load(), BundlesAcked: e.c.bundlesAcked.Load(),
		BundlesGivenUp: e.c.bundlesGivenUp.Load(), BundlesReceived: e.c.bundlesReceived.Load(),
		ReceiptsSent: e.c.receiptsSent.Load(), BundlesPurged: e.c.bundlesPurged.Load(),
	}
}

// Neighbours lists the nodes currently in contact, sorted by ID.
func (e *Engine) Neighbours() []Neighbour {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Neighbour, 0, len(e.peers))
	for _, p := range e.peers {
		out = append(out, Neighbour{
			ID: p.id, Addr: p.addr.String(), Since: p.since, LastSeen: p.lastSeen,
			Digest: p.digest, RTO: p.rto, Known: len(p.known), Queued: len(p.queue),
		})
	}
	slices.SortFunc(out, func(a, b Neighbour) int { return bytes.Compare(a.ID, b.ID) })
	return out
}

// Router returns the engine's routing strategy.
func (e *Engine) Router() routing.Router { return e.cfg.Router }

// Run beacons, receives and forwards until ctx is done, then closes the
// connection and waits for every session to stop.
func (e *Engine) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	readErr := make(chan error, 1)
	go func() { readErr <- e.readLoop(ctx) }()

	var err error
	timer := time.NewTimer(0) // first beacon at once
	defer timer.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case err = <-readErr:
			break loop
		case <-timer.C:
			e.sendBeacons(ctx)
			e.expirePeers()
			timer.Reset(e.jittered())
		}
	}
	cancel()
	e.conn.Close()
	if err == nil {
		<-readErr
	}
	e.mu.Lock()
	for _, p := range e.peers {
		p.cancel()
	}
	e.mu.Unlock()
	e.wg.Wait()
	return err
}

func (e *Engine) jittered() time.Duration {
	f := 1 + e.cfg.BeaconJitter*(2*rand.Float64()-1) //nolint:gosec // jitter, not security
	return time.Duration(float64(e.cfg.BeaconInterval) * f)
}

// send encodes f with this node as sender and writes it to addr.
func (e *Engine) send(addr net.Addr, f *dtnpb.Frame) error {
	f.Sender = e.self
	b, err := wire.Encode(f)
	if err != nil {
		return err
	}
	if _, err := e.conn.WriteTo(b, addr); err != nil {
		return err
	}
	e.c.framesSent.Add(1)
	return nil
}

func (e *Engine) sendBeacons(ctx context.Context) {
	if len(e.cfg.BeaconTo) == 0 {
		return
	}
	digest, err := e.node.Store().Digest(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("store digest failed", "err", err)
		}
		return
	}
	c := e.node.Identity().Contact()
	f := &dtnpb.Frame{Body: &dtnpb.Frame_Beacon{Beacon: &dtnpb.Beacon{
		SigningKey: c.SigningKey, KemKey: c.KEMKey.Bytes(), Port: uint32(e.cfg.Port), StoreDigest: digest, //nolint:gosec // a port fits
	}}}
	for _, to := range e.cfg.BeaconTo {
		if err := e.send(to, f); err != nil {
			e.log.Debug("beacon send failed", "to", to.String(), "err", err)
			continue
		}
		e.c.beaconsSent.Add(1)
	}
}

func (e *Engine) expirePeers() {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, p := range e.peers {
		if now.Sub(p.lastSeen) > e.cfg.PeerTimeout {
			p.cancel()
			delete(e.peers, k)
			e.log.Info("neighbour lost", "peer", p.name, "contact", now.Sub(p.since).Round(time.Millisecond).String())
		}
	}
}

func (e *Engine) readLoop(ctx context.Context) error {
	buf := make([]byte, 2*wire.MaxFrameSize) // larger, so oversized datagrams are detected, not truncated
	for {
		k, from, err := e.conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		f, err := wire.Decode(buf[:k])
		if err != nil || len(f.GetSender()) != wire.IDSize {
			e.c.framesInvalid.Add(1)
			e.log.Debug("invalid frame", "from", from.String(), "err", err)
			continue
		}
		if bytes.Equal(f.GetSender(), e.self) {
			continue // our own broadcast
		}
		e.c.framesReceived.Add(1)
		switch body := f.GetBody().(type) {
		case *dtnpb.Frame_Beacon:
			e.onBeacon(ctx, f.GetSender(), from, body.Beacon)
		case *dtnpb.Frame_Summary:
			e.onSummary(ctx, f.GetSender(), from, body.Summary)
		case *dtnpb.Frame_Request:
			e.onRequest(f.GetSender(), body.Request)
		case *dtnpb.Frame_Bundle:
			e.onBundle(ctx, f.GetSender(), from, body.Bundle)
		case *dtnpb.Frame_Ack:
			e.onAck(f.GetSender(), body.Ack)
		case *dtnpb.Frame_Receipts:
			e.onReceipts(ctx, f.GetSender(), body.Receipts)
		}
	}
}

func (e *Engine) onBeacon(ctx context.Context, sender []byte, from net.Addr, b *dtnpb.Beacon) {
	c, err := identity.ContactFromKeys(b.GetSigningKey(), b.GetKemKey())
	if err != nil || !bytes.Equal(c.NodeID(), sender) || b.GetPort() == 0 || b.GetPort() > 65535 {
		e.c.framesInvalid.Add(1)
		e.log.Debug("invalid beacon", "from", from.String(), "err", err)
		return
	}
	addr := from
	if u, ok := from.(*net.UDPAddr); ok {
		addr = &net.UDPAddr{IP: u.IP, Port: int(b.GetPort()), Zone: u.Zone}
	}
	e.mu.Lock()
	p := e.touch(ctx, sender, addr, "beacon")
	p.digest = b.GetStoreDigest()
	e.mu.Unlock()
	poke(p.wake)
}

// touch records that sender is in contact at addr, starting its session if
// this is the first frame of a contact. Beacons are the usual start, but a
// Summary or bundle proves contact too: delivery can beat mutual discovery
// when our first beacon predated the neighbour's socket, and without a
// neighbour entry we could not route its receipts back (ADR 0011). A contact
// started that way still ends after PeerTimeout without beacons. Called
// with e.mu held.
func (e *Engine) touch(ctx context.Context, sender []byte, addr net.Addr, by string) *peer {
	now := e.now()
	p := e.peers[string(sender)]
	if p == nil {
		pctx, cancel := context.WithCancel(ctx)
		p = &peer{
			id: sender, name: identity.FormatID(sender), since: now, cancel: cancel,
			known: map[string]bool{}, gave: map[string]bool{}, rto: e.cfg.InitialRTO,
			wake: make(chan struct{}, 1), acks: make(chan ack, 16),
		}
		e.peers[string(sender)] = p
		e.wg.Go(func() { e.session(pctx, p) })
		e.log.Info("neighbour found", "peer", p.name, "addr", addr.String(), "by", by)
	}
	p.addr, p.lastSeen = addr, now
	return p
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// onSummary answers with a Request for every listed bundle this node does
// not know, then with the receipts it holds for listed bundles, so the
// sender can stop carrying those. It replies to the datagram's source, so it
// works even before the sender's beacon has arrived.
func (e *Engine) onSummary(ctx context.Context, sender []byte, from net.Addr, s *dtnpb.Summary) {
	e.mu.Lock()
	e.touch(ctx, sender, from, "summary")
	e.mu.Unlock()
	ids := make([][]byte, 0, len(s.GetIds()))
	for _, id := range s.GetIds() {
		if len(id) == wire.IDSize {
			ids = append(ids, id)
		}
	}
	want, err := e.node.Store().Unknown(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("store lookup failed", "err", err)
		}
		return
	}
	e.log.Debug("summary received", "peer", identity.FormatID(sender), "offered", len(s.GetIds()), "wanted", len(want))
	if err := e.send(from, &dtnpb.Frame{Body: &dtnpb.Frame_Request{Request: &dtnpb.Request{Ids: want, Round: s.GetRound()}}}); err != nil {
		e.log.Debug("request send failed", "err", err)
	}
	if len(want) == len(ids) {
		return // wants everything, so holds no receipt for any of it
	}
	rs, err := e.node.ReceiptsFor(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("receipt lookup failed", "err", err)
		}
		return
	}
	// Unacknowledged: if a Receipts frame is lost, the sender keeps its copy
	// and the receipt goes out again the next time it offers the bundle.
	for chunk := range slices.Chunk(rs, wire.MaxReceiptsPerFrame) {
		if err := e.send(from, &dtnpb.Frame{Body: &dtnpb.Frame_Receipts{Receipts: &dtnpb.Receipts{Receipts: chunk}}}); err != nil {
			e.log.Debug("receipts send failed", "err", err)
			return
		}
		e.c.receiptsSent.Add(uint64(len(chunk)))
	}
}

// onReceipts applies receipts a neighbour sent for bundles we offered it.
func (e *Engine) onReceipts(ctx context.Context, sender []byte, rs *dtnpb.Receipts) {
	for _, r := range rs.GetReceipts() {
		e.applyReceipt(ctx, sender, r)
	}
}

// applyReceipt purges our copy if r is genuine; a bad receipt is logged and
// counted, never applied.
func (e *Engine) applyReceipt(ctx context.Context, sender []byte, r *dtnpb.Receipt) {
	purged, err := e.node.ApplyReceipt(ctx, r)
	if err != nil {
		if ctx.Err() == nil {
			e.c.framesInvalid.Add(1)
			e.log.Warn("receipt refused", "peer", identity.FormatID(sender), "err", err)
		}
		return
	}
	if !purged {
		return
	}
	e.c.bundlesPurged.Add(1)
	// Pass the receipt back to whoever gave us the bundle: under Epidemic or
	// Spray-and-Wait it still carries a copy, and it is in contact now.
	id := string(r.GetBundleId())
	var back []*peer
	e.mu.Lock()
	for _, p := range e.peers {
		if p.gave[id] {
			delete(p.gave, id)
			back = append(back, p)
		}
	}
	e.mu.Unlock()
	for _, p := range back {
		e.mu.Lock()
		addr := p.addr
		e.mu.Unlock()
		if err := e.send(addr, &dtnpb.Frame{Body: &dtnpb.Frame_Receipts{Receipts: &dtnpb.Receipts{Receipts: []*dtnpb.Receipt{r}}}}); err != nil {
			e.log.Debug("receipt send failed", "err", err)
			continue
		}
		e.c.receiptsSent.Add(1)
	}
}

// onRequest turns the answer to our outstanding Summary into a send queue.
func (e *Engine) onRequest(sender []byte, r *dtnpb.Request) {
	e.mu.Lock()
	p := e.peers[string(sender)]
	if p == nil || p.offered == nil || r.GetRound() != p.round {
		e.mu.Unlock()
		return // unknown peer, or a late answer to an older round
	}
	want := map[string]bool{}
	for _, id := range r.GetIds() {
		want[string(id)] = true
	}
	for _, en := range p.offered {
		if want[string(en.ID)] {
			p.queue = append(p.queue, en)
		} else {
			p.known[string(en.ID)] = true
		}
	}
	p.offered = nil
	e.mu.Unlock()
	poke(p.wake)
}

// onBundle stores or delivers a bundle and acknowledges it once that is
// durable, attaching the delivery receipt if this node has one (it is the
// destination, or a relay that already learned of the delivery). Bundles
// that fail verification are not acknowledged.
func (e *Engine) onBundle(ctx context.Context, sender []byte, from net.Addr, b *dtnpb.Bundle) {
	v, out, err := e.node.Accept(ctx, b)
	if err != nil {
		e.log.Warn("bundle refused", "peer", identity.FormatID(sender), "err", err)
		return
	}
	if out == node.Stored || out == node.Delivered {
		e.c.bundlesReceived.Add(1)
	}
	e.mu.Lock()
	p := e.touch(ctx, sender, from, "bundle")
	p.known[string(v.ID)] = true // never offer a bundle back to where it came from
	if out == node.Stored {
		p.gave[string(v.ID)] = true
	}
	e.mu.Unlock()
	e.log.Debug("bundle received", "peer", identity.FormatID(sender), "id", identity.FormatID(v.ID), "outcome", out.String(), "hops", b.GetHopCount(), "copies", b.GetCopiesLeft())
	a := &dtnpb.Ack{BundleId: v.ID}
	if a.Receipt, err = e.node.Receipt(ctx, v.ID); err != nil {
		e.log.Error("receipt lookup failed", "err", err)
	}
	if err := e.send(from, &dtnpb.Frame{Body: &dtnpb.Frame_Ack{Ack: a}}); err != nil {
		e.log.Debug("ack send failed", "err", err)
		return
	}
	if a.Receipt != nil {
		e.c.receiptsSent.Add(1)
	}
}

func (e *Engine) onAck(sender []byte, a *dtnpb.Ack) {
	e.mu.Lock()
	p := e.peers[string(sender)]
	e.mu.Unlock()
	if p == nil {
		return
	}
	select {
	case p.acks <- ack{id: string(a.GetBundleId()), receipt: a.GetReceipt()}:
	default: // only stale acks can pile up; the session drains them
	}
}

// session sends to one neighbour until the contact ends: queued bundles
// first, then the next Summary, then it sleeps until poked.
func (e *Engine) session(ctx context.Context, p *peer) {
	for {
		for {
			en, ok := e.dequeue(p)
			if !ok {
				break
			}
			e.transfer(ctx, p, en)
			if ctx.Err() != nil {
				return
			}
		}
		e.summarize(ctx, p)
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		}
	}
}

func (e *Engine) dequeue(p *peer) (store.Entry, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(p.queue) == 0 {
		return store.Entry{}, false
	}
	en := p.queue[0]
	p.queue = p.queue[1:]
	return en, true
}

// summarize sends the next Summary unless one is still awaiting its Request.
// An unanswered Summary is replaced after MaxRTO: it or its Request was
// lost. The bound is generous on purpose: answering costs the neighbour a
// store lookup, which on slow flash can take far longer than a bundle RTT,
// and a too-eager retry makes every answer stale (a livelock seen in tests).
// Retries are only attempted when a beacon arrives anyway.
func (e *Engine) summarize(ctx context.Context, p *peer) {
	now := e.now()
	e.mu.Lock()
	pending := p.offered != nil && now.Sub(p.offeredAt) < e.cfg.MaxRTO
	e.mu.Unlock()
	if pending {
		return
	}
	all, err := e.node.Store().Bundles(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("store listing failed", "err", err)
		}
		return
	}

	e.mu.Lock()
	var offer []store.Entry
	more := false
	for _, en := range all { // already in offer order: priority, then age
		if !en.Expires.After(now) || p.known[string(en.ID)] || !e.cfg.Router.Offer(en, p.id) {
			continue
		}
		if len(offer) == wire.MaxIDsPerSummaryFrame {
			more = true
			break
		}
		offer = append(offer, en)
	}
	if len(offer) == 0 {
		p.offered = nil
		e.mu.Unlock()
		return
	}
	p.round++
	p.offered, p.offeredAt = offer, now
	round, addr := p.round, p.addr
	e.mu.Unlock()

	ids := make([][]byte, len(offer))
	for i, en := range offer {
		ids[i] = en.ID
	}
	f := &dtnpb.Frame{Body: &dtnpb.Frame_Summary{Summary: &dtnpb.Summary{Ids: ids, Round: round, More: more}}}
	if err := e.send(addr, f); err != nil {
		e.log.Debug("summary send failed", "err", err)
		return
	}
	e.c.summariesSent.Add(1)
	e.log.Debug("summary sent", "peer", p.name, "ids", len(ids), "round", round, "more", more)
}

// transfer sends one bundle stop-and-wait until it is acknowledged, the
// attempts run out, or the contact ends.
func (e *Engine) transfer(ctx context.Context, p *peer, en store.Entry) {
	// Reserve the hand-over first, against the current budget rather than
	// the one listed in the Summary: another session may have spent some.
	var h routing.Handover
	var spent uint32
	allowed := true
	err := e.node.Store().UpdateCopies(ctx, en.ID, func(cur uint32) uint32 {
		en.Copies = cur
		if !e.cfg.Router.Offer(en, p.id) {
			allowed = false
			return cur
		}
		h = e.cfg.Router.Handover(en, p.id)
		spent = cur - min(h.Keep, cur)
		return h.Keep
	})
	if errors.Is(err, store.ErrNotFound) {
		return // expired, evicted or purged since the Summary
	}
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("store update failed", "err", err)
		}
		return
	}
	if !allowed {
		return // its copies went to another neighbour meanwhile
	}
	if !e.send1(ctx, p, en, h) && spent > 0 {
		// Not acknowledged: give the copies back. If the peer did store it
		// and only every ack was lost (MaxAttempts in a row), it keeps the
		// given copies too and the network holds up to Give more than L
		// (ADR 0009). Losing copies instead would cost delivery.
		_ = e.node.Store().UpdateCopies(context.WithoutCancel(ctx), en.ID, func(cur uint32) uint32 { return cur + spent })
	}
}

// send1 transmits the bundle with the hand-over's copy budget and reports
// whether it was acknowledged.
func (e *Engine) send1(ctx context.Context, p *peer, en store.Entry, h routing.Handover) bool {
	data, err := e.node.Store().Get(ctx, en.ID)
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	if err != nil {
		if ctx.Err() == nil {
			e.log.Error("store read failed", "err", err)
		}
		return false
	}
	b := &dtnpb.Bundle{}
	if err := proto.Unmarshal(data, b); err != nil {
		e.log.Error("stored bundle unreadable", "id", identity.FormatID(en.ID), "err", err)
		return false
	}
	b.HopCount++
	b.CopiesLeft = h.Give
	f := &dtnpb.Frame{Body: &dtnpb.Frame_Bundle{Bundle: b}}
	want := string(en.ID)

	for attempt := 1; attempt <= e.cfg.MaxAttempts; attempt++ {
		e.mu.Lock()
		addr, rto := p.addr, p.rto
		e.mu.Unlock()
		sent := e.now()
		if err := e.send(addr, f); err != nil {
			e.log.Debug("bundle send failed", "err", err)
		}
		if attempt == 1 {
			e.c.bundlesSent.Add(1)
		} else {
			e.c.retransmissions.Add(1)
		}
		if a, ok := e.awaitAck(ctx, p, want, rto); ok {
			e.acked(ctx, p, en, h, a, attempt, e.now().Sub(sent))
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		e.mu.Lock()
		p.rto = min(2*p.rto, e.cfg.MaxRTO) // RFC 6298 §5.5: back off
		e.mu.Unlock()
	}
	e.c.bundlesGivenUp.Add(1)
	e.log.Info("bundle not acknowledged, will offer again", "peer", p.name, "id", identity.FormatID(en.ID), "attempts", e.cfg.MaxAttempts)
	return false
}

func (e *Engine) awaitAck(ctx context.Context, p *peer, want string, timeout time.Duration) (ack, bool) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ack{}, false
		case <-t.C:
			return ack{}, false
		case a := <-p.acks:
			if a.id == want {
				return a, true
			} // otherwise a late ack for an earlier bundle: keep waiting
		}
	}
}

func (e *Engine) acked(ctx context.Context, p *peer, en store.Entry, h routing.Handover, a ack, attempt int, rtt time.Duration) {
	e.c.bundlesAcked.Add(1)
	e.mu.Lock()
	p.known[string(en.ID)] = true
	if attempt == 1 { // Karn: only unambiguous samples
		e.sampleRTT(p, rtt)
	}
	e.mu.Unlock()
	e.log.Info("bundle forwarded", "peer", p.name, "id", identity.FormatID(en.ID), "attempts", attempt, "rtt", rtt.String(), "copies_given", h.Give)
	if a.receipt != nil {
		e.applyReceipt(ctx, p.id, a.receipt) // deletes our copy if genuine
	}
	if h.DropLocal {
		if err := e.node.Store().Delete(ctx, en.ID); err != nil && ctx.Err() == nil {
			e.log.Error("delete after forwarding failed", "err", err)
		}
	}
}

// sampleRTT updates SRTT, RTTVAR and RTO as in RFC 6298 §2 (α = 1/8, β = 1/4,
// K = 4, clock granularity folded into MinRTO). Called with e.mu held.
func (e *Engine) sampleRTT(p *peer, r time.Duration) {
	if p.srtt == 0 {
		p.srtt, p.rttvar = r, r/2
	} else {
		d := p.srtt - r
		if d < 0 {
			d = -d
		}
		p.rttvar = (3*p.rttvar + d) / 4
		p.srtt = (7*p.srtt + r) / 8
	}
	p.rto = min(max(p.srtt+4*p.rttvar, e.cfg.MinRTO), e.cfg.MaxRTO)
}
