//go:build !linux

package recovery

func mount(Share, func(string) error) error { return ErrShare }
