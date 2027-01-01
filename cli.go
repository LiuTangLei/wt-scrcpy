//go:build !android

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	var c config
	showVersion := flag.Bool("version", false, "print gateway and scrcpy versions and exit")
	generate := flag.String("generate-token", "", "create a new access key file without overwriting an existing file, then exit")
	flag.BoolVar(&c.open, "open", false, "guided USB startup, with a relay choice if device.wt-device is next to the executable")
	flag.BoolVar(&c.check, "check", false, "check local settings, including ADB and the server checksum for USB modes, then exit")
	flag.StringVar(&c.listen, "listen", "", "web listener (default 127.0.0.1:8787, private HTTP behind a proxy)")
	flag.StringVar(&c.udpListen, "udp-listen", "", "local UDP socket, independent of the public -media address")
	flag.StringVar(&c.origin, "origin", "", "public HTTPS site, e.g. phone.example.com, 192.0.2.10:9443 or [2001:db8::1]")
	flag.StringVar(&c.cert, "cert", "", "HTTPS certificate chain in PEM format")
	flag.StringVar(&c.key, "key", "", "HTTPS private key in PEM format")
	flag.StringVar(&c.tokenFile, "token-file", "", "browser key file with 32 to 256 printable ASCII characters and no spaces")
	flag.StringVar(&c.initDir, "init-relay", "", "create a new private relay directory for -origin, then exit")
	flag.StringVar(&c.media, "media", "", "public WebTransport address or :port for -init-relay or -origin (default :8443 with -proxy, otherwise same as site)")
	flag.StringVar(&c.relayDir, "relay", "", "serve a private relay directory created with -init-relay")
	flag.BoolVar(&c.proxy, "proxy", false, "use your own HTTPS proxy with -init-relay or a USB gateway -origin (serve private HTTP, pin WebTransport)")
	flag.StringVar(&c.connect, "connect", "", "connect this USB host using a private .wt-device file")
	flag.StringVar(&c.caFile, "ca-file", "", "use only this PEM CA bundle to validate a private relay with -connect")
	flag.StringVar(&c.serial, "serial", "", "ADB serial (required when multiple devices are connected)")
	flag.BoolVar(&c.sessionStats, "session-stats", false, "write a local performance summary after each USB session")
	flag.StringVar(&c.jar, "server", "", "path to the verified "+serverName+" (default: next to the executable)")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected positional arguments, see -help")
	}
	if *showVersion {
		fmt.Printf("wt-scrcpy v%s (scrcpy %s)\n", appVersion, scrcpyVersion)
		return
	}
	if *generate != "" {
		if flag.NFlag() != 1 {
			log.Fatal("use -generate-token on its own")
		}
		if err := generateToken(*generate); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Access key saved. Keep this file private.")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}
