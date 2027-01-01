// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
)

const (
	protocolID  = 0x72
	headerSize  = 4 // protocol id, version, length
	trailerSize = 4 // the same with length 0

	// Version1 is the version of frames that start TLS and create the session.
	Version1 = 1
	// Version2 is the version of all later frames of a session over TLS.
	Version2 = 2
	// versionProtected marks frames with a message authentication code from a
	// session key, which only the session-key kind of session has.
	versionProtected = 3
	// VersionEvent marks a system event.
	VersionEvent = 0xFE

	// readStep bounds what is allocated ahead of the octets that arrive.
	readStep = 4096
)

// ErrProtectedFrame is returned for a frame of a session-key session.
var ErrProtectedFrame = errors.New("frame protected with a session key")

// Message is one S7commPlus message: the data of its fragments, or of one
// system event when Version is VersionEvent.
type Message struct {
	Version byte
	Data    []byte
	// Cut is set for a message over the limit that was passed over, see SetLimit. Data
	// has only the beginning of it.
	Cut bool
}

const (
	// keptOfCut is what is kept of a message that is passed over: more than the header
	// of a response.
	keptOfCut = 64

	// MaxPassed is the most octets that a message may have to be passed over. Without
	// it a message that never ends would be read for as long as it comes.
	MaxPassed = 64 << 20
)

// Reader reads messages from a stream.
type Reader struct {
	r     io.Reader
	limit atomic.Int64
	over  atomic.Pointer[func()] // see SetLimit; nil when a message over the limit is an error
	stop  atomic.Bool            // see PassNoMore
	drops atomic.Bool            // a message is being passed over

	// The message whose fragments are arriving; version 0 when there is none.
	version byte
	data    []byte
	cut     bool
	length  int // of a message that is cut, as far as it came
}

// NewReader returns a Reader that refuses a message of more than limit octets.
func NewReader(r io.Reader, limit int) *Reader {
	in := &Reader{r: r}
	in.SetLimit(limit, nil)
	return in
}

// SetLimit changes the limit. It may be called while Next runs, and holds for
// the fragments that arrive from then on.
//
// With over, a message over the limit is no error, up to MaxPassed octets. Next calls
// over as soon as it finds out, reads the rest of the message and drops it, and the
// stream goes on behind it.
func (r *Reader) SetLimit(limit int, over func()) {
	r.limit.Store(int64(limit))
	if over == nil {
		r.over.Store(nil)
		return
	}
	r.over.Store(&over)
}

// PassNoMore makes a message over its limit an error from now on, also one that is
// being passed over, whatever SetLimit says. It may be called while Next runs, and
// reports whether Next is passing over one: it may wait for more of it, which need not
// come, and only the end of the stream ends that.
func (r *Reader) PassNoMore() bool {
	r.stop.Store(true)
	return r.drops.Load() // when it is set after this, Next sees stop
}

// Next returns the next message, or the next system event: one may arrive
// between two fragments of a message, and the message then follows it.
//
// It returns io.EOF when the stream ends between two messages, and
// io.ErrUnexpectedEOF inside one. After an error the Reader must not be used.
func (r *Reader) Next() (Message, error) {
	for {
		version, length, err := r.header()
		if err != nil {
			return Message{}, err
		}
		switch {
		case version == versionProtected:
			return Message{}, ErrProtectedFrame
		case version == VersionEvent:
			if length == 0 {
				continue // the trailer of an event: some peers send it, some do not
			}
			data, err := r.fragment(nil, length)
			return Message{Version: VersionEvent, Data: data}, err
		case version != Version1 && version != Version2:
			return Message{}, fmt.Errorf("%w: protocol version %d", ErrMalformed, version)
		case r.version != 0 && r.version != version:
			return Message{}, fmt.Errorf("%w: protocol version %d inside a message of version %d", ErrMalformed, version, r.version)
		case length == 0:
			if r.version == 0 {
				return Message{}, fmt.Errorf("%w: end of a message that did not start", ErrMalformed)
			}
			m := Message{Version: r.version, Data: r.data, Cut: r.cut}
			r.version, r.data, r.cut = 0, nil, false
			r.drops.Store(false)
			return m, nil
		}
		r.version = version
		if over := r.over.Load(); !r.cut && over != nil && length > int(r.limit.Load())-len(r.data) {
			r.cut, r.length = true, len(r.data)
			r.drops.Store(true)
			r.data = bytes.Clone(r.data[:min(len(r.data), keptOfCut)])
			(*over)()
		}
		if r.cut {
			err = r.drop(length)
		} else {
			r.data, err = r.fragment(r.data, length)
		}
		if err != nil {
			return Message{}, err
		}
	}
}

// drop reads the next n octets of the stream, and keeps what is still missing of the
// beginning of the message.
func (r *Reader) drop(n int) error {
	if r.stop.Load() {
		return fmt.Errorf("%w: message that is not waited for any more", ErrLimit)
	}
	if r.length += n; r.length > MaxPassed {
		return fmt.Errorf("%w: message of more than %d octets, and no end of it", ErrLimit, MaxPassed)
	}
	if missing := min(n, keptOfCut-len(r.data)); missing > 0 {
		head := make([]byte, missing)
		if _, err := io.ReadFull(r.r, head); err != nil {
			return inside(err)
		}
		r.data = append(r.data, head...)
		n -= missing
	}
	_, err := io.CopyN(io.Discard, r.r, int64(n))
	return inside(err)
}

// inside is the error of a stream that ended inside a message.
func inside(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (r *Reader) header() (version byte, length int, err error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r.r, h[:]); err != nil {
		if errors.Is(err, io.EOF) && r.version != 0 {
			err = io.ErrUnexpectedEOF
		}
		return 0, 0, err
	}
	if h[0] != protocolID {
		return 0, 0, fmt.Errorf("%w: frame starts with 0x%02X, not 0x%02X", ErrMalformed, h[0], protocolID)
	}
	return h[1], int(binary.BigEndian.Uint16(h[2:])), nil
}

// fragment appends the next n octets of the stream to data.
func (r *Reader) fragment(data []byte, n int) ([]byte, error) {
	if limit := int(r.limit.Load()); n > limit-len(data) {
		return nil, fmt.Errorf("%w: message of more than %d octets", ErrLimit, limit)
	}
	for n > 0 {
		step := min(n, readStep)
		start := len(data)
		data = append(data, make([]byte, step)...)
		if _, err := io.ReadFull(r.r, data[start:]); err != nil {
			return nil, inside(err)
		}
		n -= step
	}
	return data, nil
}

// Frames splits data into frames with at most size octets of data each, the
// last with the trailer behind it. Each element is to be sent as one unit.
func Frames(version byte, data []byte, size int) [][]byte {
	size = min(max(size, 1), 0xFFFF)
	var out [][]byte
	for {
		n := min(size, len(data))
		last := n == len(data)
		f := make([]byte, 0, headerSize+n+trailerSize)
		f = append(f, protocolID, version)
		f = binary.BigEndian.AppendUint16(f, uint16(n))
		f = append(f, data[:n]...)
		if last {
			return append(out, append(f, protocolID, version, 0, 0))
		}
		out = append(out, f)
		data = data[n:]
	}
}
