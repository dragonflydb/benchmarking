package replication

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeServer struct {
	t        *testing.T
	ln       net.Listener
	handlers map[string]func(args []string) string
	wg       sync.WaitGroup
}

func startFake(t *testing.T) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fs := &fakeServer{
		t:        t,
		ln:       ln,
		handlers: map[string]func(args []string) string{},
	}
	fs.wg.Add(1)
	go fs.serve()
	return fs
}

func (fs *fakeServer) addr() (string, int) {
	h, p, err := net.SplitHostPort(fs.ln.Addr().String())
	if err != nil {
		fs.t.Fatalf("split addr: %v", err)
	}
	port := 0
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}

func (fs *fakeServer) on(cmd string, handler func(args []string) string) {
	fs.handlers[strings.ToUpper(cmd)] = handler
}

func (fs *fakeServer) close() {
	_ = fs.ln.Close()
	fs.wg.Wait()
}

func (fs *fakeServer) serve() {
	defer fs.wg.Done()
	for {
		conn, err := fs.ln.Accept()
		if err != nil {
			return
		}
		fs.wg.Add(1)
		go fs.handle(conn)
	}
}

func (fs *fakeServer) handle(conn net.Conn) {
	defer fs.wg.Done()
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		args, err := readArrayOfBulk(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			return
		}
		h, ok := fs.handlers[strings.ToUpper(args[0])]
		if !ok {
			_, _ = conn.Write([]byte("-ERR unknown command\r\n"))
			continue
		}
		reply := h(args)
		if _, err := conn.Write([]byte(reply)); err != nil {
			return
		}
	}
}

func readArrayOfBulk(r *bufio.Reader) ([]string, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	if prefix != '*' {
		return nil, readLineErr(r)
	}
	line, err := readCRLFLine(r)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, c := range line {
		n = n*10 + int(c-'0')
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		tag, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if tag != '$' {
			return nil, err
		}
		lenLine, err := readCRLFLine(r)
		if err != nil {
			return nil, err
		}
		ln := 0
		for _, c := range lenLine {
			ln = ln*10 + int(c-'0')
		}
		buf := make([]byte, ln)
		if _, err := r.Read(buf); err != nil {
			return nil, err
		}
		_, _ = r.Discard(2)
		args = append(args, string(buf))
	}
	return args, nil
}

func readLineErr(r *bufio.Reader) error {
	_, _ = r.ReadString('\n')
	return nil
}

func TestRESPClient_SetGetInfoFlushallPing(t *testing.T) {
	fs := startFake(t)
	defer fs.close()

	fs.on("PING", func(args []string) string {
		return "+PONG\r\n"
	})
	fs.on("SET", func(args []string) string {
		if len(args) != 3 || args[1] != "READY" || args[2] != "true" {
			t.Errorf("SET args: %+v", args)
		}
		return "+OK\r\n"
	})
	fs.on("GET", func(args []string) string {
		if len(args) != 2 || args[1] != "READY" {
			t.Errorf("GET args: %+v", args)
		}
		return "$4\r\ntrue\r\n"
	})
	fs.on("INFO", func(args []string) string {
		body := "# Replication\r\nrole:master\r\nconnected_slaves:1\r\n"
		return "$" + intStr(len(body)) + "\r\n" + body + "\r\n"
	})
	fs.on("FLUSHALL", func(args []string) string {
		if len(args) != 2 || strings.ToUpper(args[1]) != "ASYNC" {
			t.Errorf("FLUSHALL args: got %+v, want [FLUSHALL ASYNC]", args)
		}
		return "+OK\r\n"
	})

	host, port := fs.addr()
	c, err := Dial(host, port, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	if err := c.Ping(time.Second); err != nil {
		t.Errorf("Ping: %v", err)
	}
	if err := c.Set(time.Second, "READY", "true"); err != nil {
		t.Errorf("Set: %v", err)
	}
	val, ok, err := c.Get(time.Second, "READY")
	if err != nil {
		t.Errorf("Get: %v", err)
	}
	if !ok || val != "true" {
		t.Errorf("Get: got (%q,%v), want (\"true\",true)", val, ok)
	}

	info, err := c.Info(time.Second, "replication")
	if err != nil {
		t.Errorf("Info: %v", err)
	}
	if !strings.Contains(info, "connected_slaves:1") {
		t.Errorf("info body missing connected_slaves: %q", info)
	}
	if n := ConnectedSlaves(info); n != 1 {
		t.Errorf("ConnectedSlaves: got %d want 1", n)
	}

	if err := c.FlushAll(time.Second); err != nil {
		t.Errorf("FlushAll: %v", err)
	}
}

func TestConnectedSlaves(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"role:master\r\nconnected_slaves:2\r\n", 2},
		{"connected_slaves:0", 0},
		{"role:master", 0},
		{"", 0},
		{"connected_slaves:not-a-number", 0},
	}
	for _, c := range cases {
		if got := ConnectedSlaves(c.in); got != c.want {
			t.Errorf("ConnectedSlaves(%q): got %d want %d", c.in, got, c.want)
		}
	}
}

func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}
