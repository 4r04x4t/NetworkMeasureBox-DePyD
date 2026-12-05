//go:build router

package routerd

// botMay: the router's bot may call status.get only.
func botMay(string) bool { return false }
