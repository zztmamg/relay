package native

import (
	"context"
	"errors"
)

// Disabled is the control plane's retired native runner. Node file and Wiki
// operations remain available through execnode, without an Agent runtime.
type Disabled struct{}

var errRetired = errors.New("native task execution has been retired; use DSH")

func (Disabled) Run(context.Context, Request, func(Event)) (Result, error) {
	return Result{}, errRetired
}
func (Disabled) Steer(context.Context, string, string) error { return errRetired }
func (Disabled) Interrupt(context.Context, string) error     { return errRetired }
func (Disabled) Active(string) bool                          { return false }
func (Disabled) Health() Health                              { return Health{Error: errRetired.Error()} }
func (Disabled) Close() error                                { return nil }
