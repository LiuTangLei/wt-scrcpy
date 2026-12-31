package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const toolsPage = "https://developer.android.com/tools/releases/platform-tools"

var (
	errNoADB        = errors.New("ADB not found. Install Android SDK Platform Tools or place the platform-tools directory beside wt-scrcpy. " + toolsPage)
	errUnauthorized = errors.New("ADB unauthorized, unlock Android and allow USB debugging on the device")
	errUSBAccess    = errors.New("ADB cannot access the USB device. Check the udev rules and your USB group membership. https://developer.android.com/studio/run/device")
	errOffline      = errors.New("ADB device offline, reconnect the device and check adb devices")
	errNoDevice     = errors.New("no matching authorized Android device. Connect a data cable and enable USB debugging")
	errMultiple     = errors.New("multiple Android devices, specify -serial from adb devices")
)

// Resolve once and pin the same tool for selection, capture and cleanup.
// A desktop launch often lacks the user's interactive shell PATH.
func findADB() (string, error) {
	name := "adb"
	if runtime.GOOS == "windows" {
		name = "adb.exe"
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path, nil
	}
	var roots []string
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(exe))
	}
	roots = append(roots, os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"))
	if home, err := os.UserHomeDir(); err == nil {
		switch runtime.GOOS {
		case "windows":
			if base := os.Getenv("LOCALAPPDATA"); base != "" {
				roots = append(roots, filepath.Join(base, "Android", "Sdk"))
			}
		case "darwin":
			roots = append(roots, filepath.Join(home, "Library", "Android", "sdk"))
		case "linux":
			roots = append(roots, filepath.Join(home, "Android", "Sdk"))
		}
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(root, "platform-tools", name)); err == nil {
			return path, nil
		}
	}
	return "", errNoADB
}

func deviceList(ctx context.Context, adb string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, adb, "devices").Output()
	if err != nil {
		return "", fmt.Errorf("adb devices: %w", err)
	}
	return string(b), nil
}

func authorizedDevices(list, serial string) ([]string, error) {
	var ready []string
	err := errNoDevice
	for line := range strings.SplitSeq(list, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || (serial != "" && serial != f[0]) {
			continue
		}
		if len(f) > 2 {
			if f[1] == "no" && f[2] == "permissions" && err != errUnauthorized {
				err = errUSBAccess
			}
			continue
		}
		switch f[1] {
		case "unauthorized":
			err = errUnauthorized
		case "offline":
			if err == errNoDevice {
				err = errOffline
			}
		case "device":
			ready = append(ready, f[0])
		}
	}
	if len(ready) == 0 {
		return nil, err
	}
	if len(ready) > 1 {
		return ready, errMultiple
	}
	return ready, nil
}

type console struct {
	input *bufio.Scanner
	out   io.Writer
}

func (c console) choose(ctx context.Context, devices []string) (string, error) {
	for i, serial := range devices {
		fmt.Fprintf(c.out, "  %d. %q\n", i+1, serial)
	}
	for {
		fmt.Fprint(c.out, "Choose a device number / 请输入设备序号 > ")
		line, err := c.read(ctx)
		if err != nil {
			return "", err
		}
		n, err := strconv.Atoi(line)
		if err == nil && n >= 1 && n <= len(devices) {
			return devices[n-1], nil
		}
	}
}

