package main

import (
	"bytes"
	"testing"
)

func TestTouchCopiesKeepStreamOrder(t *testing.T) {
	var wire bytes.Buffer
	c := controller{out: &wire, fingers: make(map[uint32]input)}
	var order actionOrder
	point := []byte{
		0, 0, 0, 7, 0, 0, 0, 0, 0, 10, 0, 11, 0, 40, 0, 80,
		0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 1,
	}
	down, ok := readPoint(point)
	if !ok || down.Type != "down" || down.ID != 7 || down.Order != 1 || down.UntilUS != 65536 {
		t.Fatalf("bad down %+v", down)
	}
	point[24], point[28] = 1, 3
	up, ok := readPoint(point)
	if !ok || up.Type != "up" {
		t.Fatal("missing lift")
	}
	point[24] = 2
	for _, p := range [][]byte{point, point[:28], point[:23], append(point, 0)} {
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

func TestGestureOrderingAndRelease(t *testing.T) {
	var b bytes.Buffer
	c := controller{out: &b, fingers: map[uint32]input{}}
	event := func(typ string, id, seq uint32, x int) {
		t.Helper()
		if err := c.handle(input{Type: typ, ID: id, Seq: seq, W: 720, H: 1600, X: x, Y: 101}); err != nil {
			t.Fatal(err)
		}
	}
	event("move", 1, 1, 10) // overtook down
	event("down", 1, 0, 50)
	event("down", 2, 0, 332)
	event("settle", 1, 1, 10) // the first move arrived before its press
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
	}{{0, 1, 50}, {0, 2, 332}, {2, 1, 10}, {2, 1, 90}, {2, 1, 110}, {1, 1, 110}, {3, 2, 332}}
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
