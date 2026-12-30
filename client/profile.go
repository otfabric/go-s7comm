// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/model"
)

// ProfilePart names a part of a Profile.
type ProfilePart string

// The parts of a Profile, in the order in which they are read.
const (
	ProfileIdentity    ProfilePart = "identity"
	ProfileState       ProfilePart = "state"
	ProfileProtection  ProfilePart = "protection"
	ProfileBlockCounts ProfilePart = "block-counts"
	ProfileBlocks      ProfilePart = "blocks"
	ProfileDiagnostics ProfilePart = "diagnostics"
)

// Profile is what a controller tells about itself. A part that is nil was not
// read, and Errors says why; identity, blocks and diagnostics can also be there
// in part, with an error.
type Profile struct {
	Connection  model.ConnectionInfo
	Identity    *model.DeviceInfo
	State       *model.CPUState
	Protection  *model.ProtectionLevel
	BlockCounts map[model.BlockType]int
	Blocks      []model.BlockInfo // type, number, language and flags of each block
	Diagnostics *model.DiagBuffer
	Errors      map[ProfilePart]error // nil when every part was read
}

// profileBlockTypes is the order in which the blocks are listed.
var profileBlockTypes = []model.BlockType{model.BlockOB, model.BlockFB, model.BlockFC, model.BlockDB, model.BlockSDB, model.BlockSFC, model.BlockSFB}

// ReadProfile reads the identity, the state, the protection level, the block
// counts, the blocks of each type that has any, and the diagnostic buffer. It
// only reads, and it reads nothing of the memory areas or of the program.
//
// The whole profile comes from one connection: other calls of the client wait
// until it is read. It is not of one moment.
//
// A part that the PLC refuses, or answers with something that does not decode,
// is noted in Errors, and the others are read. When the connection is lost or ctx
// ends the call returns that error with what was read before. The profile is nil
// only when the client was not connected or did not get its turn.
func (c *Client) ReadProfile(ctx context.Context) (*Profile, error) {
	if err := c.beginCall(ctx); err != nil {
		return nil, err
	}
	defer c.endCall()

	p := &Profile{Connection: c.ConnectionInfo()}
	var ended error
	read := func(part ProfilePart, f func() error) {
		err := ended
		if err == nil {
			if err = f(); err != nil && (ctx.Err() != nil || !c.connected()) {
				ended = err
			}
		}
		if err == nil {
			return
		}
		if p.Errors == nil {
			p.Errors = map[ProfilePart]error{}
		}
		p.Errors[part] = err
	}
	read(ProfileIdentity, func() (err error) { p.Identity, err = c.identify(ctx); return err })
	read(ProfileState, func() error {
		v, err := c.cpuState(ctx)
		if err == nil {
			p.State = &v
		}
		return err
	})
	read(ProfileProtection, func() error {
		v, err := c.protectionLevel(ctx)
		if err == nil {
			p.Protection = &v
		}
		return err
	})
	read(ProfileBlockCounts, func() (err error) { p.BlockCounts, err = c.blockCounts(ctx); return err })
	read(ProfileBlocks, func() error {
		if p.BlockCounts == nil {
			return fmt.Errorf("not asked for: %w", p.Errors[ProfileBlockCounts])
		}
		var errs []error
		for _, bt := range profileBlockTypes {
			if p.BlockCounts[bt] == 0 {
				continue
			}
			blocks, err := c.listBlocks(ctx, bt)
			if err != nil {
				errs = append(errs, fmt.Errorf("list blocks %s: %w", bt, err))
				if ctx.Err() != nil || !c.connected() {
					break
				}
				continue
			}
			p.Blocks = append(p.Blocks, blocks...)
		}
		return errors.Join(errs...)
	})
	read(ProfileDiagnostics, func() (err error) { p.Diagnostics, err = c.diagBuffer(ctx); return err })
	return p, ended
}
