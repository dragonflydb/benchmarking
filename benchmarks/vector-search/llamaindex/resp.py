"""Minimal RESP2 client over a raw socket.

No client library is involved, so results depend only on the wire shape the
harness sends. Commands are encoded once up front (encode()) and can be
pipelined (send_many()).
"""
import socket


class RespError(Exception):
    pass


def encode(*args):
    out = [b"*%d\r\n" % len(args)]
    for a in args:
        if isinstance(a, bytes):
            b = a
        elif isinstance(a, str):
            b = a.encode()
        else:
            b = str(a).encode()
        out.append(b"$%d\r\n" % len(b))
        out.append(b)
        out.append(b"\r\n")
    return b"".join(out)


class Conn:
    def __init__(self, host="127.0.0.1", port=6379, timeout=600):
        self.sock = socket.create_connection((host, port), timeout=timeout)
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.buf = bytearray()
        self.pos = 0

    def close(self):
        try:
            self.sock.close()
        except OSError:
            pass

    # ---- reading -------------------------------------------------------
    def _fill(self):
        if self.pos > 1 << 20:
            del self.buf[: self.pos]
            self.pos = 0
        chunk = self.sock.recv(1 << 20)
        if not chunk:
            raise ConnectionError("server closed connection")
        self.buf += chunk

    def _line(self):
        while True:
            i = self.buf.find(b"\r\n", self.pos)
            if i >= 0:
                line = bytes(self.buf[self.pos : i])
                self.pos = i + 2
                return line
            self._fill()

    def _bulk(self, n):
        while len(self.buf) - self.pos < n + 2:
            self._fill()
        data = bytes(self.buf[self.pos : self.pos + n])
        self.pos += n + 2
        return data

    def read(self):
        line = self._line()
        t, rest = line[:1], line[1:]
        if t == b"+":
            return rest.decode()
        if t == b"-":
            return RespError(rest.decode())
        if t == b":":
            return int(rest)
        if t == b"$":
            n = int(rest)
            return None if n < 0 else self._bulk(n)
        if t == b"*":
            n = int(rest)
            return None if n < 0 else [self.read() for _ in range(n)]
        # RESP3 types, in case a server answers with them
        if t == b",":
            return float(rest)
        if t == b"%":
            n = int(rest)
            out = []
            for _ in range(n):
                out.append(self.read())
                out.append(self.read())
            return out
        if t == b"_":
            return None
        raise RespError("unknown RESP type %r" % line[:20])

    # ---- commands ------------------------------------------------------
    def raw(self, payload):
        self.sock.sendall(payload)
        r = self.read()
        if isinstance(r, RespError):
            raise r
        return r

    def cmd(self, *args):
        return self.raw(encode(*args))

    def send_many(self, payloads):
        """Pipeline pre-encoded commands; return replies (errors raised)."""
        self.sock.sendall(b"".join(payloads))
        replies = [self.read() for _ in payloads]
        for r in replies:
            if isinstance(r, RespError):
                raise r
        return replies


def to_str(x):
    return x.decode() if isinstance(x, bytes) else x


def pairs_to_dict(lst):
    """FT.INFO and similar replies are flat key/value lists."""
    d = {}
    if not isinstance(lst, list):
        return d
    for i in range(0, len(lst) - 1, 2):
        k = to_str(lst[i])
        if isinstance(k, str):
            d[k] = lst[i + 1]
    return d
