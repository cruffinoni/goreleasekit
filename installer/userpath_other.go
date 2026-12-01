//go:build !windows

package installer

import (
	"errors"
	"fmt"
)

type unsupportedPathEditor struct{}

func (unsupportedPathEditor) UserPath() (string, error) {
	return "", fmt.Errorf("persistent user PATH: %w", errors.ErrUnsupported)
}

func (unsupportedPathEditor) SetUserPath(string) error {
	return fmt.Errorf("persistent user PATH: %w", errors.ErrUnsupported)
}

// SystemPathEditor returns the persistent user PATH editor of the running
// system. Outside Windows its methods fail with errors.ErrUnsupported.
func SystemPathEditor() PathEditor {
	return unsupportedPathEditor{}
}
