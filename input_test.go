package main

import (
	"bytes"
	"testing"
	"time"
)

func TestTouchCopiesKeepStreamOrder(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: make(map[uint32]input)}
	var order actionOrder
	point := make([]byte, edgeSize)
	copy(point, []byte{
		0, 0, 0, 7, 0, 0, 0, 0, 0, 10, 0, 11, 0, 40, 0, 80,
		0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 7,
	})
	point[edgeSize-1] = 1
	down, ok := readPoint(point)
	if !ok || down.Type != "down" || down.ID != 7 || down.Order != 1 || down.UntilUS != 65536 || down.AtMS != 7 {
		t.Fatalf("bad down %+v", down)
	}
	point[moveSize], point[edgeSize-1] = 1, 3
	up, ok := readPoint(point)
	if !ok || up.Type != "up" {
		t.Fatal("missing lift")
	}
	point[moveSize] = 2
	for _, p := range [][]byte{point, point[:edgeSize-1], point[:moveSize-1], append(point, 0)} {
		if _, ok := readPoint(p); ok {
			t.Fatalf("accepted %x", p)
		}
	}
	// A later lift cannot cross the missing cancellation. When the
	// original stream catches up it must not open the gesture again.
	actions := []input{down, up, down, {Type: "release", Order: 2}, up, up}
	for i, e := range actions {
		accept := order.accept(e)
		if accept != (i == 0 || i == 3 || i == 4) {
			t.Fatalf("action %d accepted %t", i, accept)
		}
		if accept {
			if err := c.handle(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if wire.Len() != 64 || wire.Bytes()[1] != 0 || wire.Bytes()[33] != 3 || len(c.fingers) != 0 {
		t.Fatalf("expected a single press and cancellation: %x", wire.Bytes())
	}
	// A key or text has no backup, so a later copy must wait for it.
	down.Order = 5
	if order.accept(down) || !order.accept(input{Type: "text", Order: 4}) || !order.accept(down) || order.accept(down) {
		t.Fatal("skipped a text command or repeated a press")
	}
}

func TestSwipeTimingAndGapRecovery(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: make(map[uint32]input)}
	inject := func(e input) {
		t.Helper()
		if !e.current(100000) {
			t.Fatalf("expired %v", e)
		}
		if err := c.handle(e); err != nil {
			t.Fatal(err)
		}
	}
	inject(input{Type: "down", ID: 1, X: 10, W: 90, H: 120, AtMS: 100, UntilUS: 110000})
	point := make([]byte, moveSize)
	point[3], point[7], point[9], point[13], point[15] = 1, 4, 50, 90, 120
	be.PutUint64(point[16:], 150000)
	be.PutUint32(point[24:], 140)
	point[28] = maxTrail + 1
	if _, ok := readPoint(point); ok {
		t.Fatal("oversized trail")
	}
	point[28] = 3
	copy(point[29:], []byte{10, 0, 40, 0, 0, 20, 0, 30, 0, 0, 30, 0, 20, 0, 0})
	move, ok := readPoint(point)
	if !ok {
		t.Fatal("lost move")
	}
	inject(move)
	// The lift wins the race against the last two movement packets.
	inject(input{Type: "up", ID: 1, Seq: 7, X: 70, W: 90, H: 120, AtMS: 170, UntilUS: 180000,
		Trail: []touchSample{{Age: 10, X: 70}, {Age: 20, X: 60}, {Age: 30, X: 50}}})
	inject(move)
	for i, act := range []byte{0, 2, 2, 2, 2, 2, 2, 1} {
		p := wire.Next(32)
		if len(p) != 32 || p[1] != act || be.Uint32(p[10:]) != uint32(min(70, 10+10*i)) || be.Uint32(p[24:]) != uint32(100+10*i) {
			t.Fatalf("event %d: %x", i, p)
		}
	}
	if wire.Len() != 0 || len(c.fingers) != 0 {
		t.Fatal("late movement survived the lift")
	}
}

func TestSwipeHistoryExpiresIndependently(t *testing.T) {
	for _, tc := range []struct {
		until int64
		ages  []uint8
		want  int
	}{
		{120000, []uint8{9, 20, 30}, 1},
		{200000, []uint8{0, 48, 49}, 2},
		{200000, []uint8{12, 11}, 1},
	} {
		e := input{Type: "up", UntilUS: tc.until}
		for _, age := range tc.ages {
			e.Trail = append(e.Trail, touchSample{Age: age})
		}
		if !e.current(100000) || len(e.Trail) != tc.want {
			t.Fatalf("ages %v: kept %v", tc.ages, e.Trail)
		}
	}
}

func TestDelayedPressPreservesElapsedMovement(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: make(map[uint32]input)}
	// The millisecond stamp wraps during the swipe. Its second point
	// reaches the device first. The oldest sample expires before down.
	move := input{Type: "move", ID: 8, Seq: 2, W: 300, H: 400, X: 60, AtMS: 12, UntilUS: 115000,
		Trail: []touchSample{{Age: 18, X: 35}}}
	down := input{Type: "down", ID: 8, W: 300, H: 400, X: 10, AtMS: ^uint32(23), UntilUS: 110000}
	if !move.current(80000) || c.handle(move) != nil || !down.current(100000) || c.handle(down) != nil {
		t.Fatal("failed early move")
	}
	if p := wire.Next(32); len(p) != 32 || p[1] != 0 || be.Uint32(p[28:]) != 36 {
		t.Fatalf("missing time before press: %x", p)
	}
	if p := wire.Next(32); len(p) != 32 || p[1] != 2 || be.Uint32(p[10:]) != 60 || wire.Len() != 0 {
		t.Fatalf("expired trail: %x", p)
	}
}

