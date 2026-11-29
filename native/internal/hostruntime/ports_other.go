//go:build !windows

package hostruntime

func listenerOwner(port int) string { return "" }
