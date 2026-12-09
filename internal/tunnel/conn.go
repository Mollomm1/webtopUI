package tunnel

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// streamConn is a net.Conn over one HTTP/2 stream: reads come from the
// peer's half (a response or request body), writes go to ours (a pipe that
// feeds the request body, or a flushing response writer).
//
// Read deadlines follow net.Conn semantics (a pending Read returns a timeout
// error and the stream stays usable) because http.Server relies on them to
// abort background reads between keep-alive requests. A single goroutine
// reads ahead into a one-chunk buffer so a Read can be abandoned without
// losing data.
type streamConn struct {
	r       io.ReadCloser
	w       io.Writer
	closeFn func() // closes our half and aborts the stream
	// closeWrite ends our half only (nil when the stream cannot half-close).
	closeWrite func() error
	local      net.Addr
	remote     net.Addr

	chunks chan []byte
	rerr   error // set before chunks is closed
	buf    []byte

	mu       sync.Mutex
	rdl      time.Time
	rdlTimer *time.Timer
	rdlCh    chan struct{} // closed when the read deadline passes

	wmu    sync.Mutex
	wdl    time.Time
	closed chan struct{}
	once   sync.Once
}

const chunkSize = 32 << 10

func newStreamConn(r io.ReadCloser, w io.Writer, closeFn func(), local, remote net.Addr) *streamConn {
	c := &streamConn{r: r, w: w, closeFn: closeFn, local: local, remote: remote,
		chunks: make(chan []byte, 1), closed: make(chan struct{}), rdlCh: make(chan struct{})}
	go c.readLoop()
	return c
}

func (c *streamConn) readLoop() {
	defer close(c.chunks)
	for {
		b := make([]byte, chunkSize)
		n, err := c.r.Read(b)
		if n > 0 {
			select {
			case c.chunks <- b[:n]:
			case <-c.closed:
				return
			}
		}
		if err != nil {
			c.rerr = err
			return
		}
	}
}

// timeoutError is a deadline error (net.Error with Timeout() true).
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
func (timeoutError) Unwrap() error   { return os.ErrDeadlineExceeded }

func (c *streamConn) Read(p []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	c.mu.Lock()
	dl := c.rdlCh
	expired := !c.rdl.IsZero() && !time.Now().Before(c.rdl)
	c.mu.Unlock()
	if expired {
		return 0, timeoutError{}
	}
	select {
	case b, ok := <-c.chunks:
		if !ok {
			if c.rerr == nil || errors.Is(c.rerr, io.EOF) {
				return 0, io.EOF
			}
			return 0, c.rerr
		}
		n := copy(p, b)
		c.buf = b[n:]
		return n, nil
	case <-dl:
		return 0, timeoutError{}
	case <-c.closed:
		return 0, net.ErrClosed
	}
}

func (c *streamConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if !c.wdl.IsZero() && !time.Now().Before(c.wdl) {
		return 0, timeoutError{}
	}
	var stop *time.Timer
	if !c.wdl.IsZero() {
		// A write blocked past its deadline cannot be interrupted alone;
		// the stream is torn down instead.
		stop = time.AfterFunc(time.Until(c.wdl), func() { _ = c.Close() })
	}
	n, err := c.w.Write(p)
	if stop != nil {
		stop.Stop()
	}
	if err != nil {
		select {
		case <-c.closed:
			return n, net.ErrClosed
		default:
		}
	}
	return n, err
}

func (c *streamConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.closeFn()
		_ = c.r.Close()
		c.mu.Lock()
		if c.rdlTimer != nil {
			c.rdlTimer.Stop()
		}
		c.mu.Unlock()
	})
	return nil
}

// CloseWrite ends our half of the stream; the peer reads EOF while it can
// still send (only streams opened with OpenStream support it).
func (c *streamConn) CloseWrite() error {
	if c.closeWrite == nil {
		return c.Close()
	}
	return c.closeWrite()
}

func (c *streamConn) LocalAddr() net.Addr  { return c.local }
func (c *streamConn) RemoteAddr() net.Addr { return c.remote }

func (c *streamConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

func (c *streamConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rdlTimer != nil {
		c.rdlTimer.Stop()
		c.rdlTimer = nil
	}
	select {
	case <-c.rdlCh: // the old deadline fired: arm a fresh channel
		c.rdlCh = make(chan struct{})
	default:
	}
	c.rdl = t
	if t.IsZero() {
		return nil
	}
	ch := c.rdlCh
	d := time.Until(t)
	if d <= 0 {
		close(ch)
		return nil
	}
	c.rdlTimer = time.AfterFunc(d, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rdlCh == ch {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
	})
	return nil
}

func (c *streamConn) SetWriteDeadline(t time.Time) error {
	c.wmu.Lock()
	c.wdl = t
	c.wmu.Unlock()
	return nil
}

// Addr is a tunnel endpoint address.
type Addr struct {
	Net  string // "tunnel"
	Host string // agent id, or "manager"
	Addr string // target or source address on the far side
}

func (a Addr) Network() string { return a.Net }
func (a Addr) String() string  { return a.Addr }
