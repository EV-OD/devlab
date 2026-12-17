package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	scrollback   = 256 << 10 // bytes of output kept so a reload can redraw the screen
	idleLifetime = 2 * time.Hour
	exitedGrace  = 30 * time.Second
)

// shell is a terminal session on some machine.
type shell interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

// Console is a running shell that outlives any one browser connection.
// Output is kept in a ring buffer; a browser that reconnects gets it replayed.
type Console struct {
	ID      string    `json:"id"`
	Target  string    `json:"target"`
	Created time.Time `json:"created"`

	sh      shell
	mu      sync.Mutex
	buf     []byte
	subs    map[chan []byte]struct{}
	exited  bool
	lastSub time.Time
	done    chan struct{}
}

func newConsole(target string, sh shell) *Console {
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	c := &Console{
		ID: hex.EncodeToString(id), Target: target, Created: time.Now(), sh: sh,
		subs: map[chan []byte]struct{}{}, lastSub: time.Now(), done: make(chan struct{}),
	}
	go c.pump()
	return c
}

// pump copies shell output into the ring buffer and to every attached browser.
func (c *Console) pump() {
	p := make([]byte, 8192)
	for {
		n, err := c.sh.Read(p)
		if n > 0 {
			chunk := append([]byte(nil), p[:n]...)
			c.mu.Lock()
			c.buf = appendTrim(c.buf, chunk, scrollback)
			for ch := range c.subs {
				select {
				case ch <- chunk:
				default: // a browser too slow to keep up is dropped and will resync on reconnect
					delete(c.subs, ch)
					close(ch)
				}
			}
			c.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	c.mu.Lock()
	c.exited = true
	for ch := range c.subs {
		close(ch)
	}
	c.subs = map[chan []byte]struct{}{}
	c.mu.Unlock()
	close(c.done)
}

// Subscribe returns what has been printed so far and a channel with the rest.
// The channel is closed when the shell ends or the subscriber falls behind.
func (c *Console) Subscribe() (replay []byte, out <-chan []byte, unsubscribe func()) {
	ch := make(chan []byte, 512)
	c.mu.Lock()
	defer c.mu.Unlock()
	replay = append([]byte(nil), c.buf...)
	if c.exited {
		close(ch)
		return replay, ch, func() {}
	}
	c.subs[ch] = struct{}{}
	return replay, ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[ch]; ok {
			delete(c.subs, ch)
			close(ch)
		}
		c.lastSub = time.Now()
	}
}

func (c *Console) Write(p []byte) (int, error) { return c.sh.Write(p) }
func (c *Console) Resize(cols, rows int)       { _ = c.sh.Resize(cols, rows) }
func (c *Console) Close()                      { _ = c.sh.Close() }

func (c *Console) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *Console) idle(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subs) == 0 && now.Sub(c.lastSub) > idleLifetime
}

func appendTrim(buf, add []byte, max int) []byte {
	buf = append(buf, add...)
	if len(buf) > max {
		buf = append([]byte(nil), buf[len(buf)-max:]...)
	}
	return buf
}

// Registry holds the open consoles.
type Registry struct {
	mu   sync.Mutex
	max  int
	list map[string]*Console
}

func newRegistry(max int) *Registry {
	r := &Registry{max: max, list: map[string]*Console{}}
	go r.janitor()
	return r
}

var errTooMany = errors.New("too many consoles open, close one first")

func (r *Registry) Add(c *Console) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.list) >= r.max {
		return errTooMany
	}
	r.list[c.ID] = c
	go func() { // forget a console shortly after its shell exits
		<-c.done
		time.Sleep(exitedGrace)
		r.Remove(c.ID)
	}()
	return nil
}

func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.list)
}

func (r *Registry) Get(id string) *Console {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.list[id]
}

func (r *Registry) Remove(id string) {
	r.mu.Lock()
	c := r.list[id]
	delete(r.list, id)
	r.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

func (r *Registry) All() []*Console {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Console, 0, len(r.list))
	for _, c := range r.list {
		out = append(out, c)
	}
	return out
}

func (r *Registry) janitor() {
	for range time.Tick(time.Minute) {
		now := time.Now()
		for _, c := range r.All() {
			if c.idle(now) {
				r.Remove(c.ID)
			}
		}
	}
}
