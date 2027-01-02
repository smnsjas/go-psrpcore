package runspace

import (
	"strconv"

	"github.com/smnsjas/go-psrpcore/serialization"
)

type initOptions struct {
	thread, apartment int32
	arguments         *serialization.PSObject
}

// SetInitializationOptions supplies the higher-layer values for INIT_RUNSPACEPOOL.
// The defaults are Default (0), Unknown (2), and nil. Application arguments are
// copied and must satisfy serialization.NewPrimitiveDictionary. Call before
// GetHandshakeFragments or Open.
func (p *Pool) SetInitializationOptions(threadOptions, apartmentState int32, arguments map[string]any) error {
	args, err := serialization.NewPrimitiveDictionary(arguments)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	p.initOptions = initOptions{threadOptions, apartmentState, args}
	return nil
}

// The server's higher layer owns these enumerations. Preserve unknown values.
func initEnum(name string, value int32, labels ...string) *serialization.PSRPEnum {
	e := &serialization.PSRPEnum{Type: name, Value: value}
	if value >= 0 && int64(value) < int64(len(labels)) {
		e.ToString = labels[value]
	} else {
		e.ToString = strconv.FormatInt(int64(value), 10)
	}
	return e
}
