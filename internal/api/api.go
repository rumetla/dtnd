// Package api is dtnd's local control API: HTTP/JSON over a Unix socket in
// the data directory. Only processes that can open the socket (the data
// directory is 0700) can talk to it; there is no network listener.
//
//	GET  /v1/whoami   node ID and contact card
//	POST /v1/send     {"to": card|"self", "text", "priority", "lifetime_s"}
//	GET  /v1/inbox    delivered messages, newest first
//	GET  /v1/store    store statistics and the stored bundles
//	GET  /v1/peers    routing strategy, current neighbours, link counters
//
// curl works for debugging:
//
//	curl --unix-socket dtnd-data/dtnd.sock http://dtnd/v1/whoami
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rumetla/dtnd/internal/bundle"
	"github.com/rumetla/dtnd/internal/cl"
	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/routing"
	"github.com/rumetla/dtnd/internal/store"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// SocketName is the socket file inside the data directory.
const SocketName = "dtnd.sock"

// DefaultLifetime applies when a send request gives none.
const DefaultLifetime = 24 * time.Hour

// Wire types, shared with the client.
type (
	WhoAmI struct {
		NodeID  string `json:"node_id"`
		Contact string `json:"contact"`
	}
	SendRequest struct {
		To        string `json:"to"`
		Text      string `json:"text"`
		Priority  string `json:"priority,omitempty"`   // normal (default), high, sos
		LifetimeS int64  `json:"lifetime_s,omitempty"` // default 24 h
	}
	SendResponse struct {
		ID      string `json:"id"`
		Outcome string `json:"outcome"`
	}
	Message struct {
		ID       string    `json:"id"`
		From     string    `json:"from"`
		Priority string    `json:"priority"`
		Created  time.Time `json:"created"`
		Received time.Time `json:"received"`
		Text     string    `json:"text"`
	}
	Bundle struct {
		ID          string    `json:"id"`
		Destination string    `json:"destination"`
		Priority    string    `json:"priority"`
		Created     time.Time `json:"created"`
		Expires     time.Time `json:"expires"`
		Size        int       `json:"size"`
		Copies      uint32    `json:"copies"` // Spray-and-Wait budget; 0 if not counted
	}
	StoreInfo struct {
		Bundles  int      `json:"bundles"`
		Bytes    int64    `json:"bytes"`
		Inbox    int      `json:"inbox"`
		Receipts int      `json:"receipts"` // delivery receipts on file
		List     []Bundle `json:"list"`
	}
	Neighbour struct {
		NodeID   string    `json:"node_id"`
		Addr     string    `json:"addr"`
		Since    time.Time `json:"since"`
		LastSeen time.Time `json:"last_seen"`
		RTOMs    int64     `json:"rto_ms"`
		Known    int       `json:"known"`  // bundle IDs it has or does not want
		Queued   int       `json:"queued"` // bundles waiting to be sent to it
	}
	Peers struct {
		Router     string      `json:"router"`
		Neighbours []Neighbour `json:"neighbours"`
		Stats      cl.Stats    `json:"stats"`
	}
	Error struct {
		Error string `json:"error"`
	}
)

// Links is the convergence layer as the API sees it (*cl.Engine).
type Links interface {
	Neighbours() []cl.Neighbour
	Stats() cl.Stats
	Router() routing.Router
}

// ParsePriority maps "normal", "high", "sos" (any case) to a priority.
func ParsePriority(s string) (dtnpb.Priority, error) {
	switch strings.ToLower(s) {
	case "", "normal":
		return dtnpb.Priority_PRIORITY_NORMAL, nil
	case "high":
		return dtnpb.Priority_PRIORITY_HIGH, nil
	case "sos":
		return dtnpb.Priority_PRIORITY_SOS, nil
	default:
		return 0, fmt.Errorf("unknown priority %q (want normal, high or sos)", s)
	}
}

// PriorityName is the inverse of ParsePriority.
func PriorityName(p int32) string {
	switch dtnpb.Priority(p) {
	case dtnpb.Priority_PRIORITY_HIGH:
		return "high"
	case dtnpb.Priority_PRIORITY_SOS:
		return "sos"
	default:
		return "normal"
	}
}

// Server serves the API for one node.
type Server struct {
	node  *node.Node
	links Links
	log   *slog.Logger
}

// NewServer returns a server for n. links may be nil, for a node without
// networking; /v1/peers then reports an error.
func NewServer(n *node.Node, links Links, log *slog.Logger) *Server {
	return &Server{node: n, links: links, log: log}
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/whoami", s.whoami)
	mux.HandleFunc("POST /v1/send", s.send)
	mux.HandleFunc("GET /v1/inbox", s.inbox)
	mux.HandleFunc("GET /v1/store", s.storeInfo)
	mux.HandleFunc("GET /v1/peers", s.peers)
	return mux
}

