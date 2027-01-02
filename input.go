package main

import (
	"encoding/binary"
	"io"
	"math"
	"time"
)

var be = binary.BigEndian

type input struct {
	Type       string
	ID, Seq    uint32
	Order      uint32
	Hidden     bool
	Pacing     *pacingSample
	StillUS    int64
	UntilUS    int64
	AtMS       uint32
	Trail      []touchSample
	leadMS     uint32
	pressedUS  int64
	X, Y, W, H int
	DX, DY     float64
	Key, Text  string
	Quality    string
}

// Newest first, with contiguous sequence numbers immediately before
// the enclosing point. Age is relative to that point in browser time.
type touchSample struct {
	Age  uint8
	X, Y uint16
}

// All touch datagrams have the same position, sequence and expiry
// layout. Only a press or lift repeats an ordered stream action.
const (
	maxTrail = 6
	moveSize = 29 + maxTrail*5
	edgeSize = moveSize + 5
)

func readPoint(data []byte) (input, bool) {
	kind, order := "move", uint32(0)
	switch len(data) {
	case moveSize:
	case edgeSize:
		switch data[moveSize] {
		case 0:
			kind = "down"
		case 1:
			kind = "up"
		default:
			return input{}, false
		}
		order = be.Uint32(data[moveSize+1:])
	default:
		return input{}, false
	}
	if data[28] > maxTrail {
		return input{}, false
	}
	trail := make([]touchSample, data[28])
	for i := range trail {
		p := data[29+5*i:]
		trail[i] = touchSample{Age: p[0], X: be.Uint16(p[1:]), Y: be.Uint16(p[3:])}
	}
	return input{
		Type: kind, Order: order,
		ID: be.Uint32(data), Seq: be.Uint32(data[4:]),
		X: int(be.Uint16(data[8:])), Y: int(be.Uint16(data[10:])),
		W: int(be.Uint16(data[12:])), H: int(be.Uint16(data[14:])),
		UntilUS: int64(be.Uint64(data[16:])), AtMS: be.Uint32(data[24:]), Trail: trail,
	}, true
}

// An early press or lift may stand in for the next reliable action only.
// A copy arriving before a missing command cannot skip over that command.
type actionOrder uint32

func (n *actionOrder) accept(e input) bool {
	if e.Type == "move" || e.Type == "ping" {
		return true
	}
	if e.Order != uint32(*n)+1 {
		return false
	}
	*n = actionOrder(e.Order)
	return true
}

const maxContacts = 10

type controller struct {
	stats        *sessionStats
	out          io.Writer
	fingers      map[uint32]input
	lastPress    uint32
	early        [maxContacts]input
	refreshAfter time.Time
	lastSync     time.Time
	nextActivity time.Duration
}

// Drive scrcpy's user activity signal only from authenticated foreground
// probes. No timer survives a frozen tab, a lost connection or a disconnect.
func (c *controller) keepActive(now time.Duration, hidden, resume bool) error {
	if hidden {
		c.nextActivity = 0
		if c.stats != nil && c.stats.hiddenSince == 0 {
			c.stats.hiddenSince = now
		}
		return nil
	}
	if now < c.nextActivity {
		return nil
	}
	signal := byte(0x72)
	// A suppressed background picture must be replaced before input
	// resumes. A sleeping display cannot supply it until it wakes up.
	if resume {
		signal = 0x73
	}
	if _, err := c.out.Write([]byte{signal}); err != nil {
		return err
	}
	c.nextActivity = now + 4*time.Second
	if c.stats != nil {
		c.stats.hiddenSince = 0
		c.stats.activitySignals++
	}
	return nil
}

var keycodes = map[string]uint32{
	"Home": 3, "Back": 4, "Recent": 187, "Power": 26, "VolumeUp": 24, "VolumeDown": 25,
	"Enter": 66, "Backspace": 67, "Delete": 112, "Space": 62,
	"ArrowUp": 19, "ArrowDown": 20, "ArrowLeft": 21, "ArrowRight": 22, "PageUp": 92, "PageDown": 93,
}

