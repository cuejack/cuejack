//go:build !darwin

package permissions

// IsNetwork reports no network volume: the grants are macOS's.
func (Disk) IsNetwork(string) (bool, error) { return false, nil }
