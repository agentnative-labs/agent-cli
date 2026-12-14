//go:build darwin && !ios

package clipboard

import (
	"context"
	"errors"

	system "golang.design/x/clipboard"
)

// System reads the macOS pasteboard. The library is pure Go on macOS, so no cgo is needed.
// It loads AppKit in package-level variables, so every command pays for that at program
// start, not on the first read; its Init does nothing here.
func System() Reader {
	return source{files: systemFiles, image: systemImage}
}

func systemFiles(ctx context.Context) ([]string, error) {
	if err := system.Init(); err != nil {
		return nil, err
	}
	paths, err := system.ReadFiles(ctx)
	if errors.Is(err, system.ErrNoData) {
		return nil, nil
	}
	return paths, err
}

func systemImage(ctx context.Context) ([]byte, error) {
	if err := system.Init(); err != nil {
		return nil, err
	}
	data, err := system.Read(ctx, system.FmtImage)
	if errors.Is(err, system.ErrNoData) {
		return nil, nil
	}
	return data, err
}
