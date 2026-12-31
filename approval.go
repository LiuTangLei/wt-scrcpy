package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// The desktop launcher approves a single browser-generated random key.
// Only its SHA-256 digest crosses the loopback HTTP connection. The key
// itself goes through pinned WebTransport, just as in manual mode.
type approval struct {
	out      io.Writer
	mu       sync.Mutex
	prompt   atomic.Pointer[chan bool]
	approved atomic.Pointer[[32]byte]
	eof      chan struct{}
}

func (c console) approvals() *approval {
	a := &approval{out: c.out, eof: make(chan struct{})}
	go func() {
		defer close(a.eof)
		for c.input.Scan() {
			// Discard keystrokes between prompts. A cancelled request must
			// never leave an answer queued for a different tab.
			if reply := a.prompt.Load(); reply != nil {
				select {
				case *reply <- c.input.Text() == "":
				default:
				}
			}
		}
	}()
	return a
}

const approvalTimeout = 60 * time.Second

func (g *gateway) approve(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 || r.URL.RequestURI() != "/approve" || !g.validOriginHeader(r) || r.ContentLength != 32 {
		http.Error(w, "Local browser required", http.StatusForbidden)
		return
	}
	var digest [32]byte
	if _, err := io.ReadFull(r.Body, digest[:]); err != nil {
		http.Error(w, "Missing request", http.StatusBadRequest)
		return
	}
	a := g.desktop
	if g.operator.Load() != nil || !a.mu.TryLock() {
		http.Error(w, "Another browser is active", http.StatusConflict)
		return
	}
	defer a.mu.Unlock()

	// The number identifies the requesting tab to the person at the
	// console. It cannot authorize a browser or be exchanged for a key.
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		http.Error(w, "Confirmation unavailable", http.StatusInternalServerError)
		return
	}
	code := fmt.Sprintf("%06d", number)
	ctrl := http.NewResponseController(w)
	if err := ctrl.SetWriteDeadline(time.Now().Add(approvalTimeout + time.Second)); err != nil {
		http.Error(w, "Confirmation unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("X-WT-Confirm", code)
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprintf(a.out, "\n[ %s %s ]  Allow this browser to control Android?\n", code[:3], code[3:])
	fmt.Fprintln(a.out, "Only if the numbers match, press Enter. Type N and Enter to deny.")
	fmt.Fprintln(a.out, "核对浏览器里的数字。相同且允许本机控制时按回车，拒绝请输入 N 并回车。")
	// Ignore Enter until the terminal has displayed the question. Make
	// the prompt ready before flushing the number to the browser.
	reply := make(chan bool, 1)
	a.prompt.Store(&reply)
	defer a.prompt.Store(nil)
	if err := ctrl.Flush(); err != nil {
		return
	}
	select {
	case ok := <-reply:
		if ok && r.Context().Err() == nil {
			a.approved.Store(&digest)
			fmt.Fprintln(a.out, "Approved / 已授权")
			io.WriteString(w, "approved")
			return
		}
	case <-r.Context().Done():
	case <-a.eof:
	case <-time.After(approvalTimeout):
	}
	fmt.Fprintln(a.out, "Not approved / 未授权")
	io.WriteString(w, "denied")
}
