package main

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Only for acceptance: cut and restore the actual TCP connection to the test DB
// without stopping anyone else's PostgreSQL or touching their data.
type dbProxy struct {
	listener    net.Listener
	upstream    string
	mu          sync.Mutex
	online      bool
	connections map[net.Conn]bool
}

func newDBProxy(t *testing.T, upstream string) *dbProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &dbProxy{listener: listener, upstream: upstream, online: true, connections: make(map[net.Conn]bool)}
	t.Cleanup(func() {
		_ = listener.Close()
		p.setOnline(false)
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go p.forward(conn)
		}
	}()
	return p
}

func (p *dbProxy) setOnline(online bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.online = online
	if !online {
		for conn := range p.connections {
			_ = conn.Close()
		}
	}
}

func (p *dbProxy) forward(client net.Conn) {
	defer func() { _ = client.Close() }()
	server, err := net.DialTimeout("tcp", p.upstream, time.Second)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	p.mu.Lock()
	if !p.online {
		p.mu.Unlock()
		return
	}
	p.connections[client] = true
	p.connections[server] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.connections, client)
		delete(p.connections, server)
		p.mu.Unlock()
	}()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.Close()
		close(done)
	}()
	_, _ = io.Copy(client, server)
	_ = client.Close()
	<-done
}
