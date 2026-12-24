//go:build !unix

package session

func handleEscapedDescendant(convID, recDir string, exitOnTurn bool) bool {
	return false
}
