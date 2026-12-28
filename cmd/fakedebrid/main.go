// fakedebrid serves a folder as if it were a Debrid-Link seedbox, to try or
// develop Conveyarr without an account. The easiest way is `./run.sh --demo`.
package main

import (
	"crypto/sha1"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

// demo lists the files made for the demonstration, with their size in MB. They
// are empty: only the names look like films.
var demo = map[string]int64{
	"Sintel.2010.1080p.BluRay.x264-DEMO/Sintel.2010.1080p.BluRay.x264-DEMO.mkv": 300,
	"Sintel.2010.1080p.BluRay.x264-DEMO/Subs/fr.srt":                            1,
	"Sintel.2010.1080p.BluRay.x264-DEMO/Sample/sample.mkv":                      15,
	"Tears.of.Steel.2012.SLOW.720p.WEB.x264-DEMO.mkv":                           200,
	"Pioneer.One.S01.SLOW.720p.WEB.x264-DEMO/Pioneer.One.S01E01.mkv":            60,
	"Pioneer.One.S01.SLOW.720p.WEB.x264-DEMO/Pioneer.One.S01E02.mkv":            60,
	"Pioneer.One.S01.SLOW.720p.WEB.x264-DEMO/Pioneer.One.S01E03.mkv":            60,
	"Cosmos.Laundromat.2015.DEAD.1080p.WEB.x264-DEMO.mkv":                       150,
}

func makeDemo(dir string) error {
	for name, mb := range demo {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Stat(p); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.Create(p)
		if err != nil {
			return err
		}
		err = f.Truncate(mb << 20) // sparse: takes no space
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func main() {
	dir := flag.String("dir", ".", "folder whose entries are the torrents")
	addr := flag.String("addr", "127.0.0.1:8586", "listen address")
	delay := flag.Duration("delay", 40*time.Second, "remote download time of the SLOW torrents")
	slots := flag.Int("slots", 0, "torrents that download or seed at once, 0 for no limit")
	fill := flag.Bool("demo", false, "create demonstration files in the folder")
	flag.Parse()
	if *fill {
		if err := makeDemo(*dir); err != nil {
			log.Fatal(err)
		}
	}
	entries, err := os.ReadDir(*dir)
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(listener.Addr()) // run.sh reads the bound address on stdout.
	fmt.Fprintln(os.Stderr, "Magnets à coller dans Conveyarr :")
	for _, e := range entries {
		sum := sha1.Sum([]byte(e.Name()))
		fmt.Fprintf(os.Stderr, "  magnet:?xt=urn:btih:%s&dn=%s\n", hex.EncodeToString(sum[:]), url.QueryEscape(e.Name()))
	}
	log.Fatal(http.Serve(listener, &fakedebrid.Server{Dir: *dir, Delay: *delay, Slots: *slots}))
}
