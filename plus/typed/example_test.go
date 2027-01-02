// SPDX-License-Identifier: MIT

package typed_test

import (
	"context"
	"fmt"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/gentest/plant"
	"github.com/otfabric/go-s7comm/plus/typed"
)

// Package plant is code that package gen wrote. Every name in it has its Go type, so the
// compiler finds a wrong one. Bind compares the names with the CPU, and says every difference.
func ExampleBind() {
	read := func(ctx context.Context, s *plus.Session) error {
		program, err := s.Browse(ctx)
		if err != nil {
			return err
		}
		bound, err := typed.Bind(program, plant.MotorSpeed, plant.MotorAxis)
		if err != nil {
			return err
		}
		values, err := bound.Read(ctx, s)
		if err != nil {
			return err
		}
		speed, err := plant.MotorSpeed.From(values) // a float32
		if err != nil {
			return err
		}
		axis, err := plant.MotorAxis.From(values) // a [2]plant.UTAxis
		if err != nil {
			return err
		}
		fmt.Println(speed, axis[1].Label) // Motor.Axis[2].Label
		return nil
	}
	_ = read // with a session of plus.Dial
}

// A part of a structure or an array has a name of its own, with the type that it has in Go.
// An index counts from 0 in Go, and from the lower limit in the PLC.
func ExamplePart() {
	speed := typed.Part(plant.MotorAxis, func(a *[2]plant.UTAxis) *float32 { return &a[1].Speed })
	code := typed.Part(plant.MotorLog, func(l *[5000]plant.MotorDBLog) *uint16 { return &l[17].Code })
	fmt.Println(speed.Name())
	fmt.Println(code.Name())
	// Output:
	// Motor.Axis[2].Speed
	// Motor.Log[17].Code
}