// Discrete operations expire in the capture host's monotonic time. A late
// lift cancels the gesture so it cannot commit a tap on the old target.
func (e *input) current(nowUS int64) bool {
	if e.Type == "down" {
		e.pressedUS = nowUS
	}
	// A newer point cannot extend an older sample's lifetime.
	for i, p := range e.Trail {
		if i >= maxTrail || p.Age > 48 || (i > 0 && p.Age < e.Trail[i-1].Age) || e.UntilUS <= nowUS+int64(p.Age)*1000 {
			e.Trail = e.Trail[:i]
			break
		}
	}
	switch e.Type {
	case "release", "sync", "refresh":
		return true
	case "up":
		if e.UntilUS <= nowUS {
			e.W = 0
		}
		return true
	}
	return e.UntilUS > nowUS
}

func (e input) validPaste() bool {
	return len(e.Text) > 0 && len(e.Text) <= 8192
}

func (e input) validPoint() bool {
	return e.W > 0 && e.W <= 8192 && e.H > 0 && e.H <= 8192 && e.X >= 0 && e.X < e.W && e.Y >= 0 && e.Y < e.H
}

func (e input) position(p []byte) {
	be.PutUint32(p, uint32(e.X))
	be.PutUint32(p[4:], uint32(e.Y))
	be.PutUint16(p[8:], uint16(e.W))
	be.PutUint16(p[10:], uint16(e.H))
}

func (c *controller) touch(e input, action byte) error {
	var b [32]byte
	b[0], b[1] = 2, action
	be.PutUint64(b[2:], uint64(e.ID))
	e.position(b[10:])
	if action == 0 || action == 2 {
		be.PutUint16(b[22:], 65535)
	}
	// The patched server uses the otherwise unused touchscreen
	// actionButton field for the original monotonic sample time.
	be.PutUint32(b[24:], e.AtMS)
	if action == 0 {
		be.PutUint32(b[28:], e.leadMS)
	}
	_, err := c.out.Write(b[:])
	if err == nil && c.stats != nil {
		if action == 0 && len(c.fingers) == 1 {
			c.stats.prevMoved, c.stats.moved = false, false
		} else if action == 2 {
			c.stats.moved = true
		}
	}
	return err
}

// Fill only a gap after an accepted press, with real points from this
// finger. Late originals will fail the same sequence check as duplicates.
func (c *controller) fillGap(old, e input) (input, error) {
	for i := len(e.Trail); i > 0; i-- {
		if e.Seq <= uint32(i) || e.Seq-uint32(i) <= old.Seq {
			continue
		}
		sample := e.Trail[i-1]
		p := old
		p.Seq, p.AtMS = e.Seq-uint32(i), e.AtMS-uint32(sample.Age)
		p.X, p.Y = int(sample.X), int(sample.Y)
		if !p.validPoint() || int32(p.AtMS-old.AtMS) < 0 {
			continue
		}
		if err := c.touch(p, 2); err != nil {
			return old, err
		}
		old = p
	}
	return old, nil
}

// ACTION_CANCEL ends the entire Android gesture. The capture server
// supplies all active pointers and their last mapped positions.
func (c *controller) cancelAll() error {
	clear(c.early[:])
	for _, e := range c.fingers {
		clear(c.fingers)
		return c.touch(e, 3)
	}
	return nil
}

func scroll(v float64) uint16 {
	// scrcpy encodes [-16, 16] as a signed 16-bit fixed-point value.
	return uint16(int16(max(-32768, min(32767, math.Round(v*2048)))))
}

// Coalesce duplicate requests for the same picture. If the encoder
// already answered but that new group was itself discarded, the host
// must be able to request its replacement immediately.
func (c *controller) requestSync(brokenKey time.Time) error {
	if !brokenKey.After(c.lastSync) && time.Since(c.lastSync) < 250*time.Millisecond {
		return nil
	}
	c.lastSync = time.Now()
	_, err := c.out.Write([]byte{0x71})
	return err
}

