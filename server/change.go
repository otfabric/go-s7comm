// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
)

// ErrDisconnected is the reason of a connection that the application ended with
// [Server.Disconnect], [Server.Replace], [Server.SetReachable] or a [Fault], or that was
// refused while the server was not reachable.
var ErrDisconnected = errors.New("s7 server: disconnected by the application")

// Content is all that clients can address, for [Server.Replace].
type Content struct {
	// Areas are all areas and data blocks. One that is not among them is gone.
	Areas []AreaData
	// Blocks are those that the server counts, lists and describes, as for
	// [Server.SetBlocks]. With nil it does not serve these functions, and with an empty
	// list that is not nil it has none.
	Blocks []Block
	// Disconnect ends every connection too, as [Server.Disconnect] does: none that was
	// there before gets a part of the new content, and none after it has the old one.
	Disconnect bool
}

// AreaData is an area or a data block with its content.
type AreaData struct {
	Area Area
	DB   int    // the number for AreaDB, and ignored otherwise
	Data []byte // 1 to MaxAreaSize bytes, which the server copies
	// Keep has the bits that keep the value that they have now, in place of that of Data,
	// and is as long as Data. A bit that the area does not have now, and every bit with a
	// nil Keep, is that of Data.
	Keep    []byte
	Options AreaOptions
}

// Replace gives the server other areas and blocks in place of all that it has, at one
// moment, also while it serves: a request has the old content or the new, and never a part of
// both, whatever items it has. Everything is checked first, so with an error nothing is
// changed. The error matches ErrUnknownArea, ErrOutOfRange or ErrAreaExists, or says which
// block is wrong.
//
// A Read Var job that has begun is answered with the old content. An item of a Write Var job
// that waited for Config.OnWrite meanwhile is refused with wire.RetCodeHWFault, because
// what it was allowed for is gone. Nothing tells a client that the content is another one.
// The lists of [Server.SetSZL] stay.
//
// It takes the lock of the connections, then that of the memory, then that of the blocks, and
// no code of the application runs meanwhile, so it may be called from every hook. The locks are
// held for as long as it takes to copy what Keep has.
func (s *Server) Replace(c Content) error {
	next := make(map[areaKey]*region, len(c.Areas))
	for i, a := range c.Areas {
		key, r, err := newRegion(a.Area, a.DB, a.Data, a.Options)
		switch {
		case err != nil:
		case next[key] != nil:
			err = fmt.Errorf("%w: %s", ErrAreaExists, describe(key))
		case a.Keep != nil && len(a.Keep) != len(a.Data):
			err = fmt.Errorf("%w: %s: Keep has %d bytes for %d", ErrOutOfRange, describe(key), len(a.Keep), len(a.Data))
		}
		if err != nil {
			return fmt.Errorf("area %d: %w", i, err)
		}
		next[key] = r
	}
	var blocks *blockSet
	if c.Blocks != nil {
		var err error
		if blocks, err = newBlockSet(c.Blocks); err != nil {
			return err
		}
	}
	s.closeAll(s.replace(next, blocks, c))
	return nil
}

// replace is the moment of Replace. It returns the connections to close.
func (s *Server) replace(next map[areaKey]*region, blocks *blockSet, c Content) (ended []net.Conn) {
	s.mu.Lock() // a new connection waits, and finds the new content
	defer s.mu.Unlock()
	if c.Disconnect {
		ended = s.disconnectLocked()
	}
	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	for _, a := range c.Areas {
		key, _ := keyOf(a.Area, a.DB) // newRegion had it
		if old := s.mem.regions[key]; old != nil {
			to := next[key].data
			for i := range min(len(a.Keep), len(old.data)) {
				to[i] = to[i]&^a.Keep[i] | old.data[i]&a.Keep[i]
			}
		}
	}
	s.mem.regions = next // a job that has begun has the old map
	s.eng.blocks = blocks
	return ended
}

// Disconnect ends every connection, also those in their handshake, and goes on serving new
// ones. When it returns, nothing that an ended connection asked for changes memory any
// more, and the contexts of the hooks that run for one have ended. It does not wait for the
// connections to close, so it may be called from every hook, and then ends the connection of
// that hook too.
//
// It takes the lock of the connections and gives it back, and then the same with that of the
// memory.
func (s *Server) Disconnect() {
	s.mu.Lock()
	ended := s.disconnectLocked()
	s.mu.Unlock()
	s.mem.settle()
	s.closeAll(ended)
}

// SetReachable(false) ends every connection as [Server.Disconnect] does, and from then on
// each new one at once, without a COTP answer, until SetReachable(true). The listeners go
// on: a client gets a TCP connection that ends, and not one that is refused. The locks are
// those of Disconnect.
func (s *Server) SetReachable(ok bool) {
	s.mu.Lock()
	var ended []net.Conn
	if s.unreachable == ok {
		s.unreachable = !ok
		ended = s.disconnectLocked()
	}
	s.mu.Unlock()
	s.mem.settle()
	s.closeAll(ended)
}

// disconnectLocked ends the context of every connection that there is, and returns those
// to close. New ones get another context, which has ended already while the server is not
// reachable. The caller holds mu.
func (s *Server) disconnectLocked() []net.Conn {
	if s.closed {
		return nil
	}
	s.endEra()
	s.era, s.endEra = context.WithCancel(s.hooks)
	if s.unreachable {
		s.endEra()
	}
	return slices.Collect(maps.Keys(s.conns))
}

// closeAll closes connections that may be the application's, as Close does.
func (s *Server) closeAll(conns []net.Conn) {
	for _, c := range conns {
		s.closeApart(c)
	}
}

// eraOf returns the context that addConn gave a connection.
func (s *Server) eraOf(raw net.Conn) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[raw]
}

// endReason returns why the server ended a connection, or err when it did not.
func (s *Server) endReason(era context.Context, err error) error {
	switch {
	case s.isClosed():
		return ErrServerClosed
	case era.Err() != nil:
		return ErrDisconnected
	}
	return err
}
