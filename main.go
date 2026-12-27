package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"
)

func main() {
	file := flag.String("db", "seatrelay.db", "path to a local SeatRelay database")
	port := flag.Int("port", 8047, "loopback port (0 picks a free port)")
	demo := flag.Bool("demo", false, "add a sample clinic if the board is empty")
	flag.Parse()
	if *file == "" || *port < 0 || *port > 65535 || flag.NArg() != 0 {
		flag.Usage()
		log.Fatal("check the database path and port")
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	db, err := openDB(*file, *demo)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	server := &http.Server{Handler: handler(db), ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	fmt.Printf("SeatRelay is ready at http://%s\n", listener.Addr())
	if err := server.Serve(listener); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