func (c *controller) handle(e input) error {
	var packet []byte
	switch e.Type {
	case "down":
		if !e.validPoint() || e.ID == 0 || len(c.fingers) >= maxContacts {
			return nil
		}
		if _, held := c.fingers[e.ID]; held {
			return nil
		}
		c.lastPress = max(c.lastPress, e.ID)
		// When a datagram beats the press, that much finger time has
		// already elapsed. Tell Android before injecting the first down.
		var early input
		slot := &c.early[e.ID%maxContacts]
		if slot.ID == e.ID {
			if slot.UntilUS >= e.UntilUS && slot.W == e.W && slot.H == e.H && slot.Seq > e.Seq && slot.current(e.pressedUS) {
				early = *slot
				e.leadMS = uint32(max(0, min(120, int32(early.AtMS-e.AtMS))))
			}
			*slot = input{}
		}
		c.fingers[e.ID] = e
		if err := c.touch(e, 0); err != nil {
			return err
		}
		if early.ID != 0 {
			return c.handle(early)
		}
		return nil
	case "move", "settle":
		// A reliable final position shares the movement sequence. Neither
		// path can recreate a released finger or roll a drag back.
		old, held := c.fingers[e.ID]
		if !held {
			// Datagrams can beat the ordered press. Contact IDs increase
			// across gestures. Keep only the newest point per upcoming
			// contact, never a late point from a lifted finger.
			if e.Type == "move" && e.ID > c.lastPress && e.Seq != 0 && e.validPoint() {
				slot := &c.early[e.ID%maxContacts]
				if slot.ID != e.ID || e.Seq > slot.Seq {
					*slot = e
				}
			}
			return nil
		}
		if e.Seq <= old.Seq || e.W != old.W || e.H != old.H || !e.validPoint() {
			return nil
		}
		if _, err := c.fillGap(old, e); err != nil {
			return err
		}
		e.Trail = nil
		c.fingers[e.ID] = e
		return c.touch(e, 2)
	case "up":
		old, held := c.fingers[e.ID]
		if !held {
			return nil
		}
		if e.W != old.W || e.H != old.H || !e.validPoint() {
			return c.cancelAll()
		}
		old, err := c.fillGap(old, e)
		if err != nil {
			return err
		}
		delete(c.fingers, e.ID)
		if e.Seq > old.Seq && (e.X != old.X || e.Y != old.Y) {
			// The final move may have crossed the reliable release in flight.
			if err := c.touch(e, 2); err != nil {
				return err
			}
		}
		return c.touch(e, 1)
	case "release":
		return c.cancelAll()
	case "scroll":
		if !e.validPoint() {
			return nil
		}
		packet = make([]byte, 21)
		packet[0] = 3
		e.position(packet[1:])
		be.PutUint16(packet[13:], scroll(e.DX))
		be.PutUint16(packet[15:], scroll(e.DY))
	case "key":
		code, ok := keycodes[e.Key]
		if !ok {
			return nil
		}
		packet = make([]byte, 28)
		packet[15] = 1
		be.PutUint32(packet[2:], code)
		be.PutUint32(packet[16:], code)
	case "text":
		if len(e.Text) == 0 || len(e.Text) > 300 {
			return nil
		}
		packet = make([]byte, 5+len(e.Text))
		packet[0] = 1
		be.PutUint32(packet[1:], uint32(len(e.Text)))
		copy(packet[5:], e.Text)
	case "paste":
		// Explicit user action only. Zero sequence disables the ack.
		if !e.validPaste() {
			return nil
		}
		packet = make([]byte, 14+len(e.Text))
		packet[0], packet[9] = 9, 1
		be.PutUint32(packet[10:], uint32(len(e.Text)))
		copy(packet[14:], e.Text)
	case "rotate":
		if err := c.cancelAll(); err != nil {
			return err
		}
		packet = []byte{11}
	case "notifications":
		packet = []byte{5}
	case "sync":
		return c.requestSync(time.Time{})
	case "refresh":
		now := time.Now()
		if now.Before(c.refreshAfter) {
			return nil
		}
		c.lastSync, c.refreshAfter = now, now.Add(time.Second)
		packet = []byte{17}
	default:
		return nil
	}
	_, err := c.out.Write(packet)
	return err
}
