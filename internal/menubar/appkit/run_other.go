//go:build !darwin

package appkit

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/menubar"
)

func Run(context.Context, *menubar.Controller) error {
	return errors.New("cuejack menubar is not available on this platform; use the CLI on Linux")
}

// Grants: only macOS has them.
func Grants(string) map[string]bool { return nil }
