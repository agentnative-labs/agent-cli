//go:build !darwin || ios

package clipboard

// System has no clipboard image reader on this platform.
func System() Reader { return unsupported{} }