func (c console) read(ctx context.Context) (string, error) {
	done := make(chan bool, 1)
	go func() { done <- c.input.Scan() }()
	select {
	case ok := <-done:
		if !ok {
			return "", errors.New("interactive input unavailable. Run wt-scrcpy from a terminal without -open")
		}
		return strings.TrimSpace(c.input.Text()), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func startConsole() console {
	return console{bufio.NewScanner(os.Stdin), os.Stderr}
}

// A file beside the executable is a choice, never permission to publish
// a screen. Use the exact endpoint and key that were read before consent.
func (c console) relayChoice(ctx context.Context, exe string) (access, error) {
	device, err := readAccess(filepath.Join(filepath.Dir(exe), deviceSetup), false)
	if errors.Is(err, os.ErrNotExist) {
		return access{}, nil
	}
	if err != nil {
		fmt.Fprintln(c.out, "Cannot read device.wt-device. Local only. / 无法读取设备配置，仅在本机连接。")
		return access{}, nil
	}
	fmt.Fprintln(c.out, "1. This computer only / 仅在本机使用")
	fmt.Fprintln(c.out, "2. Share via relay / 通过中继共享屏幕和控制权", device.origin)
	for {
		fmt.Fprint(c.out, "Choose 1 or 2 (Enter for local) / 选择 1 或 2，直接回车仅本机 > ")
		line, err := c.read(ctx)
		if err != nil {
			return access{}, err
		}
		switch line {
		case "1", "":
			return access{}, nil
		case "2":
			return device, nil
		}
	}
}

func (c console) showRelay(state string) {
	label := map[string]string{
		"connecting":   "Connecting / 正在连接中继",
		"online":       "Online, waiting for browser / 已上线，等待浏览器连接",
		"active":       "Sharing / 浏览器已连接",
		"occupied":     "Relay in use / 中继已被占用",
		"reconnecting": "Reconnecting / 正在重连",
		"dns":          "Cannot resolve the relay name, retrying. Check the domain and DNS. / 无法解析中继域名，正在重试。请核对域名和 DNS。",
		"unreachable":  "Cannot reach WebTransport, retrying. Check the network and UDP port. / 无法连接中继，正在重试。请检查网络和 UDP 端口。",
	}
	if text := label[state]; text != "" {
		fmt.Fprintln(c.out, text)
	} else {
		fmt.Fprintln(c.out, state)
	}
}

func (c config) localDevice(ctx context.Context, term console) (mirrorStarter, error) {
	jar, err := loadServer(c.jar)
	if err != nil {
		return nil, fmt.Errorf("scrcpy server: %w", err)
	}
	adb, err := findADB()
	for c.open && err == errNoADB {
		fmt.Fprintln(term.out, err)
		fmt.Fprintln(term.out, "请下载对应系统的平台工具，把解压出的 platform-tools 文件夹放在 wt-scrcpy 旁。")
		fmt.Fprintln(term.out, "D + Enter opens Google's download page / 输入 D 并回车，打开谷歌官方下载页。")
		fmt.Fprint(term.out, "Press Enter to check again / 解压后按回车重新检查 > ")
		line, readErr := term.read(ctx)
		if readErr != nil {
			return nil, readErr
		}
		if strings.EqualFold(line, "d") {
			go openBrowser(toolsPage)
		}
		adb, err = findADB()
	}
	if err != nil {
		return nil, err
	}
	// The noninteractive modes always fail promptly. Only the explicit
	// desktop launcher waits for USB authorization or a device choice.
	var last error
	serial := c.serial
	for {
		list, err := deviceList(ctx, adb)
		if err != nil {
			return nil, err
		}
		ready, err := authorizedDevices(list, serial)
		if err == nil {
			return phone{serial: ready[0], tool: adb, jar: jar}.start, nil
		}
		if !c.open {
			return nil, err
		}
		if err == errMultiple {
			serial, err = term.choose(ctx, ready)
			if err != nil {
				return nil, err
			}
			continue
		}
		if last != err {
			fmt.Fprintln(term.out, err)
			fmt.Fprintln(term.out, map[error]string{
				errNoDevice:     "请用数据线接入手机，并开启开发者选项中的 USB 调试。正在等待设备…",
				errUnauthorized: "请解锁手机，核对电脑指纹并允许 USB 调试。正在等待授权…",
				errOffline:      "手机处于离线状态，请重新连接数据线。正在等待设备…",
				errUSBAccess:    "当前用户无法通过 ADB 访问 USB 设备，请检查 udev 规则和用户组。",
			}[err])
			last = err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

// Only open the official SDK page or the bound loopback origin. Never
// include a credential in a URL, process argument or browser history.
func openBrowser(origin string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", origin)
	case "darwin":
		cmd = exec.Command("/usr/bin/open", origin)
	default:
		cmd = exec.Command("xdg-open", origin)
	}
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Open in Safari or Chrome / 请在浏览器打开", origin)
	}
}
