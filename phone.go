package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func selectDevice(ctx context.Context, serial string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "adb", "devices").Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("adb not found on PATH, install Android SDK Platform Tools")
		}
		return "", fmt.Errorf("adb devices: %w", err)
	}
	return deviceFromList(string(b), serial)
}

func deviceFromList(list, serial string) (string, error) {
	var found string
	var unauthorized, offline bool
	for line := range strings.SplitSeq(list, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || (serial != "" && serial != f[0]) {
			continue
		}
		switch f[1] {
		case "unauthorized":
			unauthorized = true
			continue
		case "offline":
			offline = true
			continue
		case "device":
		default:
			continue
		}
		if found != "" {
			return "", errors.New("multiple Android devices, specify -serial from adb devices")
		}
		found = f[0]
	}
	if found == "" {
		if unauthorized {
			return "", errors.New("ADB unauthorized, unlock Android and allow USB debugging on the device")
		}
		if offline {
			return "", errors.New("ADB device offline, reconnect the device and check adb devices")
		}
		return "", errors.New("no matching authorized Android device; check adb devices")
	}
	return found, nil
}

type profile struct{ size, bitrate int }

var profiles = map[string]profile{
	"fast":     {1024, 2_000_000},
	"balanced": {1600, 4_000_000},
	"detail":   {2160, 12_000_000},
}

type phone struct {
	serial string
	jar    []byte
}

func (p phone) adb(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "adb", append([]string{"-s", p.serial}, args...)...)
}

type mirror struct {
	video, audio, control net.Conn
	name                  string
	encoder               videoEncoder
	alternatives          []string
	fps                   int
	cancel                context.CancelFunc
	exited                chan struct{}
}

func (m *mirror) close() {
	for _, c := range []net.Conn{m.control, m.video, m.audio} {
		if c != nil {
			c.Close()
		}
	}
	if m.exited != nil {
		select {
		case <-m.exited:
		case <-time.After(500 * time.Millisecond):
		}
	}
	m.cancel()
}

