package atomicfile

import (
	"fmt"
	"os"
)

// ReadRegular reads a small file of Cuejack's own: a pipe, a device or more than
// 4 MiB in its place is an error at once.
func ReadRegular(path string) ([]byte, error) {
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, fmt.Errorf("%s is not a file that Cuejack wrote", path)
	}
	return os.ReadFile(path)
}
