package storefuzz

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Proxy is a TCP proxy that breaks its connections on purpose: after a
// given number of bytes in one direction it closes every connection, or it
// stops passing bytes (a hung server). Point a store at Addr.
type Proxy struct {
	ln     net.Listener
	target string

	mu     sync.Mutex
	conns  map[net.Conn]bool
	budget [2]int64 // bytes left before a cut: [0] client to server, [1] back; -1 = no cut
	cuts   int

	stall atomic.Bool
}

// NewProxy listens on 127.0.0.1 and passes connections to target.
func NewProxy(target string) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &Proxy{ln: ln, target: target, conns: map[net.Conn]bool{}, budget: [2]int64{-1, -1}}
	go p.serve()
	return p, nil
}

// Addr is the address to connect to.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Arm cuts every connection after up more bytes to the server or down more
// bytes back, whichever comes first. -1 means no limit in that direction.
func (p *Proxy) Arm(up, down int64) {
	p.mu.Lock()
	p.budget = [2]int64{up, down}
	p.mu.Unlock()
}

// Calm stops the cuts and the stall.
func (p *Proxy) Calm() {
	p.Arm(-1, -1)
	p.stall.Store(false)
}

// Stall stops (true) or starts again (false) the flow of bytes.
func (p *Proxy) Stall(on bool) { p.stall.Store(on) }

// Cuts is the number of times the proxy broke its connections.
func (p *Proxy) Cuts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cuts
}

// CutNow closes every connection.
func (p *Proxy) CutNow() {
	p.mu.Lock()
	p.cutLocked()
	p.mu.Unlock()
}

// Close stops the proxy and closes its connections.
func (p *Proxy) Close() error {
	err := p.ln.Close()
	p.CutNow()
	return err
}

func (p *Proxy) cutLocked() {
	for c := range p.conns {
		c.Close()
	}
	clear(p.conns)
	p.budget = [2]int64{-1, -1}
	p.cuts++
}

func (p *Proxy) serve() {
	for {
		in, err := p.ln.Accept()
		if err != nil {
			return
		}
		out, err := net.DialTimeout("tcp", p.target, 10*time.Second)
		if err != nil {
			in.Close()
			continue
		}
		p.mu.Lock()
		p.conns[in], p.conns[out] = true, true
		p.mu.Unlock()
		go p.pump(0, in, out)
		go p.pump(1, out, in)
	}
}

func (p *Proxy) pump(dir int, src, dst net.Conn) {
	defer src.Close()
	defer dst.Close()
	buf := make([]byte, 16<<10)
	for {
		n, err := src.Read(buf)
		for n > 0 && p.stall.Load() {
			time.Sleep(10 * time.Millisecond)
			p.mu.Lock()
			alive := p.conns[src]
			p.mu.Unlock()
			if !alive {
				return
			}
		}
		if n > 0 {
			p.mu.Lock()
			if !p.conns[src] {
				p.mu.Unlock()
				return
			}
			pass, cut := n, false
			if b := p.budget[dir]; b >= 0 {
				if int64(n) > b {
					pass, cut = int(b), true
					p.budget = [2]int64{-1, -1}
				} else {
					p.budget[dir] -= int64(n)
				}
			}
			p.mu.Unlock()
			if pass > 0 {
				if _, werr := dst.Write(buf[:pass]); werr != nil {
					return
				}
			}
			if cut {
				p.CutNow()
				return
			}
		}
		if err != nil {
			return
		}
	}
}
