package main

import (
	"log"
	"net"
	"net/rpc"
	"os"

	"github.com/lasofiko/LinkUp/internal/ranking"
)

func main() {
	address := os.Getenv("RANKING_ADDR")
	if address == "" {
		address = "127.0.0.1:8082"
	}
	server := rpc.NewServer()
	if err := server.RegisterName("Ranking", ranking.Service{}); err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	log.Printf("ranking listening on %s", address)
	server.Accept(listener)
}