// A one-use ADB reverse mapping lets the Android process connect in scrcpy's
// video / optional audio / control order. There is no ADB endpoint on the web.
func (p phone) start(parent context.Context, q profile, h hello) (*mirror, error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	var r [4]byte
	rand.Read(r[:])
	id := fmt.Sprintf("%08x", binary.BigEndian.Uint32(r[:])&0x7fffffff)
	socket := "localabstract:scrcpy_" + id
	jar := "/data/local/tmp/wt-scrcpy-" + id + ".jar"
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	context.AfterFunc(ctx, func() { listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port
	if err = p.adb(ctx, "reverse", "--no-rebind", socket, "tcp:"+strconv.Itoa(port)).Run(); err != nil {
		return nil, fmt.Errorf("adb reverse: %w", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		p.adb(cleanup, "reverse", "--remove", socket).Run()
	}()
	// Keep the Android control socket alive until outstanding touches have
	// been released, even if the browser drops the connection first.
	run, stop := context.WithCancel(context.WithoutCancel(parent))
	m := &mirror{cancel: stop}
	started := false
	defer func() {
		if started {
			return
		}
		m.close()
		cleanup, end := context.WithTimeout(context.Background(), 2*time.Second)
		defer end()
		p.adb(cleanup, "shell", "rm", "-f", jar).Run()
	}()
	// Push exactly the bytes verified at startup, even if the supplied file changes.
	staged, err := writeTempServer("", p.jar)
	if err != nil {
		return nil, err
	}
	err = p.adb(ctx, "push", staged, jar).Run()
	os.Remove(staged)
	if err != nil {
		return nil, fmt.Errorf("adb push: %w", err)
	}
	cmd := p.adb(run, "shell", "-T", "CLASSPATH="+jar, "app_process", "/", "com.genymobile.scrcpy.Server",
		scrcpyVersion, "scid="+id, "wt_select=true")
	if err := m.launch(ctx, cmd, listener, q, h); err != nil {
		return nil, err
	}
	sockets := []*net.Conn{&m.video}
	if h.Audio {
		sockets = append(sockets, &m.audio)
	}
	sockets = append(sockets, &m.control)
	for _, dst := range sockets {
		if *dst, err = listener.Accept(); err != nil {
			return nil, fmt.Errorf("scrcpy startup: %w", err)
		}
	}
	if err := m.readMetadata(ctx); err != nil {
		return nil, err
	}
	started = true
	return m, nil
}

// Enumerate and start in the same Android process. The selection travels
// over a bounded local pipe and never passes through a shell parser.
func (m *mirror) launch(ctx context.Context, cmd *exec.Cmd, listener net.Listener, q profile, h hello) error {
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	menu := make(chan string, 1)
	m.exited = make(chan struct{})
	go func() {
		menu <- encoderMenu(output)
		io.Copy(io.Discard, output)
		cmd.Wait()
		close(m.exited)
		listener.Close()
	}()
	select {
	case list := <-menu:
		if list == "" {
			return errors.New("incomplete Android encoder list")
		}
		if err := m.negotiate(list, h); err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	options := strings.Join(m.options(q, h.Audio), "\n")
	if len(options) > 1024 {
		return errors.New("encoder options for Android exceed 1024 bytes")
	}
	packet := make([]byte, 2+len(options))
	binary.BigEndian.PutUint16(packet, uint16(len(options)))
	copy(packet[2:], options)
	if _, err := input.Write(packet); err != nil {
		return fmt.Errorf("select Android encoder: %w", err)
	}
	return nil
}

func encoderMenu(output io.Reader) string {
	lines := bufio.NewScanner(io.LimitReader(output, 256<<10))
	var menu strings.Builder
	for lines.Scan() {
		if lines.Text() == "wt-scrcpy/ready" {
			return menu.String()
		}
		menu.Write(lines.Bytes())
		menu.WriteByte('\n')
	}
	return ""
}

func (m *mirror) negotiate(list string, h hello) error {
	enc, alternatives, err := chooseEncoder(list, h)
	if err == nil {
		m.encoder, m.fps, m.alternatives = enc, h.frameRate(enc), alternatives
	}
	return err
}

func (m *mirror) options(q profile, audio bool) []string {
	args := []string{"log_level=warn", "audio=" + strconv.FormatBool(audio), "clipboard_autosync=false",
		"audio_codec=aac", "audio_codec_options=priority=0"}
	return append(args, videoArgs(q, m.encoder, m.fps)...)
}

// Android accepted the connection, but the selected video path closed
// before delivering a picture. Do not conflate this with a missing phone.
type encoderFailure struct {
	error
	alternatives []string
}

func (m *mirror) readMetadata(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	m.video.SetReadDeadline(deadline)
	defer m.video.SetReadDeadline(time.Time{})
	var header [68]byte
	if n, err := io.ReadFull(m.video, header[:]); err != nil {
		if n >= 64 && errors.Is(err, io.ErrUnexpectedEOF) {
			return &encoderFailure{fmt.Errorf("%s encoder closed before codec metadata: %w", m.encoder.Codec, err), m.alternatives}
		}
		return fmt.Errorf("scrcpy metadata: %w", err)
	}
	if strings.TrimLeft(string(header[64:]), "\x00") != m.encoder.Codec {
		return &encoderFailure{fmt.Errorf("device did not start the selected %s encoder", m.encoder.Codec), m.alternatives}
	}
	m.name = strings.TrimRight(string(header[:64]), "\x00")
	return nil
}

func videoArgs(q profile, enc videoEncoder, fps int) []string {
	rate := strconv.Itoa(fps)
	q = q.forFPS(fps)
	return []string{
		"video_codec=" + enc.Codec, "video_encoder=" + enc.Name,
		"video_codec_options=i-frame-interval:float=0.25,frame-rate=" + rate + ",max-bframes=0",
		"max_fps=" + rate, "max_size=" + strconv.Itoa(q.size), "video_bit_rate=" + strconv.Itoa(q.bitrate),
	}
}
