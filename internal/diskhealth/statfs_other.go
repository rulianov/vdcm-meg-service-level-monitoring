//go:build !unix

package diskhealth

import "errors"

// Statfs is not available on this platform.
func Statfs(string) (FSStat, error) {
	return FSStat{}, errors.New("statfs is not available on this platform")
}
