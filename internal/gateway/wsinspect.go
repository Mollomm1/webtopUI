package gateway

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Spike S6: Selkies clients send input as WebSocket text messages whose
// first comma-separated field names the event. These prefixes are user input
// (pointer, keys, key heartbeat while held, key release, gamepad, scroll,
// touch, pointer lock); stats, pings, settings and requests are not.
var inputPrefixes = map[string]bool{"m": true, "m2": true, "kd": true, "ku": true, "kh": true, "kr": true,
	"js": true, "sf": true, "sfe": true, "co": true, "p": true}

// IsInputMessage reports whether a client→server text message is user input.
func IsInputMessage(prefix []byte) bool {
	n := len(prefix)
	for i, b := range prefix {
		if b == ',' {
			n = i
			break
		}
	}
	return inputPrefixes[string(prefix[:n])]
}

// frameParser follows the client→server WebSocket byte stream (RFC 6455;
// client frames are always masked) and calls onInput for each text message
// that is user input. It never changes the bytes. Compression is not
// negotiated (the gateway strips Sec-WebSocket-Extensions), so payloads are
// plain text.
type frameParser struct {
	onInput func()

	state    int // 0 header, 1 ext length, 2 mask key, 3 payload
	hdr      [2]byte
	hdrN     int
	ext      [8]byte
	extN     int
	extLen   int
	mask     [4]byte
	maskN    int
	remain   uint64
	pos      uint64 // payload offset within the current frame
	opcode   byte
	inText   bool // inside a fragmented text message
	first    bool // current frame starts a message
	prefix   [8]byte
	prefixN  int
	checked  bool
	disabled bool // the stream stopped looking like WebSocket frames
}

func (p *frameParser) feed(b []byte) {
	for len(b) > 0 && !p.disabled {
		switch p.state {
		case 0:
			p.hdr[p.hdrN] = b[0]
			p.hdrN++
			b = b[1:]
			if p.hdrN < 2 {
				continue
			}
			p.hdrN = 0
			p.opcode = p.hdr[0] & 0x0f
			if p.hdr[1]&0x80 == 0 { // client frames must be masked
				p.disabled = true
				return
			}
			switch l := p.hdr[1] & 0x7f; l {
			case 126:
				p.extLen, p.state = 2, 1
			case 127:
				p.extLen, p.state = 8, 1
			default:
				p.remain = uint64(l)
				p.state = 2
			}
			p.extN, p.maskN = 0, 0
		case 1:
			p.ext[p.extN] = b[0]
			p.extN++
			b = b[1:]
			if p.extN == p.extLen {
				var n uint64
				for i := 0; i < p.extLen; i++ {
					n = n<<8 | uint64(p.ext[i])
				}
				p.remain = n
				p.state = 2
			}
		case 2:
			p.mask[p.maskN] = b[0]
			p.maskN++
			b = b[1:]
			if p.maskN == 4 {
				p.startPayload()
			}
		case 3:
			n := uint64(len(b))
			if n > p.remain {
				n = p.remain
			}
			if p.first && !p.checked {
				for i := uint64(0); i < n && p.prefixN < len(p.prefix); i++ {
					c := b[i] ^ p.mask[(p.pos+i)%4]
					p.prefix[p.prefixN] = c
					p.prefixN++
					if c == ',' {
						p.check()
						break
					}
				}
				if p.prefixN == len(p.prefix) {
					p.check()
				}
			}
			p.pos += n
			p.remain -= n
			b = b[n:]
			if p.remain == 0 {
				p.endPayload()
			}
		}
	}
}

func (p *frameParser) startPayload() {
	fin := p.hdr[0]&0x80 != 0
	p.pos, p.prefixN, p.checked = 0, 0, false
	switch p.opcode {
	case 1: // text: a new message
		p.first = true
		p.inText = !fin
	case 0: // continuation: the prefix was in the first fragment
		p.first = false
		if fin {
			p.inText = false
		}
	default: // binary, control
		p.first = false
	}
	p.state = 3
	if p.remain == 0 {
		p.endPayload()
	}
}

func (p *frameParser) check() {
	if !p.checked {
		p.checked = true
		if IsInputMessage(p.prefix[:p.prefixN]) && p.onInput != nil {
			p.onInput()
		}
	}
}

func (p *frameParser) endPayload() {
	if p.first && !p.checked {
		p.check() // a short message without a comma ("kr")
	}
	p.state = 0
}

// inspectConn reports input from the client side of a hijacked WebSocket.
type inspectConn struct {
	net.Conn
	p *frameParser
}

func (c *inspectConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.p.feed(b[:n])
	}
	return n, err
}

// inspectWriter wraps the ResponseWriter of an upgrade so the reverse proxy
// gets an inspecting connection when it hijacks it.
type inspectWriter struct {
	http.ResponseWriter
	onInput func()
}

func (w *inspectWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer cannot hijack")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	return &inspectConn{Conn: conn, p: &frameParser{onInput: w.onInput}}, brw, nil
}

func (w *inspectWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// throttle calls fn at most once per interval.
func throttle(interval time.Duration, fn func()) func() {
	var last atomic.Int64
	return func() {
		now := time.Now().UnixNano()
		if prev := last.Load(); now-prev >= int64(interval) && last.CompareAndSwap(prev, now) {
			fn()
		}
	}
}
