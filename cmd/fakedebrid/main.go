// fakedebrid serves a folder as if it were a Debrid-Link seedbox, to develop
// Conveyarr without an account:
//
//	go run ./cmd/fakedebrid -dir ./demo
//	DEBRIDLINK_API_URL=http://127.0.0.1:8586/api/v2 DEBRIDLINK_API_KEY=x go run ./cmd/conveyarr
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func main() {
	dir := flag.String("dir", ".", "folder whose entries are the torrents")
	addr := flag.String("addr", "127.0.0.1:8586", "listen address")
	delay := flag.Duration("delay", 20*time.Second, "remote download time of the SLOW torrents")
	flag.Parse()
	log.Printf("fake Debrid-Link on http://%s/api/v2", *addr)
	log.Fatal(http.ListenAndServe(*addr, &fakedebrid.Server{Dir: *dir, Delay: *delay}))
}
