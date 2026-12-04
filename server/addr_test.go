// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"net"
	"testing"
	"testing/synctest"

	"github.com/otfabric/go-cotp"
)

// Requirement 6 (S7-8): the callbacks of a connection get the server's own
// copy of the remote address (Peer.Remote, Item.Client, RequestEvent.Remote),
// so a callback that changes it does not change the connection's address.
func TestCallbacksGetACopyOfTheRemoteAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var seen net.Addr
		srv, ln, serveResult := serving(t, Config{OnConnection: func(ev ConnectionEvent) {
			if ev.State == ConnOpened {
				seen = ev.Peer.Remote
				ev.Peer.Remote.(*net.TCPAddr).IP[0] = 9 // an application that changes it
			}
		}})
		client, server := net.Pipe()
		remote := &net.TCPAddr{IP: net.ParseIP(otherAddr).To4(), Port: 40999}
		ln.conns <- addrConn{Conn: server, remote: remote}
		t.Cleanup(func() { _ = client.Close() })
		go func() { _, _ = connectOn(client) }()
		synctest.Wait()
		if seen == nil {
			t.Fatal("OnConnection was not told the connection opened")
		}
		if seen == net.Addr(remote) {
			t.Error("OnConnection got the connection's own address, want a copy")
		}
		if got := remote.String(); got != otherAddr+":40999" {
			t.Errorf("the connection's address is %s after the callback changed its copy, want %s:40999", got, otherAddr)
		}
		_ = client.Close()
		_ = srv.Close()
		requireClosed(t, srv, serveResult)
	})
}

func TestCloneAddr(t *testing.T) {
	ip := net.IPv4(192, 0, 2, 1).To4()
	for _, a := range []net.Addr{
		&net.TCPAddr{IP: ip, Port: 1},
		&net.UDPAddr{IP: ip, Port: 2},
		&net.IPAddr{IP: ip},
		&net.UnixAddr{Name: "/s", Net: "unix"},
		pipeAddr{},
		nil,
		(*net.TCPAddr)(nil),
		(*net.UDPAddr)(nil),
		(*net.IPAddr)(nil),
		(*net.UnixAddr)(nil),
	} {
		c := cloneAddr(a)
		if a == nil {
			if c != nil {
				t.Errorf("cloneAddr(nil) = %v", c)
			}
			continue
		}
		if c.String() != a.String() {
			t.Errorf("cloneAddr(%v) = %v", a, c)
		}
	}
	tcp := &net.TCPAddr{IP: slicesClone(ip), Port: 1}
	c := cloneAddr(tcp).(*net.TCPAddr)
	c.IP[0] = 10
	if tcp.IP[0] != 192 {
		t.Error("the copy shares the IP of the original")
	}
}

func slicesClone(b []byte) []byte { return append([]byte(nil), b...) }

// connectOn runs a COTP connect on a client end of a pipe.
func connectOn(c net.Conn) (*cotp.Conn, error) {
	return cotp.Connect(context.Background(), c, cotp.ClientConfig{
		LocalSelector: []byte{1, 0}, RemoteSelector: []byte{3, 1}, MaxTPDULength: 1024,
	})
}