func TestGestureOrderingAndRelease(t *testing.T) {
	var b bytes.Buffer
	c := controller{out: &b, fingers: map[uint32]input{}}
	event := func(typ string, id, seq uint32, x int) {
		t.Helper()
		if err := c.handle(input{Type: typ, ID: id, Seq: seq, W: 720, H: 1600, X: x, Y: 101, UntilUS: 1000000}); err != nil {
			t.Fatal(err)
		}
	}
	event("move", 1, 1, 10) // overtook down
	event("down", 1, 0, 50)
	event("down", 2, 0, 332)
	event("settle", 1, 1, 10) // already applied with the press
	event("move", 1, 1, 10)
	event("move", 1, 4, 90)
	event("settle", 1, 4, 90)
	event("settle", 1, 3, 80)
	event("move", 1, 3, 80)
	event("up", 1, 5, 110) // last movement datagram still in flight
	event("move", 1, 5, 110)
	event("settle", 1, 5, 110)
	late := input{Type: "up", ID: 2, Seq: 1, W: 720, H: 1600, X: 690, Y: 100, UntilUS: 4}
	if !late.current(5) {
		t.Fatal("a late lift must still cancel the gesture")
	}
	if err := c.handle(late); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		action byte
		id     uint64
		x      uint32
	}{{0, 1, 50}, {2, 1, 10}, {0, 2, 332}, {2, 1, 90}, {2, 1, 110}, {1, 1, 110}, {3, 2, 332}}
	if b.Len() != len(want)*32 || len(c.fingers) != 0 {
		t.Fatalf("%d bytes, held %v", b.Len(), c.fingers)
	}
	for i, w := range want {
		p := b.Next(32)
		if p[0] != 2 || p[1] != w.action || be.Uint64(p[2:]) != w.id || be.Uint32(p[10:]) != w.x || be.Uint32(p[14:]) != 101 || be.Uint16(p[18:]) != 720 || be.Uint16(p[20:]) != 1600 || (be.Uint16(p[22:]) == 0) != (w.action == 1 || w.action == 3) {
			t.Fatalf("unexpected touch packet %d: %x", i, p)
		}
	}
}

func TestMovesOvertakingPress(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: make(map[uint32]input)}
	emit := func(kind string, id, seq uint32, x, width int, expiry int64) {
		t.Helper()
		if err := c.handle(input{Type: kind, ID: id, Seq: seq, W: width, H: 100, X: x, UntilUS: expiry}); err != nil {
			t.Fatal(err)
		}
	}
	emit("move", 42, 1, 25, 100, 120)
	emit("move", 41, 2, 20, 100, 120)
	emit("move", 41, 1, 10, 100, 110)
	if wire.Len() != 0 || len(c.fingers) != 0 {
		t.Fatal("motion alone pressed a finger")
	}
	emit("down", 41, 0, 1, 100, 100)
	emit("down", 42, 0, 2, 100, 100)
	emit("up", 41, 3, 20, 100, 130)
	emit("move", 41, 4, 30, 100, 140)
	emit("move", 43, 1, 35, 100, 140)
	emit("release", 0, 0, 0, 0, 0)
	emit("down", 43, 0, 3, 100, 130)
	emit("move", 44, 1, 40, 100, 145)
	emit("down", 44, 0, 4, 100, 150) // movement could have expired
	emit("move", 45, 1, 50, 200, 170)
	emit("down", 45, 0, 5, 100, 160) // different surface
	for i, want := range [][2]byte{{0, 1}, {2, 20}, {0, 2}, {2, 25}, {1, 20}, {3, 25}, {0, 3}, {0, 4}, {0, 5}} {
		b := wire.Next(32)
		if len(b) != 32 || b[1] != want[0] || be.Uint32(b[10:]) != uint32(want[1]) {
			t.Fatalf("input %d: expected action %d at x=%d, got %x", i, want[0], want[1], b)
		}
	}
	if wire.Len() != 0 {
		t.Fatalf("extra input %x", wire.Bytes())
	}
}

