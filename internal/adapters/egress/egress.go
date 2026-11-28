// Package egress keeps Cobranch's own connections out of the address ranges runs may not reach, unless the
// operator allowed them: webhooks' receivers, other clusters' API servers and mirrors' remotes. It checks each address it dials, rather
// than the name it resolved, so a name that resolves into a refused range is refused too.
package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// Prefixes parses CIDRs.
func Prefixes(cidrs []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, fmt.Errorf("range %q: %w", c, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// Guard refuses connections to an address in Deny and not in Allow, and to an unspecified one, with Refused.
type Guard struct {
	Deny, Allow []netip.Prefix
	// Refused is the error a refusal wraps, which its callers tell it by.
	Refused error
}

// Check refuses an address the Guard may not connect to.
func (g Guard) Check(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("reading address %q: %w", address, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("reading address %q: %w", address, err)
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() {
		return fmt.Errorf("%w: %s", g.Refused, ip)
	}
	for _, p := range g.Allow {
		if p.Contains(ip) {
			return nil
		}
	}
	for _, p := range g.Deny {
		if p.Contains(ip) {
			return fmt.Errorf("%w: %s, in %s", g.Refused, ip, p)
		}
	}
	return nil
}

// Dialer connects within timeout, checking each address it dials.
func (g Guard) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		return g.Check(address)
	}}
}

// Proxy is an HTTP proxy that only tunnels (CONNECT), through connections the Guard checks, each made within timeout:
// what a program Cobranch runs, such as Git, dials through, so it reaches no address Cobranch itself may not. It
// answers 403 for an address the Guard refuses and 502 for one it can't reach.
func (g Guard) Proxy(timeout time.Duration) http.Handler {
	dialer := g.Dialer(timeout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "this proxy only tunnels", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := dialer.DialContext(r.Context(), "tcp", r.Host)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, g.Refused) {
				status = http.StatusForbidden
			}
			http.Error(w, err.Error(), status)
			return
		}
		defer func() { _ = upstream.Close() }() // the tunnel is over; nothing to tell
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "this server can't tunnel", http.StatusInternalServerError)
			return
		}
		client, buffered, err := hijacker.Hijack()
		if err != nil {
			return // the client is gone
		}
		defer func() { _ = client.Close() }() // the tunnel is over; nothing to tell
		if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
			return // the client is gone
		}
		pipe(upstream, hijacked{Reader: buffered, Conn: client})
	})
}

// hijacked is a client's connection once the proxy took it over: what the server had read ahead of it comes first.
type hijacked struct {
	io.Reader
	net.Conn
}

func (h hijacked) Read(p []byte) (int, error) { return h.Reader.Read(p) } //nolint:wrapcheck // a connection's own read

// CloseWrite tells the client that its remote stopped sending.
func (h hijacked) CloseWrite() error {
	if tcp, ok := h.Conn.(*net.TCPConn); ok {
		return tcp.CloseWrite() //nolint:wrapcheck // a connection's own close
	}
	return h.Close() //nolint:wrapcheck // a connection's own close
}

// pipe copies each way between a and b until both ways end: when one end stops sending, the other is told, and may
// still finish what it was sending.
func pipe(a, b io.ReadWriter) {
	done := make(chan struct{}, 2)
	for _, way := range [][2]io.ReadWriter{{a, b}, {b, a}} {
		go func() {
			_, _ = io.Copy(way[0], way[1]) // an end closing is how a tunnel ends
			closeWrite(way[0])
			done <- struct{}{}
		}()
	}
	<-done
	<-done
}

// closeWrite tells w's other end that nothing more comes, when w can say so, and closes it otherwise.
func closeWrite(w io.Writer) {
	switch end := w.(type) {
	case interface{ CloseWrite() error }:
		_ = end.CloseWrite() // the end is gone already; nothing to tell
	case io.Closer:
		_ = end.Close() // the end is gone already; nothing to tell
	}
}

// Tunnel connects in and out to target through the proxy at proxyAddr, until either end closes: what an SSH client's
// ProxyCommand runs, so SSH dials through the Guard as HTTPS does.
func Tunnel(ctx context.Context, proxyAddr, target string, in io.Reader, out io.Writer) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return fmt.Errorf("reaching the proxy: %w", err)
	}
	defer func() { _ = conn.Close() }() // the tunnel is over; nothing to tell
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		return fmt.Errorf("asking the proxy for %s: %w", target, err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return fmt.Errorf("reading the proxy's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024)) // the status says enough without it
		return fmt.Errorf("the proxy refused %s: %s: %s", target, resp.Status, strings.TrimSpace(string(body)))
	}
	go func() {
		_, _ = io.Copy(conn, in) // in ending, or the remote closing, ends the tunnel either way
		closeWrite(conn)         // the remote may still be answering what in sent
	}()
	if _, err := io.Copy(out, reader); err != nil {
		return fmt.Errorf("reading from %s: %w", target, err)
	}
	return nil
}
