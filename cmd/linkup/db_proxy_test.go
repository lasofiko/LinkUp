package main

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// Only for acceptance: cut and restore the actual TCP connection to the test DB
// without stopping anyone else's PostgreSQL or touching their data.
type dbProxy struct {
	listener    net.Listener
	upstream    string
	mu          sync.Mutex
	online      bool
	connections map[net.Conn]bool
	// PostgreSQL frames can be inspected only when TLS is disabled.
	inspectResponses bool
	dropCommitReply  atomic.Bool
	// onCommitDropped, если задан, вызывается в момент, когда прокси
	// сбросил ответ COMMIT: PostgreSQL уже зафиксировал транзакцию,
	// а клиент ответ не получил.
	onCommitDropped func()
}

func newDBProxy(t *testing.T, upstream string, inspectResponses bool) *dbProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &dbProxy{
		listener:         listener,
		upstream:         upstream,
		online:           true,
		connections:      make(map[net.Conn]bool),
		inspectResponses: inspectResponses,
	}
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

func (p *dbProxy) signalCommitDropped() {
	p.mu.Lock()
	fn := p.onCommitDropped
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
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
	if p.inspectResponses {
		p.forwardResponses(client, server)
	} else {
		_, _ = io.Copy(client, server)
	}
	_ = client.Close()
	<-done
}

func (p *dbProxy) forwardResponses(client, server net.Conn) {
	fromPostgres := pgproto3.NewFrontend(server, io.Discard)
	for {
		message, err := fromPostgres.Receive()
		if err != nil {
			return
		}
		if complete, ok := message.(*pgproto3.CommandComplete); ok &&
			string(complete.CommandTag) == "COMMIT" && p.dropCommitReply.Swap(false) {
			// PostgreSQL committed, but the client will not receive the reply.
			p.signalCommitDropped()
			return
		}
		data, err := message.Encode(nil)
		if err != nil {
			return
		}
		if _, err := client.Write(data); err != nil {
			return
		}
	}
}
