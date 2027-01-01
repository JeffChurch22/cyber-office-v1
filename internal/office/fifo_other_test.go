//go:build !unix

package office

import "errors"

func mkfifo(string, uint32) error {
	return errors.New("mkfifo unsupported on this platform")
}
