package replication

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// RESPClient is a minimal RESP2 client covering the few commands the
// replication scenario needs: PING, SET, GET, INFO, and FLUSHALL.
type RESPClient struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
}

// Dial opens a TCP connection to host:port with the given connect timeout.
// Command timeouts are set per call.
func Dial(host string, port int, timeout time.Duration) (*RESPClient, error) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), timeout)
	if err != nil {
		return nil, fmt.Errorf("dial %s:%d: %w", host, port, err)
	}
	return newRESPFromConn(conn), nil
}

// Tunneler is the minimal surface DialVia needs from an SSH client.
// Implemented by *remote.SSHClient.
type Tunneler interface {
	DialTunnel(network, addr string) (net.Conn, error)
}

// DialVia opens a TCP connection to host:port from the remote side of t,
// tunneling RESP over SSH. Used when the target listens on a private VPC IP.
// host is resolved on the remote side, so "127.0.0.1" targets the instance
// t is connected to.
func DialVia(t Tunneler, host string, port int, timeout time.Duration) (*RESPClient, error) {
	// The ssh package has no Dial-with-timeout, so race the dial
	// against a timer.
	type dialResult struct {
		conn net.Conn
		err  error
	}
	ch := make(chan dialResult, 1)
	go func() {
		c, err := t.DialTunnel("tcp", fmt.Sprintf("%s:%d", host, port))
		ch <- dialResult{conn: c, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("tunnel dial %s:%d: %w", host, port, r.err)
		}
		return newRESPFromConn(r.conn), nil
	case <-time.After(timeout):
		// Drain a late result so the conn isn't leaked.
		go func() {
			if r := <-ch; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, fmt.Errorf("tunnel dial %s:%d: timeout after %s", host, port, timeout)
	}
}

func newRESPFromConn(conn net.Conn) *RESPClient {
	return &RESPClient{
		conn: conn,
		r:    bufio.NewReader(conn),
		w:    bufio.NewWriter(conn),
	}
}

func (c *RESPClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// Ping issues a PING and verifies the PONG reply.
func (c *RESPClient) Ping(timeout time.Duration) error {
	reply, err := c.Do(timeout, "PING")
	if err != nil {
		return err
	}
	if s, ok := reply.(string); !ok || strings.ToUpper(s) != "PONG" {
		return fmt.Errorf("unexpected PING reply: %v", reply)
	}
	return nil
}

// Set issues SET key value.
func (c *RESPClient) Set(timeout time.Duration, key, value string) error {
	_, err := c.Do(timeout, "SET", key, value)
	return err
}

// Get returns the string value of key, or ("", false, nil) if the key
// does not exist.
func (c *RESPClient) Get(timeout time.Duration, key string) (string, bool, error) {
	reply, err := c.Do(timeout, "GET", key)
	if err != nil {
		return "", false, err
	}
	if reply == nil {
		return "", false, nil
	}
	s, ok := reply.(string)
	if !ok {
		return "", false, fmt.Errorf("unexpected GET reply type: %T", reply)
	}
	return s, true, nil
}

// Info returns the raw text of INFO <section>.
func (c *RESPClient) Info(timeout time.Duration, section string) (string, error) {
	reply, err := c.Do(timeout, "INFO", section)
	if err != nil {
		return "", err
	}
	s, ok := reply.(string)
	if !ok {
		return "", fmt.Errorf("unexpected INFO reply type: %T", reply)
	}
	return s, nil
}

// FlushAll empties every keyspace on the server. It uses FLUSHALL ASYNC
// because the synchronous form can block for tens of seconds after a
// heavily loaded run.
func (c *RESPClient) FlushAll(timeout time.Duration) error {
	_, err := c.Do(timeout, "FLUSHALL", "ASYNC")
	return err
}

// Do sends one command as a RESP array of bulk strings and reads one reply.
func (c *RESPClient) Do(timeout time.Duration, args ...string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("Do: no args")
	}
	if timeout > 0 {
		_ = c.conn.SetDeadline(time.Now().Add(timeout))
		defer c.conn.SetDeadline(time.Time{})
	}
	fmt.Fprintf(c.w, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(c.w, "$%d\r\n%s\r\n", len(a), a)
	}
	if err := c.w.Flush(); err != nil {
		return nil, fmt.Errorf("write: %w", err)
	}
	return readReply(c.r)
}

func readReply(r *bufio.Reader) (any, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("read prefix: %w", err)
	}
	line, err := readCRLFLine(r)
	if err != nil {
		return nil, fmt.Errorf("read line: %w", err)
	}
	switch prefix {
	case '+':
		return line, nil
	case '-':
		return nil, fmt.Errorf("RESP error: %s", line)
	case ':':
		n, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse int: %w", err)
		}
		return n, nil
	case '$':
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("parse bulk length: %w", err)
		}
		if n < 0 {
			return nil, nil // nil bulk
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("read bulk body: %w", err)
		}
		// Trailing CRLF.
		if _, err := r.Discard(2); err != nil {
			return nil, fmt.Errorf("discard trailing crlf: %w", err)
		}
		return string(buf), nil
	case '*':
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("parse array length: %w", err)
		}
		if n < 0 {
			return nil, nil
		}
		items := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := readReply(r)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return items, nil
	}
	return nil, fmt.Errorf("unknown RESP prefix %q", prefix)
}

func readCRLFLine(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		ch, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		if ch == '\r' {
			next, err := r.ReadByte()
			if err != nil {
				return "", err
			}
			if next == '\n' {
				return b.String(), nil
			}
			b.WriteByte(ch)
			b.WriteByte(next)
			continue
		}
		b.WriteByte(ch)
	}
}

// ConnectedSlaves parses the "connected_slaves:N" line from an INFO
// replication payload. It returns 0 if the field is absent.
func ConnectedSlaves(infoReplication string) int {
	for _, line := range strings.Split(infoReplication, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "connected_slaves:") {
			n, err := strconv.Atoi(strings.TrimPrefix(line, "connected_slaves:"))
			if err != nil {
				return 0
			}
			return n
		}
	}
	return 0
}