func TestInterruptedContactsCannotCompleteATap(t *testing.T) {
	for _, stop := range []input{
		{Type: "release"},
		{Type: "up", ID: 1, W: 800, H: 360, X: 20, Y: 10}, // geometry changed
	} {
		var wire bytes.Buffer
		c := controller{out: &wire, fingers: make(map[uint32]input)}
		for _, e := range []input{
			{Type: "down", ID: 1, W: 360, H: 800},
			{Type: "down", ID: 2, W: 360, H: 800}, stop,
			{Type: "move", ID: 2, Seq: 1, W: 360, H: 800, X: 5},
			{Type: "up", ID: 2, Seq: 2, W: 360, H: 800},
			{Type: "release"},
			{Type: "down", ID: 3, W: 360, H: 800},
			{Type: "up", ID: 3, Seq: 1, W: 360, H: 800},
		} {
			if err := c.handle(e); err != nil {
				t.Fatal(err)
			}
		}
		for _, action := range []byte{0, 0, 3, 0, 1} {
			if p := wire.Next(32); len(p) != 32 || p[0] != 2 || p[1] != action {
				t.Fatalf("%s: expected action %d, got %x", stop.Type, action, p)
			}
		}
		if wire.Len() != 0 || len(c.fingers) != 0 {
			t.Fatalf("%s: contact survived cancel", stop.Type)
		}
	}
}

func TestOnlySupportedControlMessages(t *testing.T) {
	var b bytes.Buffer
	c := controller{out: &b, fingers: map[uint32]input{}}
	for _, e := range []input{{Type: "shell"}, {Type: "key", Key: "Unknown"}, {Type: "down", ID: 1, W: 10, H: 8, X: 10}, {Type: "paste", Text: string(make([]byte, 8193))}} {
		if err := c.handle(e); err != nil {
			t.Fatal(err)
		}
	}
	if b.Len() != 0 {
		t.Fatal("invalid command reached Android")
	}
	if err := c.handle(input{Type: "key", Key: "Home"}); err != nil {
		t.Fatal(err)
	}
	if p := b.Next(28); len(p) != 28 || p[0] != 0 || p[1] != 0 || p[15] != 1 || be.Uint32(p[2:]) != 3 || be.Uint32(p[16:]) != 3 {
		t.Fatalf("home %x", p)
	}
	if err := c.handle(input{Type: "paste", Text: "你好"}); err != nil {
		t.Fatal(err)
	}
	if p := b.Bytes(); len(p) != 20 || p[0] != 9 || p[9] != 1 || be.Uint32(p[10:]) != 6 || string(p[14:]) != "你好" {
		t.Fatalf("paste %x", p)
	}
}

func TestSyncFrameIsCoalescedAndDoesNotInterruptGesture(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: map[uint32]input{7: {Type: "down"}}}
	for _, kind := range []string{"sync", "sync", "refresh", "sync", "refresh"} {
		if err := c.handle(input{Type: kind}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(wire.Bytes(), []byte{0x71, 17}) || len(c.fingers) != 1 {
		t.Fatalf("control %x, fingers %v", wire.Bytes(), c.fingers)
	}
}

func TestRepairAfterDiscardedSync(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire}
	if err := c.handle(input{Type: "sync"}); err != nil {
		t.Fatal(err)
	}
	key := c.lastSync.Add(-time.Millisecond)
	c.lastSync = key.Add(-time.Millisecond)
	for range 2 {
		if err := c.requestSync(key); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(wire.Bytes(), []byte{0x71, 0x71}) {
		t.Fatalf("wanted one replacement for the broken key, got %x", wire.Bytes())
	}
}

func TestForegroundActivity(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, stats: &sessionStats{}}
	probe := func(ms int, hidden, resume bool) {
		t.Helper()
		if err := c.keepActive(time.Duration(ms)*time.Millisecond, hidden, resume); err != nil {
			t.Fatal(err)
		}
	}
	probe(10, true, false)
	probe(100, true, false)
	if wire.Len() != 0 || c.stats.hiddenSince != 10*time.Millisecond {
		t.Fatal("hidden startup refreshed the screen or lost the transition")
	}
	probe(200, false, false)
	probe(4199, false, false)
	if !bytes.Equal(wire.Bytes(), []byte{0x72}) {
		t.Fatalf("unexpected initial signals %x", wire.Bytes())
	}
	probe(4200, false, false)
	probe(4250, true, false)
	probe(4300, false, false)
	probe(4400, true, false)
	probe(38000, true, false)
	if c.stats.hiddenSince != 4400*time.Millisecond || !bytes.Equal(wire.Bytes(), []byte{0x72, 0x72, 0x72}) {
		t.Fatalf("background or resume signals %x, hidden since %s", wire.Bytes(), c.stats.hiddenSince)
	}
	probe(39000, false, true)
	if c.stats.hiddenSince != 0 || c.stats.activitySignals != 4 || !bytes.Equal(wire.Bytes(), []byte{0x72, 0x72, 0x72, 0x73}) {
		t.Fatal("foreground status not restored")
	}
}
