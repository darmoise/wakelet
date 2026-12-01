//go:build !windows && !linux

package activity

func newActor(mode Mode, key Key, opts Options) (Actor, error) {
	return nil, ErrUnsupported
}