func (s *Server) whoami(w http.ResponseWriter, _ *http.Request) {
	id := s.node.Identity()
	writeJSON(w, http.StatusOK, WhoAmI{NodeID: identity.FormatID(id.NodeID()), Contact: id.Contact().String()})
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var req SendRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("bad request body: %w", err))
		return
	}
	var to identity.Contact
	if req.To == "self" {
		to = s.node.Identity().Contact()
	} else {
		c, err := identity.ParseContact(req.To)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		to = c
	}
	if req.Text == "" || !utf8.ValidString(req.Text) {
		writeError(w, http.StatusBadRequest, errors.New("text must be non-empty UTF-8"))
		return
	}
	prio, err := ParsePriority(req.Priority)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	lifetime := DefaultLifetime
	if req.LifetimeS != 0 {
		lifetime = time.Duration(req.LifetimeS) * time.Second
	}

	res, err := s.node.Send(r.Context(), to, []byte(req.Text), prio, lifetime)
	switch {
	case errors.Is(err, bundle.ErrTooLarge), errors.Is(err, bundle.ErrBadLifetime), errors.Is(err, bundle.ErrInvalid):
		writeError(w, http.StatusBadRequest, err)
		return
	case errors.Is(err, store.ErrFull):
		writeError(w, http.StatusInsufficientStorage, err)
		return
	case err != nil:
		s.log.Error("send failed", "err", err)
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, SendResponse{ID: identity.FormatID(res.ID), Outcome: res.Outcome.String()})
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.node.Store().Inbox(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, Message{
			ID: identity.FormatID(m.ID), From: identity.FormatID(m.Source), Priority: PriorityName(m.Priority),
			Created: m.Created.UTC(), Received: m.Received.UTC(), Text: string(m.Payload),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) storeInfo(w http.ResponseWriter, r *http.Request) {
	st, err := s.node.Store().Stats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	list, err := s.node.Store().Bundles(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	info := StoreInfo{Bundles: st.Bundles, Bytes: st.Bytes, Inbox: st.Inbox, Receipts: st.Receipts, List: make([]Bundle, 0, len(list))}
	for _, e := range list {
		info.List = append(info.List, Bundle{
			ID: identity.FormatID(e.ID), Destination: identity.FormatID(e.Destination), Priority: PriorityName(e.Priority),
			Created: e.Created.UTC(), Expires: e.Expires.UTC(), Size: e.Size, Copies: e.Copies,
		})
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) peers(w http.ResponseWriter, _ *http.Request) {
	if s.links == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("networking is not running"))
		return
	}
	out := Peers{Router: s.links.Router().Name(), Stats: s.links.Stats(), Neighbours: []Neighbour{}}
	for _, n := range s.links.Neighbours() {
		out.Neighbours = append(out.Neighbours, Neighbour{
			NodeID: identity.FormatID(n.ID), Addr: n.Addr, Since: n.Since.UTC(), LastSeen: n.LastSeen.UTC(),
			RTOMs: n.RTO.Milliseconds(), Known: n.Known, Queued: n.Queued,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, Error{Error: err.Error()})
}

// Listen opens the Unix socket at path. A socket file left behind by a
// crashed daemon is removed; a socket another daemon is still serving is an
// error, so two daemons can never share one data directory.
func Listen(path string) (net.Listener, error) {
	// Linux limits a socket path to 108 bytes including the terminating NUL
	// (sun_path in unix(7)); bind fails with a cryptic EINVAL beyond that.
	if len(path) > 107 {
		return nil, fmt.Errorf("api: socket path %q is %d bytes, the limit is 107; use a shorter -data-dir", path, len(path))
	}
	if _, err := os.Stat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("api: another dtnd is already serving %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("api: remove stale socket: %w", err)
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("api: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, fmt.Errorf("api: %w", err)
	}
	return l, nil
}

// Client talks to a dtnd over its socket.
type Client struct {
	http *http.Client
}

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	return &Client{http: &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}},
	}}
}

func (c *Client) do(ctx context.Context, method, route string, body, out any) error {
	var rd *strings.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://dtnd"+route, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach dtnd (is it running, and is -data-dir right?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e Error
		if json.NewDecoder(resp.Body).Decode(&e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("dtnd returned %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// WhoAmI returns the node's ID and contact card.
func (c *Client) WhoAmI(ctx context.Context) (WhoAmI, error) {
	var out WhoAmI
	return out, c.do(ctx, http.MethodGet, "/v1/whoami", nil, &out)
}

// Send asks the node to create and store (or deliver) a bundle.
func (c *Client) Send(ctx context.Context, req SendRequest) (SendResponse, error) {
	var out SendResponse
	return out, c.do(ctx, http.MethodPost, "/v1/send", req, &out)
}

// Inbox lists delivered messages.
func (c *Client) Inbox(ctx context.Context) ([]Message, error) {
	var out []Message
	return out, c.do(ctx, http.MethodGet, "/v1/inbox", nil, &out)
}

// Peers returns the current neighbours and link counters.
func (c *Client) Peers(ctx context.Context) (Peers, error) {
	var out Peers
	return out, c.do(ctx, http.MethodGet, "/v1/peers", nil, &out)
}

// Store returns store statistics and contents.
func (c *Client) Store(ctx context.Context) (StoreInfo, error) {
	var out StoreInfo
	return out, c.do(ctx, http.MethodGet, "/v1/store", nil, &out)
}
